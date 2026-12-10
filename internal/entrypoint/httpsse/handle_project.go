// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/indexing/convert"
)

const errProjectNotFound = "project not found"

const errProjectNameExists = "a project with this name already exists"

const maxProjectNameLength = 255

const errProjectNameInvalid = "name is required (1-255 characters)"

const errProjectDescriptionTooLongFmt = "description must be %d characters or fewer (got %d)"

const zipArtifactDir = "artifacts/"

const (
	maxPerFileUploadBytes = 50 << 20
	maxZipUploadBytes     = 100 << 20
	maxProjectSizeBytes   = 100 << 20
)

type projectHandler struct {
	core            *entrypoint.GatewayCore
	projectRepo     *store.ProjectRepo
	projectUserRepo *store.ProjectUserRepo
	sessRepo        *store.SessionRepo
	artSvc          *artifact.ScopedService
	logger          *slog.Logger
	indexer         *projectIndexer
	memoryTimeout   time.Duration

	softDeleteProject func(ctx context.Context, projectID, userID string) error
}

func countUserText(s string) int {
	return utf8.RuneCountInString(strings.ReplaceAll(s, "\r\n", "\n"))
}

func (h *projectHandler) checkDescriptionLength(description *string) error {
	if description == nil {
		return nil
	}
	limit := h.core.Config().GatewayMaxProjectDescriptionChars
	if limit <= 0 {
		return nil
	}
	if got := countUserText(*description); got > limit {
		return fmt.Errorf(errProjectDescriptionTooLongFmt, limit, got)
	}
	return nil
}

func (h *projectHandler) checkInstructionsLength(systemPrompt *string) error {
	if systemPrompt == nil {
		return nil
	}
	limit := h.core.Config().GatewayMaxProjectInstructionsChars
	if limit <= 0 {
		return nil
	}
	if got := countUserText(*systemPrompt); got > limit {
		return fmt.Errorf("instructions must be %d characters or fewer (got %d)", limit, got)
	}
	return nil
}

type CreateProjectRequest struct {
	Name           string  `json:"name"`
	Description    *string `json:"description"`
	SystemPrompt   *string `json:"systemPrompt"`
	DefaultAgentID *string `json:"defaultAgentId"`
}

type UpdateProjectRequest struct {
	Name           *string `json:"name"`
	Description    *string `json:"description"`
	SystemPrompt   *string `json:"systemPrompt"`
	DefaultAgentID *string `json:"defaultAgentId"`
}

type ProjectResponse struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	UserID         string  `json:"userId"`
	CreatedBy      string  `json:"createdBy"`
	Description    *string `json:"description"`
	SystemPrompt   *string `json:"systemPrompt"`
	DefaultAgentID *string `json:"defaultAgentId"`
	ArtifactCount  *int    `json:"artifactCount"`
	IsPinned       bool    `json:"isPinned"`
	CreatedTime    string  `json:"createdAt"`
	UpdatedTime    *string `json:"updatedAt"`
}

var (
	errOwnerNotFound  = errors.New("project not found")
	errOwnerForbidden = errors.New("forbidden")
)

func checkProjectOwnership(ctx context.Context, repo *store.ProjectRepo, logger *slog.Logger, projectID, userID string) (*store.Project, error) {
	project, err := repo.GetByID(ctx, projectID)
	if err != nil {
		logger.Error("get project error", "projectID", projectID, "error", err)
		return nil, err
	}
	if project == nil {
		return nil, errOwnerNotFound
	}
	if !artifact.SameOwner(project.UserID, userID) {
		return nil, errOwnerForbidden
	}
	return project, nil
}

func writeOwnershipError(w http.ResponseWriter, err error, forbiddenMsg string) {
	switch {
	case errors.Is(err, errOwnerNotFound):
		writeError(w, http.StatusNotFound, errProjectNotFound)
	case errors.Is(err, errOwnerForbidden):
		writeError(w, http.StatusForbidden, forbiddenMsg)
	default:
		writeError(w, http.StatusInternalServerError, errInternal)
	}
}

func (h *projectHandler) createProjectWithOwner(ctx context.Context, project *store.Project) error {
	if err := h.projectRepo.Create(ctx, project); err != nil {
		return err
	}
	pu := &store.ProjectUser{
		ProjectID:     project.ID,
		UserID:        project.UserID,
		Role:          "owner",
		AddedByUserID: project.UserID,
	}
	if err := h.projectUserRepo.AddUser(ctx, pu); err != nil {
		h.logger.Error("add owner association error", "projectID", project.ID, "userID", project.UserID, "error", err)
	}
	return nil
}

func (h *projectHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateProjectRequest
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/") || strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			if err2 := r.ParseForm(); err2 != nil {
				writeError(w, http.StatusBadRequest, "invalid request body")
				return
			}
		}
		req.Name = r.FormValue("name")
		if desc := r.FormValue("description"); desc != "" {
			req.Description = &desc
		}
		if sp := r.FormValue("systemPrompt"); sp != "" {
			req.SystemPrompt = &sp
		}
		if da := r.FormValue("defaultAgentId"); da != "" {
			req.DefaultAgentID = &da
		}
	} else {
		if err := decodeJSON(r, &req); err != nil {
			badRequestFromDecode(w, err)
			return
		}
	}

	project, fail := h.createProject(r.Context(), resolveUserID(r, h.core), projectFields(req))
	if fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusCreated, projectToResponse(project))
}

