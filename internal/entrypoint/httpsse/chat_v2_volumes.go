// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const msgChatVolumeNotFound = "The volume was not found."

func (h *volumeHandler) chatV2Routes() []apicontract.Route {
	return chatv2.VolumeRoutes(chatv2.Deps{
		ListVolumes:        h.listChatVolumes,
		CreateVolume:       h.createChatVolume,
		ReadVolumeUsage:    h.readChatVolumeUsage,
		GetVolume:          h.getChatVolume,
		DeleteVolume:       h.deleteChatVolume,
		ListVolumeFiles:    h.listChatVolumeFiles,
		DownloadVolumeFile: h.downloadChatVolumeFile,
	})
}

func (h *volumeHandler) callerID(ctx context.Context) string {
	return auth.UserIDFromRequestContext(ctx, h.core.Config().DefaultUserIdentity)
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func chatVolumeNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: msgChatVolumeNotFound}
}

func chatVolumeFailure(err error, action string) error {
	if errors.Is(err, volume.ErrStoreUnavailable) {
		return &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: msgVolumeStoreUnavailable, Cause: err}
	}
	return fmt.Errorf("%s: %w", action, err)
}

func chatVolumeInstant(t time.Time) apicontract.Instant {
	if t.IsZero() {
		return 0
	}
	return apicontract.Instant(t.UnixMilli())
}

func chatVolumeOf(v *volume.Volume, browsable bool) chatv2.Volume {
	out := chatv2.Volume{
		ID: v.ID, Type: "volume", Name: v.Name, Description: nullIfEmptyString(v.Description),
		OwnerID: v.UserID, CreatorType: string(v.CreatorType), CreatorName: v.CreatorName,
		Kind: "managed", Browsable: browsable, LastAccessTime: chatVolumeInstant(v.LastAccess), CreatedTime: chatVolumeInstant(v.CreatedAt),
	}
	if v.Linked {
		out.Kind = "linked"
		out.LinkedPath = nullIfEmptyString(v.ExternalPath)
	} else {
		out.SizeBytes = new(v.SizeBytes)
	}
	if v.TTL != nil {
		out.TTLSeconds = new(int64(v.TTL.Seconds()))
	}
	if v.ExpiresAt != nil {
		out.ExpiresTime = chatVolumeInstant(*v.ExpiresAt)
	}
	if v.WriteLock != nil {
		out.WriteLock = &chatv2.VolumeWriteLock{
			Holder:        v.WriteLock.Holder,
			AcquiredTime:  chatVolumeInstant(v.WriteLock.AcquiredAt),
			MaxExpiryTime: chatVolumeInstant(v.WriteLock.MaxExpiry),
		}
	}
	return out
}

func (h *volumeHandler) listChatVolumes(ctx context.Context, req chatv2.ListVolumesRequest) (apicontract.List[chatv2.Volume], error) {
	filter, ok := volumeListFilter(req.CreatorType, req.SessionID)
	if !ok {
		return apicontract.List[chatv2.Volume]{}, &apicontract.CallerError{
			Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed,
			Details: map[string][]string{"creatorType": {"must be human or agent"}},
		}
	}
	vols, err := h.volSvc.List(ctx, h.callerID(ctx), filter)
	if err != nil {
		return apicontract.List[chatv2.Volume]{}, chatVolumeFailure(err, "list volumes")
	}
	out := make([]chatv2.Volume, 0, len(vols))
	for _, v := range vols {
		out = append(out, chatVolumeOf(v, h.filesBrowsable(v)))
	}
	return apicontract.PageOf(out, req.Page), nil
}

