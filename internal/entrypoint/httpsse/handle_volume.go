// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	coreauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const (
	errVolumeNotFound          = "volume not found"
	errVolumePathID            = "path id must be a volume id"
	msgVolumeStoreUnavailable  = "The volume store cannot be reached. Try again later."
	msgVolumeCreatedUnreadable = "The volume was created with id %s but could not be read back. Do not create it again; get it by id."
	msgInvalidHostPath         = "must be an absolute path to an existing directory that is not a symlink"
	msgInvalidVolumeOptions    = "The volume options are not valid."
)

func volumesAvailable(core *entrypoint.GatewayCore) bool {
	reg := core.Services().FeatureRegistry()
	return reg != nil && reg.IsEnabled(features.KeyVolumes) && core.Services().Volumes() != nil
}

func volumeCreatedButUnreadable(id string, err error) *apicontract.CallerError {
	return &apicontract.CallerError{
		Status:  http.StatusInternalServerError,
		Message: fmt.Sprintf(msgVolumeCreatedUnreadable, id),
		Cause:   err,
	}
}

func writeVolumeFailure(w http.ResponseWriter, logger *slog.Logger, message, logMsg string, err error) {
	if clientCanceled(err) {
		writeError(w, statusClientClosed, msgRequestCanceled)
		return
	}
	logger.Error(logMsg, "error", err)
	if errors.Is(err, volume.ErrStoreUnavailable) {
		writeError(w, http.StatusServiceUnavailable, msgVolumeStoreUnavailable)
		return
	}
	writeError(w, http.StatusInternalServerError, message)
}

type volumeHandler struct {
	core   *entrypoint.GatewayCore
	volSvc volume.Service
	audit  coreauth.AuditLogger
	logger *slog.Logger
}

func (a *HTTPSSEAdapter) registerVolumeRoutes(mux *http.ServeMux, volH *volumeHandler) {
	a.wireRoute(mux, RouteRegistration{Method: "POST", Path: "/api/v1/volumes", Scope: rbac.ScopeVolumeCreate}, volH.handleCreate)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: "/api/v1/volumes", Scope: rbac.ScopeVolumeRead}, volH.handleList)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: "/api/v1/volumes/{id}", Scope: rbac.ScopeVolumeRead}, volH.handleGet)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: "/api/v1/volumes/{id}", Scope: rbac.ScopeVolumeDelete}, volH.handleDelete)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: "/api/v1/user/volumes/usage", Scope: rbac.ScopeVolumeRead}, volH.handleUserUsage)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: "/api/v1/volumes/{id}/files", Scope: rbac.ScopeVolumeRead}, volH.handleListVolumeFiles)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: "/api/v1/volumes/{id}/files/download", Scope: rbac.ScopeVolumeRead}, volH.handleDownloadVolumeFile)
	a.mountChatV2(mux, volH.chatV2Routes())
}

type CreateVolumeRequest struct {
	Name         string  `json:"name"`
	Description  string  `json:"description,omitempty"`
	TTL          *string `json:"ttl,omitempty"`
	LinkedPath   string  `json:"linkedPath,omitempty"`
	CopyFromPath string  `json:"copyFromPath,omitempty"`
}

type VolumeResponse struct {
	ID          string             `json:"id"`
	Name        string             `json:"name"`
	Description string             `json:"description"`
	UserID      string             `json:"userId"`
	CreatedBy   string             `json:"createdBy"`
	UpdatedBy   string             `json:"updatedBy"`
	CreatorType string             `json:"creatorType"`
	CreatorName string             `json:"creatorName"`
	CreatedTime string             `json:"createdAt"`
	UpdatedTime string             `json:"updatedAt"`
	LastAccess  string             `json:"lastAccess"`
	TTL         *string            `json:"ttl,omitempty"`
	ExpiresAt   *string            `json:"expiresAt,omitempty"`
	SizeBytes   int64              `json:"sizeBytes"`
	WriteLock   *WriteLockResponse `json:"writeLock"`
	Kind        string             `json:"kind"`
	LinkedPath  string             `json:"linkedPath,omitempty"`
	Browsable   bool               `json:"browsable"`
}