func (h *projectHandler) handleList(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)

	projects, fail := h.accessibleProjects(r.Context(), userID)
	if fail != nil {
		fail.write(w)
		return
	}

	expand := parseExpand(r)
	includeArtifactCount := expand["artifactCount"]

	result := make([]ProjectResponse, 0, len(projects))
	for _, p := range projects {
		resp := projectToResponse(p)
		if includeArtifactCount && h.artSvc != nil {
			count := countProjectArtifacts(r.Context(), h.artSvc, userID, p.UserID, p.ID)
			resp.ArtifactCount = &count
		}
		result = append(result, resp)
	}

	writeJSON(w, http.StatusOK, unpagedResponse(result))
}

func (h *projectHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	project, fail := h.viewableProject(r.Context(), projectID, userID)
	if fail != nil {
		fail.write(w)
		return
	}

	resp := h.withArtifactCount(r.Context(), projectToResponse(project), project, userID)
	writeJSON(w, http.StatusOK, resp)
}

func (h *projectHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	project, fail := h.ownedProject(r.Context(), projectID, userID, "update")
	if fail != nil {
		fail.write(w)
		return
	}

	var req UpdateProjectRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}

	if fail := h.updateProject(r.Context(), project, userID, projectChanges{
		Name:           req.Name,
		Description:    changeTo(req.Description),
		SystemPrompt:   changeTo(req.SystemPrompt),
		DefaultAgentID: changeTo(req.DefaultAgentID),
	}); fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, projectToResponse(project))
}

func (h *projectHandler) handlePin(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	project, fail := h.ownedProject(r.Context(), projectID, userID, "pin")
	if fail != nil {
		fail.write(w)
		return
	}

	pinned := !project.IsPinned
	if fail := h.updateProject(r.Context(), project, userID, projectChanges{IsPinned: &pinned}); fail != nil {
		fail.write(w)
		return
	}

	writeJSON(w, http.StatusOK, projectToResponse(project))
}

func (h *projectHandler) softDelete(ctx context.Context, projectID, userID string) error {
	if h.softDeleteProject != nil {
		return h.softDeleteProject(ctx, projectID, userID)
	}
	return h.projectRepo.SoftDelete(ctx, projectID, userID)
}

func (h *projectHandler) abandonedByClient(ctx context.Context, projectID string) bool {
	if ctx.Err() == nil {
		return false
	}
	h.logger.Debug("project delete abandoned by the client", "projectID", projectID)
	return true
}

func (h *projectHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	if _, fail := h.ownedProject(r.Context(), projectID, userID, "delete"); fail != nil {
		fail.write(w)
		return
	}
	if fail := h.deleteProject(r.Context(), projectID, userID); fail != nil {
		fail.write(w)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *projectHandler) handleListArtifacts(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	project, fail := h.viewableProject(r.Context(), projectID, userID)
	if fail != nil {
		fail.write(w)
		return
	}

	if h.artSvc == nil {
		writeJSON(w, http.StatusOK, unpagedResponse([]ArtifactInfoResponse{}))
		return
	}

	sessionID := projectSessionPrefix + projectID
	result, err := listScopeArtifactInfos(r.Context(), h.artSvc, project.UserID, sessionID)
	if err != nil {
		h.logger.Error("list project artifact keys error", "projectID", projectID, "userID", userID, "error", err)
		writeJSON(w, http.StatusOK, unpagedResponse([]ArtifactInfoResponse{}))
		return
	}

	writeJSON(w, http.StatusOK, unpagedResponse(admittedInfos(result, userID, project.UserID)))
}

type projectExportData struct {
	Version    string                  `json:"version"`
	ExportedAt int64                   `json:"exportedAt"`
	Project    projectExportMeta       `json:"project"`
	Artifacts  []artifactManifestEntry `json:"artifacts"`
}

type projectExportMeta struct {
	Name           string                   `json:"name"`
	Description    *string                  `json:"description"`
	SystemPrompt   *string                  `json:"systemPrompt"`
	DefaultAgentID *string                  `json:"defaultAgentId"`
	Metadata       projectExportMetaSummary `json:"metadata"`
}

type projectExportMetaSummary struct {
	OriginalCreatedAt int64 `json:"originalCreatedAt"`
	ArtifactCount     int   `json:"artifactCount"`
	TotalSizeBytes    int64 `json:"totalSizeBytes"`
}

type artifactManifestEntry struct {
	Filename string         `json:"filename"`
	MIMEType string         `json:"mimeType"`
	Size     int64          `json:"size"`
	Metadata map[string]any `json:"metadata"`
	Tags     []string       `json:"tags,omitempty"`
}

func (h *projectHandler) handleExport(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	userID := resolveUserID(r, h.core)

	project, fail := h.ownedProject(r.Context(), projectID, userID, "export")
	if fail != nil {
		fail.write(w)
		return
	}

	exp, fail := h.collectProjectExport(r.Context(), project, userID)
	if fail != nil {
		fail.write(w)
		return
	}
	manifestJSON, err := json.MarshalIndent(h.epochExportData(exp, time.Now().UnixMilli()), "", "  ")
	if err != nil {
		h.logger.Error("marshal project export error", "error", err)
		writeError(w, http.StatusInternalServerError, errInternal)
		return
	}
	archive, fail := h.zipProjectExport(r.Context(), userID, exp, manifestJSON)
	if fail != nil {
		fail.write(w)
		return
	}

	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, exportFilename(project.Name)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(archive)
}

func (h *projectHandler) handleImport(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxZipUploadBytes)
	if err := r.ParseMultipartForm(maxZipUploadBytes); err != nil {
		writeError(w, http.StatusBadRequest, "invalid or oversized multipart form")
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "file is required")
		return
	}
	defer func() { _ = file.Close() }()

	fileBytes, err := io.ReadAll(file)
	if err != nil {
		writeError(w, http.StatusBadRequest, "failed to read file")
		return
	}

	imported, fail := h.importProject(r.Context(), projectImportRequest{
		Archive: fileBytes, OptionsJSON: r.FormValue("options"), UserID: resolveUserID(r, h.core),
		Versions: []string{exportVersionEpoch, exportVersionInstant},
	})
	if fail != nil {
		fail.write(w)
		return
	}

	resStatus := http.StatusCreated
	if imported.NeedsProcessing && h.indexer != nil {
		if taskID := h.indexer.startIndexRebuild(w, r, imported.Project.ID, imported.Project.UserID); taskID != "" {
			resStatus = http.StatusAccepted
		}
	}

	writeJSON(w, resStatus, map[string]any{
		"projectId":         imported.Project.ID,
		"name":              imported.Project.Name,
		"artifactsImported": imported.ArtifactsImported,
	})
}

