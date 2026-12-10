// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

type VolumeFileResponse struct {
	Path      string  `json:"path"`
	SizeBytes int64   `json:"sizeBytes"`
	UpdatedAt *string `json:"updatedAt"`
}

const (
	listVolumeFilesFailed      = "Unable to list volume files."
	downloadVolumeFileFailed   = "Unable to download the volume file."
	volumeDownloadStallTimeout = time.Minute
	invalidVolumeFilePath      = "path must be a valid volume-relative file path."
	msgVolumeNewerFormat       = "The volume was saved by a newer version of Agent Mesh. Try again after the upgrade finishes."
)

type objectVolumeReader interface {
	ObjectVolumeStore() (*objectvol.Store, objectvol.Limits)
}

type storedVolumeFiles struct {
	store  *objectvol.Store
	ref    objectvol.Volume
	limits objectvol.Limits
}

func (h *volumeHandler) objectVolumeReaderFor(v *volume.Volume) (objectVolumeReader, bool) {
	reader, ok := h.volSvc.(objectVolumeReader)
	return reader, ok && !v.Linked && v.Generation != ""
}

func (h *volumeHandler) filesBrowsable(v *volume.Volume) bool {
	_, browsable := h.objectVolumeReaderFor(v)
	return browsable
}

func (h *volumeHandler) volumeFiles(ctx context.Context, id string) (storedVolumeFiles, error) {
	v, err := h.ownedVolume(ctx, h.callerID(ctx), id)
	if err != nil {
		return storedVolumeFiles{}, err
	}
	reader, browsable := h.objectVolumeReaderFor(v)
	if !browsable {
		return storedVolumeFiles{}, &apicontract.CallerError{
			Status: http.StatusConflict, Message: "File browsing and downloads require an object-store volume.",
		}
	}
	store, limits := reader.ObjectVolumeStore()
	if store == nil {
		return storedVolumeFiles{}, volume.ErrStoreUnavailable
	}
	return storedVolumeFiles{
		store: store, ref: objectvol.Volume{Owner: v.UserID, ID: v.ID, Generation: v.Generation}, limits: limits,
	}, nil
}

func (h *volumeHandler) listVolumeFiles(ctx context.Context, id string, page apicontract.Page) (objectvol.FilePage, error) {
	stored, err := h.volumeFiles(ctx, id)
	if err != nil {
		return objectvol.FilePage{}, volumeFileFailure(err, listVolumeFilesFailed)
	}
	offset := (page.Number - 1) * page.Size
	files, err := stored.store.LatestFiles(ctx, stored.ref, offset, page.Size)
	if err != nil {
		return objectvol.FilePage{}, volumeFileFailure(err, listVolumeFilesFailed)
	}
	return files, nil
}

func (h *volumeHandler) downloadVolumeFile(ctx context.Context, id, filePath string) (apicontract.StreamedFile, error) {
	stored, err := h.volumeFiles(ctx, id)
	if err != nil {
		return apicontract.StreamedFile{}, volumeFileFailure(err, downloadVolumeFileFailed)
	}
	body, file, err := stored.store.OpenFile(ctx, stored.ref, filePath, stored.limits)
	if _, unsafe := errors.AsType[*objectvol.UnsafePathError](err); unsafe {
		return apicontract.StreamedFile{}, &apicontract.CallerError{
			Status: http.StatusBadRequest, Message: invalidVolumeFilePath, Cause: err,
		}
	}
	if err != nil {
		return apicontract.StreamedFile{}, volumeFileFailure(err, downloadVolumeFileFailed)
	}

	return apicontract.StreamedFile{
		ContentType:  "application/octet-stream",
		StallTimeout: volumeDownloadStallTimeout,
		Filename:     path.Base(file.Path),
		Headers:      map[string]string{"Cache-Control": "private, no-store"},
		Write: func(w io.Writer, _ func()) (map[string]string, error) {
			_, copyErr := io.Copy(w, body)
			err := errors.Join(copyErr, body.Close())
			if _, corrupt := errors.AsType[*objectvol.CorruptBlobError](err); corrupt {
				h.logger.ErrorContext(ctx, "stored volume file failed its integrity check", "volumeID", id)
			} else if err != nil && ctx.Err() == nil {
				h.logger.WarnContext(ctx, "volume file download was interrupted", "volumeID", id)
			}
			return nil, err
		},
	}, nil
}