type UserVolumeUsageResponse struct {
	UsedBytes            int64 `json:"usedBytes"`
	LimitBytes           int64 `json:"limitBytes"`
	VolumeCount          int   `json:"volumeCount"`
	ManagedCount         int   `json:"managedCount"`
	LinkedCount          int   `json:"linkedCount"`
	HostPathsAllowed     bool  `json:"hostPathsAllowed"`
	LinkedVolumesAllowed bool  `json:"linkedVolumesAllowed"`
}

type WriteLockResponse struct {
	Holder     string `json:"holder"`
	AcquiredAt string `json:"acquiredAt"`
	MaxExpiry  string `json:"maxExpiry"`
}

var errVolumeOfAnotherUser = errors.New(errVolumeNotFound)

type volumeCreateInput struct {
	Name         string
	Description  string
	TTL          *time.Duration
	LinkedPath   string
	CopyFromPath string
}

type volumeCreateRefusal struct {
	message string
	details map[string][]string
}

func (e *volumeCreateRefusal) Error() string { return e.message }

func writeVolumeRefusal(w http.ResponseWriter, logger *slog.Logger, refusal *volumeCreateRefusal) {
	errID := idgen.New()
	logger.Warn(apicontract.MsgHTTPErrorResponse, "errorId", errID, "httpStatus", http.StatusBadRequest)
	writeJSON(w, http.StatusBadRequest, ErrorResponse{Message: refusal.message, ErrorID: errID, ValidationDetails: refusal.details})
}

func (h *volumeHandler) hostPathsAllowed() bool {
	return h.core.Config().AllowHostPathVolumes
}

func (h *volumeHandler) linkedVolumesAllowed() bool {
	cfg := h.core.Config()
	if !cfg.AllowHostPathVolumes || volume.ObjectStoreBacked(h.volSvc) {
		return false
	}
	return !cfg.RequireContainerMountForLinked || volume.DefaultHostMountScope() != ""
}

func (h *volumeHandler) volumeCreateOptions(userID string, in volumeCreateInput) (volume.CreateOptions, *volumeCreateRefusal) {
	cfg := h.core.Config()
	if in.LinkedPath != "" && in.CopyFromPath != "" {
		return volume.CreateOptions{}, &volumeCreateRefusal{
			message: "linkedPath and copyFromPath are mutually exclusive",
			details: map[string][]string{"linkedPath": {"must not be set with copyFromPath"}, "copyFromPath": {"must not be set with linkedPath"}},
		}
	}
	if (in.LinkedPath != "" || in.CopyFromPath != "") && !cfg.AllowHostPathVolumes {
		return volume.CreateOptions{}, &volumeCreateRefusal{
			message: "host-path volumes are not enabled on this deployment (requires AllowHostPathVolumes in config)",
			details: map[string][]string{in.hostPathField(): {"requires host-path volumes to be enabled"}},
		}
	}
	if in.LinkedPath != "" && volume.ObjectStoreBacked(h.volSvc) {
		return volume.CreateOptions{}, &volumeCreateRefusal{
			message: "linked volumes are not supported when volumes are kept in object storage; copy the folder with copyFromPath or create an empty volume instead",
			details: map[string][]string{"linkedPath": {"is not supported when volumes are kept in object storage"}},
		}
	}

	opts := volume.CreateOptions{
		Name:         in.Name,
		Description:  in.Description,
		UserID:       userID,
		CreatorType:  volume.CallerHuman,
		CreatorName:  userID,
		ExternalPath: in.LinkedPath,
		CopyFromPath: in.CopyFromPath,
		TTL:          in.TTL,
	}

	if in.LinkedPath != "" {
		scope := volume.DefaultHostMountScope()
		switch {
		case scope == "" && cfg.RequireContainerMountForLinked:
			return volume.CreateOptions{}, &volumeCreateRefusal{
				message: "linked volumes require container.host_mount_scope to be set when the STR runs in a container; " +
					"set SAM_CONTAINER_HOST_MOUNT_SCOPE to a directory containing the linked path, or use a managed (copy-from-dir) volume instead",
				details: map[string][]string{"linkedPath": {"requires a container host mount scope"}},
			}
		case scope != "":
			containerPath, mapErr := volume.MapResolvedHostToContainer(scope, in.LinkedPath)
			switch {
			case mapErr == nil:
				opts.ExternalPathContainer = containerPath
			case cfg.RequireContainerMountForLinked:
				return volume.CreateOptions{}, &volumeCreateRefusal{
					message: "linked path " + in.LinkedPath + " is not under the container host mount scope " + scope + " once its symlinks are resolved" +
						" — pick a path under the scope, set SAM_CONTAINER_HOST_MOUNT_SCOPE to a parent directory, or use a managed (copy-from-dir) volume instead",
					details: map[string][]string{"linkedPath": {"must be within the configured container host mount scope"}},
				}
			}
		}
	}
	return opts, nil
}