func (h *volumeHandler) createChatVolume(ctx context.Context, req chatv2.CreateVolumeRequest) (chatv2.Volume, error) {
	in := volumeCreateInput{Name: req.Name, Description: derefString(req.Description), LinkedPath: derefString(req.LinkedPath), CopyFromPath: derefString(req.CopyFromPath)}
	if req.TTLSeconds != nil {
		in.TTL = new(time.Duration(*req.TTLSeconds) * time.Second)
	}
	opts, refusal := h.volumeCreateOptions(h.callerID(ctx), in)
	if refusal != nil {
		return chatv2.Volume{}, &apicontract.CallerError{
			Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: refusal.details,
		}
	}
	id, err := h.createVolume(ctx, opts)
	switch {
	case errors.Is(err, volume.ErrInvalidOptions):
		return chatv2.Volume{}, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: msgInvalidVolumeOptions, Details: in.invalidHostPathDetails(err)}
	case errors.Is(err, volume.ErrQuotaExceeded):
		return chatv2.Volume{}, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: "The volume would take the caller past their volume quota."}
	case err != nil:
		return chatv2.Volume{}, chatVolumeFailure(err, "create volume")
	}
	v, err := h.volSvc.Get(ctx, id)
	if err != nil {
		if clientCanceled(err) {
			return chatv2.Volume{}, err
		}
		return chatv2.Volume{}, volumeCreatedButUnreadable(id, err)
	}
	return chatVolumeOf(v, h.filesBrowsable(v)), nil
}

func (h *volumeHandler) readChatVolumeUsage(ctx context.Context, _ struct{}) (chatv2.VolumeUsage, error) {
	usage, err := h.userUsage(ctx, h.callerID(ctx))
	if err != nil {
		return chatv2.VolumeUsage{}, chatVolumeFailure(err, "volume usage")
	}
	return chatv2.VolumeUsage{
		UsedBytes: usage.used, LimitBytes: usage.limit, VolumeCount: usage.managed + usage.linked,
		ManagedCount: usage.managed, LinkedCount: usage.linked, HostPathsAllowed: h.hostPathsAllowed(),
		LinkedVolumesAllowed: h.linkedVolumesAllowed(),
	}, nil
}

func (h *volumeHandler) getChatVolume(ctx context.Context, req chatv2.VolumeRequest) (chatv2.Volume, error) {
	v, err := h.ownedVolume(ctx, h.callerID(ctx), req.ID)
	if isVolumeNotFound(err) {
		return chatv2.Volume{}, chatVolumeNotFound()
	}
	if err != nil {
		return chatv2.Volume{}, chatVolumeFailure(err, "get volume")
	}
	return chatVolumeOf(v, h.filesBrowsable(v)), nil
}

func (h *volumeHandler) deleteChatVolume(ctx context.Context, req chatv2.VolumeRequest) (struct{}, error) {
	err := h.deleteOwnedVolume(ctx, h.callerID(ctx), req.ID)
	var lockErr *volume.LockError
	switch {
	case err == nil:
		return struct{}{}, nil
	case isVolumeNotFound(err):
		return struct{}{}, chatVolumeNotFound()
	case errors.As(err, &lockErr):
		return struct{}{}, &apicontract.CallerError{Status: http.StatusConflict, Message: "The volume is being written to and was kept.", Cause: err}
	default:
		return struct{}{}, chatVolumeFailure(err, "delete volume")
	}
}

func (h *volumeHandler) listChatVolumeFiles(ctx context.Context, req chatv2.ListVolumeFilesRequest) (apicontract.List[chatv2.VolumeFile], error) {
	page, err := h.listVolumeFiles(ctx, req.ID, req.Page)
	if err != nil {
		return apicontract.List[chatv2.VolumeFile]{}, err
	}
	items := make([]chatv2.VolumeFile, 0, len(page.Files))
	for _, f := range page.Files {
		items = append(items, chatv2.VolumeFile{Path: f.Path, SizeBytes: f.Size, UpdatedTime: chatVolumeInstant(f.ModifiedAt)})
	}
	return apicontract.List[chatv2.VolumeFile]{Items: items, Total: page.TotalFiles}, nil
}

func (h *volumeHandler) downloadChatVolumeFile(ctx context.Context, req chatv2.DownloadVolumeFileRequest) (apicontract.StreamedFile, error) {
	file, err := h.downloadVolumeFile(ctx, req.ID, req.Path)
	if e, ok := errors.AsType[*apicontract.CallerError](err); ok && e.Status == http.StatusBadRequest {
		return file, &apicontract.CallerError{
			Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed,
			Details: map[string][]string{"path": {"must be a valid volume-relative file path"}}, Cause: e.Cause,
		}
	}
	return file, err
}