func volumeFileFailure(err error, fallback string) *apicontract.CallerError {
	if e, ok := errors.AsType[*apicontract.CallerError](err); ok {
		return e
	}
	if _, unsupported := errors.AsType[*objectvol.UnsupportedFormatError](err); unsupported {
		return &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: msgVolumeNewerFormat, Cause: err}
	}
	switch {
	case isVolumeNotFound(err):
		return &apicontract.CallerError{Status: http.StatusNotFound, Message: msgChatVolumeNotFound, Cause: err}
	case errors.Is(err, objectvol.ErrFileNotFound):
		return &apicontract.CallerError{Status: http.StatusNotFound, Message: "The saved volume file was not found.", Cause: err}
	case errors.Is(err, volume.ErrStoreUnavailable):
		return &apicontract.CallerError{Status: http.StatusServiceUnavailable, Message: msgVolumeStoreUnavailable, Cause: err}
	case errors.Is(err, objectvol.ErrFileTooLarge):
		return &apicontract.CallerError{Status: http.StatusRequestEntityTooLarge, Message: "The saved file exceeds the configured volume size limit.", Cause: err}
	default:
		if _, corrupt := errors.AsType[*objectvol.CorruptBlobError](err); corrupt {
			fallback = "The saved volume file is corrupt."
		}
		return &apicontract.CallerError{Status: http.StatusInternalServerError, Message: fallback, Cause: err}
	}
}

func (h *volumeHandler) writeVolumeFileFailure(w http.ResponseWriter, r *http.Request, err error, fallback, logMsg string) {
	refusal := volumeFileFailure(err, fallback)
	if refusal.Status >= http.StatusInternalServerError && r.Context().Err() == nil {
		h.logger.ErrorContext(r.Context(), logMsg, "volumeID", r.PathValue("id"), "httpStatus", refusal.Status, "error", err)
	}
	writeError(w, refusal.Status, refusal.Message)
}

func (h *volumeHandler) handleListVolumeFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !volume.ValidID(id) {
		writeError(w, http.StatusBadRequest, errVolumePathID)
		return
	}
	pageNumber, pageSize, err := parsePagination(r)
	if err != nil || pageNumber > apicontract.MaxPageNumber {
		writeError(w, http.StatusBadRequest, "Use a pageNumber from 1 to 1000000 and a pageSize from 1 to 100.")
		return
	}
	page := apicontract.Page{Number: pageNumber, Size: pageSize}
	files, err := h.listVolumeFiles(r.Context(), id, page)
	if err != nil {
		h.writeVolumeFileFailure(w, r, err, listVolumeFilesFailed, "volume file list failed")
		return
	}
	items := make([]VolumeFileResponse, 0, len(files.Files))
	for _, f := range files.Files {
		item := VolumeFileResponse{Path: f.Path, SizeBytes: f.Size}
		if !f.ModifiedAt.IsZero() {
			item.UpdatedAt = new(epochMsToISO8601(f.ModifiedAt.UnixMilli()))
		}
		items = append(items, item)
	}
	apicontract.WriteList(w, items, page, files.TotalFiles)
}

func (h *volumeHandler) handleDownloadVolumeFile(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "Use GET to download a volume file.")
		return
	}
	id := r.PathValue("id")
	if !volume.ValidID(id) {
		writeError(w, http.StatusBadRequest, errVolumePathID)
		return
	}
	file, err := h.downloadVolumeFile(r.Context(), id, r.URL.Query().Get("path"))
	if err != nil {
		h.writeVolumeFileFailure(w, r, err, downloadVolumeFileFailed, "volume file download failed")
		return
	}
	file.WriteTo(w)
}
