// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const projectSessionPrefix = "project-"

func resolveMimeType(filename, providedMIME string, content []byte) string {
	normalized := strings.ToLower(strings.TrimSpace(strings.SplitN(providedMIME, ";", 2)[0]))
	if normalized != "" && normalized != "application/octet-stream" {
		return normalized
	}
	if filename != "" {
		if ext := strings.ToLower(filepath.Ext(filename)); ext != "" {
			if mapped := mime.TypeByExtension(ext); mapped != "" {
				if idx := strings.Index(mapped, ";"); idx > 0 {
					mapped = strings.TrimSpace(mapped[:idx])
				}
				return mapped
			}
		}
	}
	octetStream := "application/octet-stream"
	if len(content) > 0 {
		detected := strings.SplitN(http.DetectContentType(content), ";", 2)[0]
		detected = strings.TrimSpace(detected)
		if detected != "" && detected != octetStream {
			return detected
		}
	}
	return octetStream
}

type projectArtifactHandler struct {
	core        *entrypoint.GatewayCore
	projectRepo *store.ProjectRepo
	artSvc      *artifact.ScopedService
	logger      *slog.Logger

	allCache *artifactCache

	indexer *projectIndexer
}

func (h *projectArtifactHandler) invalidateAllCache(userID string) {
	if h.allCache != nil {
		h.allCache.invalidate(userID)
	}
}

type UploadedFileInfo struct {
	Filename string `json:"filename"`
	Size     int    `json:"size"`
	MIMEType string `json:"mimeType"`
}

func (h *projectArtifactHandler) requireArtifactOwnership(w http.ResponseWriter, r *http.Request, projectID, userID, action string) (*store.Project, bool) {
	project, err := checkProjectOwnership(r.Context(), h.projectRepo, h.logger, projectID, userID)
	if err != nil {
		writeOwnershipError(w, err, "not authorized to "+action+" this project's artifacts")
		return nil, false
	}
	return project, true
}

func (h *projectArtifactHandler) resolveArtifactContext(w http.ResponseWriter, r *http.Request, action string) (projectID, userID, storageSessionID string, ok bool) {
	projectID = r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID = resolveUserID(r, h.core)
	if _, ok = h.requireArtifactOwnership(w, r, projectID, userID, action); !ok {
		return
	}
	storageSessionID = projectSessionPrefix + projectID
	ok = true
	return
}

func (h *projectArtifactHandler) handleAdd(w http.ResponseWriter, r *http.Request) {
	projectID, userID, _, ok := h.resolveArtifactContext(w, r, "upload to")
	if !ok {
		return
	}

	maxSize := int64(h.core.Config().GatewayArtifactContentLimitBytes)
	if maxSize <= 0 {
		maxSize = 10_000_000
	}
	if err := r.ParseMultipartForm(maxSize); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart form or file too large")
		return
	}

	var fileMetadata map[string]map[string]any
	if metaStr := r.FormValue("fileMetadata"); metaStr != "" {
		fileMetadata = parseFileMetadata(metaStr, projectID, h.logger)
	}

	var uploaded []UploadedFileInfo
	needsProcessing := false

	if r.MultipartForm != nil && r.MultipartForm.File != nil {
		for _, fileHeaders := range r.MultipartForm.File {
			for _, fh := range fileHeaders {
				if problem := uploadNameProblem(fh.Filename); problem != "" {
					writeError(w, http.StatusBadRequest, problem)
					return
				}
			}
		}
		for fieldName, fileHeaders := range r.MultipartForm.File {
			for _, fh := range fileHeaders {
				f, err := fh.Open()
				if err != nil {
					h.logger.Warn("open uploaded file error", "field", fieldName, "error", err)
					continue
				}
				content, err := io.ReadAll(f)
				_ = f.Close()
				if err != nil {
					h.logger.Warn("read uploaded file error", "field", fieldName, "error", err)
					continue
				}
				info, indexable, err := h.storeProjectFile(r.Context(), userID, projectID, projectFile{
					Name: fh.Filename, ContentType: fh.Header.Get("Content-Type"), Content: content, Custom: fileMetadata[fh.Filename],
				})
				if err != nil {
					h.logger.Error("save project artifact error", "filename", fh.Filename, "error", err)
					continue
				}
				uploaded = append(uploaded, info)
				needsProcessing = needsProcessing || indexable
			}
		}
	}

	if uploaded == nil {
		uploaded = []UploadedFileInfo{}
	}

	if len(uploaded) > 0 {
		h.invalidateAllCache(userID)
	}

	if needsProcessing {
		if taskID := h.indexer.startIndexRebuild(w, r, projectID, userID); taskID != "" {
			writeJSON(w, http.StatusAccepted, map[string]any{"uploaded": uploaded})
			return
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"uploaded": uploaded,
	})
}

func (h *projectArtifactHandler) handleUpdateMetadata(w http.ResponseWriter, r *http.Request) {
	projectID, userID, _, ok := h.resolveArtifactContext(w, r, "modify")
	if !ok {
		return
	}
	filename := r.PathValue("filename")

	var req struct {
		Description *string `json:"description"`
	}
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}

	if fail := h.describeProjectFile(r.Context(), userID, projectID, filename, req.Description); fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"message": "Artifact metadata updated successfully",
	})
}

func (h *projectArtifactHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	projectID, userID, _, ok := h.resolveArtifactContext(w, r, "delete from")
	if !ok {
		return
	}
	filename := r.PathValue("filename")
	existed, fail := h.removeProjectFile(r.Context(), userID, projectID, filename)
	if fail != nil {
		fail.write(w)
		return
	}

	if existed {
		if taskID := h.indexer.startIndexRebuild(w, r, projectID, userID); taskID != "" {
			writeJSON(w, http.StatusAccepted, map[string]any{"deleted": true, "filename": filename})
			return
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

func parseFileMetadata(metaStr, projectID string, logger *slog.Logger) map[string]map[string]any {
	var raw map[string]any
	if err := json.Unmarshal([]byte(metaStr), &raw); err != nil {
		logger.Warn("unmarshal project artifact fileMetadata", "projectID", projectID, "error", err)
		return nil
	}
	result := make(map[string]map[string]any, len(raw))
	for k, v := range raw {
		switch val := v.(type) {
		case string:
			result[k] = map[string]any{"description": val}
		case map[string]any:
			result[k] = val
		default:
			logger.Warn("unexpected fileMetadata value type", "key", k)
		}
	}
	return result
}

func countProjectArtifacts(ctx context.Context, artSvc *artifact.ScopedService, requester, ownerID, projectID string) int {
	storageSessionID := projectSessionPrefix + projectID
	scope := artifact.KeyScope{
		AppName:   artSvc.Namespace,
		UserID:    ownerID,
		SessionID: storageSessionID,
	}

	keys, err := artSvc.Inner.ListKeys(ctx, scope)
	if err != nil {
		return 0
	}

	count := 0
	for _, key := range keys {
		if artifact.IsInternalArtifact(key) || refusesForeignUserScopedName(requester, ownerID, key) {
			continue
		}
		if isWorkingByCompanion(ctx, artSvc, ownerID, storageSessionID, key) {
			continue
		}
		count++
	}
	return count
}