func (h *projectHandler) importArtifacts(ctx context.Context, zr *zip.Reader, manifestByName map[string]artifactManifestEntry, projectID, userID string) (artifactsImported int, needsProcessing bool) {
	if h.artSvc == nil {
		return 0, false
	}
	storageSessionID := projectSessionPrefix + projectID
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, zipArtifactDir) || f.FileInfo().IsDir() {
			continue
		}
		filename := strings.TrimPrefix(f.Name, zipArtifactDir)
		if !artifact.IsFilenameSafe(filename) {
			h.logger.Warn("skipping project-import entry with unsafe filename", "filename", filename)
			continue
		}
		if artifact.IsInternalArtifact(filename) {
			h.logger.Warn("skipping project-import entry with reserved internal-artifact filename",
				"filename", filename)
			continue
		}
		if f.UncompressedSize64 > maxPerFileUploadBytes {
			h.logger.Warn("skipping oversized project-import artifact", "filename", filename, "size", f.UncompressedSize64)
			continue
		}

		rc, err := f.Open()
		if err != nil {
			h.logger.Warn("open project-import entry error", "filename", filename, "error", err)
			continue
		}
		content, err := io.ReadAll(io.LimitReader(rc, maxPerFileUploadBytes))
		_ = rc.Close()
		if err != nil {
			h.logger.Warn("read project-import entry error", "filename", filename, "error", err)
			continue
		}

		entry, inManifest := manifestByName[filename]
		mimeType := entry.MIMEType
		if mimeType == "" {
			mimeType = resolveMimeType(filename, "", content)
		}

		opts := artifact.MetadataOpts{}
		if inManifest {
			opts.Tags = entry.Tags
			if desc, ok := entry.Metadata["description"].(string); ok {
				opts.Description = desc
			}
			if src, ok := entry.Metadata["source"].(string); ok && src != "" {
				opts.Source = src
				if src == "project" {
					opts.Custom = map[string]any{"source_project_id": projectID}
				}
			}
		}

		if _, err := artifact.SaveWithMetadata(ctx, h.artSvc, "", userID, storageSessionID,
			filename, content, mimeType, opts, h.logger); err != nil {
			h.logger.Warn("import artifact error", "filename", filename, "error", err)
			continue
		}
		artifactsImported++
		if convert.ShouldConvert(filename, mimeType) || convert.IsTextFile(mimeType) {
			needsProcessing = true
		}
	}
	return artifactsImported, needsProcessing
}

func projectToResponse(p *store.Project) ProjectResponse {
	return ProjectResponse{
		ID:             p.ID,
		Name:           p.Name,
		UserID:         p.UserID,
		CreatedBy:      p.UserID,
		Description:    p.Description,
		SystemPrompt:   p.SystemPrompt,
		DefaultAgentID: p.DefaultAgentID,
		ArtifactCount:  nil,
		IsPinned:       p.IsPinned,
		CreatedTime:    epochMsToISO8601(p.CreatedAt),
		UpdatedTime:    optionalISO8601(p.UpdatedAt),
	}
}