func (in volumeCreateInput) hostPathField() string {
	switch {
	case in.LinkedPath != "":
		return "linkedPath"
	case in.CopyFromPath != "":
		return "copyFromPath"
	default:
		return ""
	}
}

func (in volumeCreateInput) invalidHostPathDetails(err error) map[string][]string {
	field := in.hostPathField()
	if field == "" || !errors.Is(err, volume.ErrInvalidHostPath) {
		return nil
	}
	return map[string][]string{field: {msgInvalidHostPath}}
}

func volumeCreateAction(opts volume.CreateOptions) string {
	switch {
	case opts.ExternalPath != "":
		return coreauth.VolumeChangeLink
	case opts.CopyFromPath != "":
		return coreauth.VolumeChangeSeed
	default:
		return coreauth.VolumeChangeCreate
	}
}

func (h *volumeHandler) createVolume(ctx context.Context, opts volume.CreateOptions) (string, error) {
	id, err := h.volSvc.Create(ctx, opts)
	if err != nil {
		return "", err
	}
	h.auditVolumeChange(ctx, opts.UserID, volumeCreateAction(opts), &volume.Volume{
		ID: id, UserID: opts.UserID, CreatorType: opts.CreatorType, CreatorName: opts.CreatorName,
	})
	return id, nil
}

func (h *volumeHandler) ownedVolume(ctx context.Context, userID, volumeID string) (*volume.Volume, error) {
	v, err := h.volSvc.Get(ctx, volumeID)
	if err != nil {
		return nil, err
	}
	if !artifact.SameOwner(v.UserID, userID) {
		return nil, errVolumeOfAnotherUser
	}
	return v, nil
}

func isVolumeNotFound(err error) bool {
	return errors.Is(err, volume.ErrNotFound) || errors.Is(err, errVolumeOfAnotherUser)
}

func (h *volumeHandler) deleteOwnedVolume(ctx context.Context, userID, volumeID string) error {
	v, err := h.ownedVolume(ctx, userID, volumeID)
	if err != nil {
		return err
	}
	if err := volume.DeleteChecked(ctx, h.volSvc, v, volume.CallerHuman); err != nil {
		return err
	}
	h.auditVolumeChange(ctx, userID, coreauth.VolumeChangeDelete, v)
	return nil
}

func (h *volumeHandler) auditVolumeChange(ctx context.Context, actor, action string, v *volume.Volume) {
	if h.audit == nil {
		return
	}
	h.audit.LogVolumeChange(ctx, coreauth.VolumeChangeEvent{
		Actor:       actor,
		VolumeID:    v.ID,
		Action:      action,
		OwnerID:     v.UserID,
		CreatorType: string(v.CreatorType),
		CreatorName: v.CreatorName,
	})
}

type userVolumeUsage struct {
	used, limit     int64
	managed, linked int
}

func (h *volumeHandler) userUsage(ctx context.Context, userID string) (userVolumeUsage, error) {
	used, err := h.volSvc.UserUsage(ctx, userID)
	if err != nil {
		return userVolumeUsage{}, fmt.Errorf("compute usage: %w", err)
	}
	vols, err := h.volSvc.List(ctx, userID, volume.ListFilter{})
	if err != nil {
		return userVolumeUsage{}, fmt.Errorf("list volumes: %w", err)
	}
	usage := userVolumeUsage{used: used, limit: h.volSvc.PerUserQuotaBytes()}
	for _, v := range vols {
		if v.Linked {
			usage.linked++
		} else {
			usage.managed++
		}
	}
	return usage, nil
}

func volumeListFilter(creatorType, sessionID string) (volume.ListFilter, bool) {
	var filter volume.ListFilter
	if creatorType != "" {
		callerType := volume.CallerType(creatorType)
		if callerType != volume.CallerHuman && callerType != volume.CallerAgent {
			return filter, false
		}
		filter.CreatorType = &callerType
	}
	if sessionID != "" {
		filter.SessionID = &sessionID
	}
	return filter, true
}

func (h *volumeHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	cfg := h.core.Config()
	userID := auth.UserIDFromRequest(r, cfg.DefaultUserIdentity)

	var req CreateVolumeRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}

	in := volumeCreateInput{Name: req.Name, Description: req.Description, LinkedPath: req.LinkedPath, CopyFromPath: req.CopyFromPath}
	opts, refusal := h.volumeCreateOptions(userID, in)
	if refusal != nil {
		writeVolumeRefusal(w, h.logger, refusal)
		return
	}

	if req.TTL != nil {
		ttl, err := time.ParseDuration(*req.TTL)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid ttl: "+err.Error())
			return
		}
		opts.TTL = &ttl
	}

	id, err := h.createVolume(r.Context(), opts)
	if err != nil {
		switch {
		case errors.Is(err, volume.ErrInvalidOptions):
			writeVolumeRefusal(w, h.logger, &volumeCreateRefusal{message: msgInvalidVolumeOptions, details: in.invalidHostPathDetails(err)})
			return
		case errors.Is(err, volume.ErrQuotaExceeded):
			writeError(w, http.StatusRequestEntityTooLarge, err.Error())
			return
		}
		writeVolumeFailure(w, h.logger, "failed to create volume", "create volume", err)
		return
	}

	v, err := h.volSvc.Get(r.Context(), id)
	if err != nil {
		if clientCanceled(err) {
			writeError(w, statusClientClosed, msgRequestCanceled)
			return
		}
		h.logger.Error("get created volume", "volumeID", id, "error", err)
		writeError(w, http.StatusInternalServerError, volumeCreatedButUnreadable(id, err).Message)
		return
	}

	writeJSON(w, http.StatusCreated, volumeToResponse(v, h.filesBrowsable(v)))
}

func (h *volumeHandler) handleUserUsage(w http.ResponseWriter, r *http.Request) {
	cfg := h.core.Config()
	userID := auth.UserIDFromRequest(r, cfg.DefaultUserIdentity)

	usage, err := h.userUsage(r.Context(), userID)
	if err != nil {
		writeVolumeFailure(w, h.logger, "failed to compute usage", "user usage", err)
		return
	}
	writeJSON(w, http.StatusOK, UserVolumeUsageResponse{
		UsedBytes:            usage.used,
		LimitBytes:           usage.limit,
		VolumeCount:          usage.managed + usage.linked,
		ManagedCount:         usage.managed,
		LinkedCount:          usage.linked,
		HostPathsAllowed:     h.hostPathsAllowed(),
		LinkedVolumesAllowed: h.linkedVolumesAllowed(),
	})
}

func (h *volumeHandler) handleList(w http.ResponseWriter, r *http.Request) {
	cfg := h.core.Config()
	userID := auth.UserIDFromRequest(r, cfg.DefaultUserIdentity)

	filter, ok := volumeListFilter(r.URL.Query().Get("creatorType"), r.URL.Query().Get("sessionId"))
	if !ok {
		writeError(w, http.StatusBadRequest,
			"creatorType must be 'human' or 'agent'")
		return
	}

	volumes, err := h.volSvc.List(r.Context(), userID, filter)
	if err != nil {
		writeVolumeFailure(w, h.logger, "failed to list volumes", "list volumes", err)
		return
	}

	page, pageSize, pageErr := parsePagination(r)
	if pageErr != nil {
		writeError(w, http.StatusBadRequest, pageErr.Error())
		return
	}

	total := len(volumes)

	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := start + pageSize
	if end > total {
		end = total
	}
	pageItems := volumes[start:end]

	items := make([]VolumeResponse, 0, len(pageItems))
	for _, v := range pageItems {
		items = append(items, volumeToResponse(v, h.filesBrowsable(v)))
	}

	writeJSON(w, http.StatusOK, PaginatedResponse[VolumeResponse]{
		Data: items,
		Meta: PaginationMeta{Pagination: newPaginationInfo(page, pageSize, total)},
	})
}

func (h *volumeHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	cfg := h.core.Config()
	userID := auth.UserIDFromRequest(r, cfg.DefaultUserIdentity)

	id := r.PathValue("id")
	if !volume.ValidID(id) {
		writeError(w, http.StatusBadRequest, errVolumePathID)
		return
	}
	v, err := h.ownedVolume(r.Context(), userID, id)
	if err != nil {
		if isVolumeNotFound(err) {
			writeError(w, http.StatusNotFound, errVolumeNotFound)
			return
		}
		writeVolumeFailure(w, h.logger, "failed to get volume", "get volume", err)
		return
	}

	writeJSON(w, http.StatusOK, volumeToResponse(v, h.filesBrowsable(v)))
}

func (h *volumeHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	cfg := h.core.Config()
	userID := auth.UserIDFromRequest(r, cfg.DefaultUserIdentity)

	id := r.PathValue("id")
	if !volume.ValidID(id) {
		writeError(w, http.StatusBadRequest, errVolumePathID)
		return
	}
	err := h.deleteOwnedVolume(r.Context(), userID, id)
	if err != nil {
		var lockErr *volume.LockError
		switch {
		case isVolumeNotFound(err):
			writeError(w, http.StatusNotFound, errVolumeNotFound)
		case errors.Is(err, volume.ErrPermission):
			writeError(w, http.StatusForbidden, "insufficient permissions")
		case errors.As(err, &lockErr):
			writeError(w, http.StatusConflict, "volume is locked: "+err.Error())
		default:
			writeVolumeFailure(w, h.logger, "failed to delete volume", "delete volume", err)
		}
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func volumeToResponse(v *volume.Volume, browsable bool) VolumeResponse {
	createdTime := v.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000+00:00")
	resp := VolumeResponse{
		ID:          v.ID,
		Name:        v.Name,
		Description: v.Description,
		UserID:      v.UserID,
		CreatedBy:   v.UserID,
		UpdatedBy:   v.UserID,
		CreatorType: string(v.CreatorType),
		CreatorName: v.CreatorName,
		CreatedTime: createdTime,
		UpdatedTime: createdTime,
		LastAccess:  v.LastAccess.UTC().Format("2006-01-02T15:04:05.000000+00:00"),
		SizeBytes:   v.SizeBytes,
		Browsable:   browsable,
	}

	if v.Linked {
		resp.Kind = "linked"
		resp.LinkedPath = v.ExternalPath
		resp.SizeBytes = 0
	} else {
		resp.Kind = "managed"
	}

	if v.TTL != nil {
		s := v.TTL.String()
		resp.TTL = &s
	}
	if v.ExpiresAt != nil {
		s := v.ExpiresAt.UTC().Format("2006-01-02T15:04:05.000000+00:00")
		resp.ExpiresAt = &s
	}
	if v.WriteLock != nil {
		resp.WriteLock = &WriteLockResponse{
			Holder:     v.WriteLock.Holder,
			AcquiredAt: v.WriteLock.AcquiredAt.UTC().Format("2006-01-02T15:04:05.000000+00:00"),
			MaxExpiry:  v.WriteLock.MaxExpiry.UTC().Format("2006-01-02T15:04:05.000000+00:00"),
		}
	}

	return resp
}
