// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/indexing/convert"
)

const (
	exportVersionEpoch   = "1.0"
	exportVersionInstant = "2.0"
)

const (
	fieldName         = "name"
	fieldDescription  = "description"
	fieldSystemPrompt = "systemPrompt"
	fieldCustomName   = "customName"
)

func customNameFromOptions(optionsJSON string) (string, *sessionFailure) {
	var opts struct {
		PreserveName bool   `json:"preserveName"`
		CustomName   string `json:"customName"`
	}
	dec := json.NewDecoder(strings.NewReader(optionsJSON))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&opts); err != nil {
		return "", failSession(http.StatusBadRequest, "invalid options: "+err.Error())
	}
	return opts.CustomName, nil
}

func failProjectField(field, message string) *sessionFailure {
	f := failSession(http.StatusBadRequest, message)
	f.field = field
	return f
}

func projectOwnerFailure(err error, forbiddenMsg string) *sessionFailure {
	switch {
	case errors.Is(err, errOwnerNotFound):
		return failSession(http.StatusNotFound, errProjectNotFound)
	case errors.Is(err, errOwnerForbidden):
		return failSession(http.StatusForbidden, forbiddenMsg)
	default:
		return failSession(http.StatusInternalServerError, errInternal)
	}
}

func (h *projectHandler) viewableProject(ctx context.Context, projectID, userID string) (*store.Project, *sessionFailure) {
	project, err := h.projectRepo.GetByID(ctx, projectID)
	if err != nil {
		h.logger.Error("get project error", "projectID", projectID, "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	if project == nil {
		return nil, failSession(http.StatusNotFound, errProjectNotFound)
	}
	if artifact.SameOwner(project.UserID, userID) {
		return project, nil
	}
	svc := h.core.ProjectSharing()
	if svc == nil {
		return nil, failSession(http.StatusNotFound, errProjectNotFound)
	}
	hasAccess, accessErr := hasSharedProjectAccess(ctx, svc, projectID, userID)
	if accessErr != nil {
		h.logger.Error("check shared access error", "projectID", projectID, "userID", userID, "error", accessErr)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	if !hasAccess {
		return nil, failSession(http.StatusNotFound, errProjectNotFound)
	}
	return project, nil
}

func (h *projectHandler) ownedProject(ctx context.Context, projectID, userID, action string) (*store.Project, *sessionFailure) {
	project, err := checkProjectOwnership(ctx, h.projectRepo, h.logger, projectID, userID)
	if err != nil {
		return nil, projectOwnerFailure(err, "not authorized to "+action+" this project")
	}
	return project, nil
}

type projectFields struct {
	Name           string
	Description    *string
	SystemPrompt   *string
	DefaultAgentID *string
}

func (h *projectHandler) validateProjectText(description, systemPrompt *string) *sessionFailure {
	if err := h.checkDescriptionLength(description); err != nil {
		return failProjectField(fieldDescription, err.Error())
	}
	if err := h.checkInstructionsLength(systemPrompt); err != nil {
		return failProjectField(fieldSystemPrompt, err.Error())
	}
	return nil
}

func validProjectName(name string) bool {
	return name != "" && countUserText(name) <= maxProjectNameLength
}

func (h *projectHandler) createProject(ctx context.Context, userID string, in projectFields) (*store.Project, *sessionFailure) {
	in.Name = strings.TrimSpace(in.Name)
	if !validProjectName(in.Name) {
		return nil, failProjectField(fieldName, errProjectNameInvalid)
	}
	if fail := h.validateProjectText(in.Description, in.SystemPrompt); fail != nil {
		return nil, fail
	}
	exists, err := h.projectRepo.NameExistsForUser(ctx, in.Name, userID, "")
	if err != nil {
		h.logger.Error("check project name uniqueness error", "userID", userID, "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	if exists {
		return nil, failSession(http.StatusConflict, errProjectNameExists)
	}
	project := &store.Project{
		Name:           in.Name,
		UserID:         userID,
		Description:    in.Description,
		SystemPrompt:   in.SystemPrompt,
		DefaultAgentID: in.DefaultAgentID,
	}
	if err := h.createProjectWithOwner(ctx, project); err != nil {
		h.logger.Error("create project error", "userID", userID, "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	return project, nil
}

type fieldChange struct {
	Set   bool
	Value *string
}

func changeTo(value *string) fieldChange { return fieldChange{Set: value != nil, Value: value} }

type projectChanges struct {
	Name           *string
	Description    fieldChange
	SystemPrompt   fieldChange
	DefaultAgentID fieldChange
	IsPinned       *bool
}

func (h *projectHandler) updateProject(ctx context.Context, project *store.Project, userID string, changes projectChanges) *sessionFailure {
	if changes.Name != nil {
		trimmed := strings.TrimSpace(*changes.Name)
		if !validProjectName(trimmed) {
			return failProjectField(fieldName, errProjectNameInvalid)
		}
		changes.Name = &trimmed
	}
	if fail := h.validateProjectText(changes.Description.Value, changes.SystemPrompt.Value); fail != nil {
		return fail
	}
	if changes.Name != nil {
		exists, err := h.projectRepo.NameExistsForUser(ctx, *changes.Name, userID, project.ID)
		if err != nil {
			h.logger.Error("check project name uniqueness error", "projectID", project.ID, "userID", userID, "error", err)
			return failSession(http.StatusInternalServerError, errInternal)
		}
		if exists {
			return failSession(http.StatusConflict, errProjectNameExists)
		}
		project.Name = *changes.Name
	}
	if changes.Description.Set {
		project.Description = changes.Description.Value
	}
	if changes.SystemPrompt.Set {
		project.SystemPrompt = changes.SystemPrompt.Value
	}
	if changes.DefaultAgentID.Set {
		project.DefaultAgentID = changes.DefaultAgentID.Value
	}
	if changes.IsPinned != nil {
		project.IsPinned = *changes.IsPinned
	}
	if err := h.projectRepo.Update(ctx, project); err != nil {
		h.logger.Error("update project error", "projectID", project.ID, "userID", userID, "error", err)
		return failSession(http.StatusInternalServerError, errInternal)
	}
	return nil
}

func (h *projectHandler) deleteProject(ctx context.Context, projectID, userID string) *sessionFailure {
	memoryPurged := false
	if agentMemoryEnabled(h.core) {
		purged, refused := (&memoryHandler{core: h.core, logger: h.logger, rpcTimeout: h.memoryTimeout}).purgeProject(ctx, userID, projectID)
		if refused != nil {
			if h.abandonedByClient(ctx, projectID) {
				return &sessionFailure{status: http.StatusServiceUnavailable, abandoned: true}
			}
			errorID := idgen.New()
			attrs := []any{"errorId", errorID, "projectID", projectID, "httpStatus", refused.status, "agentsTried", refused.tried}
			if refused.cause != nil {
				attrs = append(attrs, "error", refused.cause)
			}
			h.logger.Warn("project delete refused, memory not purged", attrs...)
			message := msgProjectMemoryNotPurged
			if refused.status == http.StatusServiceUnavailable {
				message = msgProjectMemoryNoAgent
			}
			return &sessionFailure{status: refused.status, message: message, errorID: errorID, logged: true}
		}
		memoryPurged = purged
	}

	if err := h.softDelete(ctx, projectID, userID); err != nil {
		if memoryPurged && h.abandonedByClient(ctx, projectID) {
			return &sessionFailure{status: http.StatusServiceUnavailable, abandoned: true}
		}
		fields := []any{"projectID", projectID, "userID", userID, "error", err}
		if memoryPurged {
			fields = append(fields, "memoryPurged", true)
		}
		h.logger.Error("soft delete project error", fields...)
		return failSession(http.StatusInternalServerError, errInternal)
	}
	if err := h.projectRepo.SoftDeleteSessionsByProject(ctx, projectID, userID); err != nil {
		h.logger.Error("cascade delete sessions error", "projectID", projectID, "error", err)
	}
	if svc := h.core.ProjectSharing(); svc != nil {
		if err := svc.DeleteAllShares(ctx, projectID); err != nil {
			h.logger.Error("cascade delete shares error", "projectID", projectID, "error", err)
		}
	}
	return nil
}

func (h *projectHandler) accessibleProjects(ctx context.Context, userID string) ([]*store.Project, *sessionFailure) {
	var projects []*store.Project
	var err error
	if svc := h.core.ProjectSharing(); svc != nil {
		sharedIDs, sharedErr := sharedProjectIDs(ctx, svc, userID)
		if sharedErr != nil {
			h.logger.Error("get shared project IDs error", "userID", userID, "error", sharedErr)
			projects, err = h.projectRepo.ListByUser(ctx, userID)
		} else {
			projects, err = h.projectRepo.ListAccessible(ctx, userID, sharedIDs)
		}
	} else {
		projects, err = h.projectRepo.ListByUser(ctx, userID)
	}
	if clientCanceled(err) {
		return nil, failSession(statusClientClosed, msgRequestCanceled)
	}
	if err != nil {
		h.logger.Error("list projects error", "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	return projects, nil
}

func (h *projectHandler) accessiblePage(ctx context.Context, userID string, limit, offset int) ([]*store.Project, int, *sessionFailure) {
	var sharedIDs []string
	if svc := h.core.ProjectSharing(); svc != nil {
		ids, err := sharedProjectIDs(ctx, svc, userID)
		if err != nil {
			h.logger.Error("get shared project IDs error", "userID", userID, "error", err)
		} else {
			sharedIDs = ids
		}
	}
	projects, total, err := h.projectRepo.ListAccessiblePage(ctx, userID, sharedIDs, limit, offset)
	if clientCanceled(err) {
		return nil, 0, failSession(statusClientClosed, msgRequestCanceled)
	}
	if err != nil {
		h.logger.Error("list projects error", "error", err)
		return nil, 0, failSession(http.StatusInternalServerError, errInternal)
	}
	return projects, total, nil
}

func (h *projectHandler) withArtifactCount(ctx context.Context, resp ProjectResponse, project *store.Project, userID string) ProjectResponse {
	if h.artSvc != nil {
		count := countProjectArtifacts(ctx, h.artSvc, userID, project.UserID, project.ID)
		resp.ArtifactCount = &count
	}
	return resp
}

type projectExport struct {
	project   *store.Project
	manifest  []artifactManifestEntry
	totalSize int64
}

func (h *projectHandler) collectProjectExport(ctx context.Context, project *store.Project, userID string) (projectExport, *sessionFailure) {
	var infos []ArtifactInfoResponse
	if h.artSvc != nil {
		var err error
		infos, err = listScopeArtifactInfos(ctx, h.artSvc, userID, projectSessionPrefix+project.ID)
		if err != nil {
			return projectExport{}, logFailure(h.logger, http.StatusInternalServerError, "internal error", "list project artifacts for export error", err)
		}
	}
	out := projectExport{project: project, manifest: make([]artifactManifestEntry, 0, len(infos))}
	for _, info := range infos {
		entry := artifactManifestEntry{
			Filename: info.Filename,
			MIMEType: "application/octet-stream",
			Size:     info.Size,
			Metadata: map[string]any{},
		}
		if info.MIMEType != nil && *info.MIMEType != "" {
			entry.MIMEType = *info.MIMEType
		}
		if info.Description != nil {
			entry.Metadata["description"] = *info.Description
		}
		if info.Source != nil {
			entry.Metadata["source"] = *info.Source
		}
		entry.Tags = info.Tags
		out.manifest = append(out.manifest, entry)
		out.totalSize += info.Size
	}
	return out, nil
}

func (h *projectHandler) epochExportData(exp projectExport, exportedAt int64) projectExportData {
	return projectExportData{
		Version:    exportVersionEpoch,
		ExportedAt: exportedAt,
		Project:    h.exportMeta(exp),
		Artifacts:  exp.manifest,
	}
}

func (h *projectHandler) exportMeta(exp projectExport) projectExportMeta {
	return projectExportMeta{
		Name:           exp.project.Name,
		Description:    exp.project.Description,
		SystemPrompt:   exp.project.SystemPrompt,
		DefaultAgentID: exp.project.DefaultAgentID,
		Metadata: projectExportMetaSummary{
			OriginalCreatedAt: exp.project.CreatedAt,
			ArtifactCount:     len(exp.manifest),
			TotalSizeBytes:    exp.totalSize,
		},
	}
}

func (h *projectHandler) zipProjectExport(ctx context.Context, userID string, exp projectExport, manifestJSON []byte) ([]byte, *sessionFailure) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	pw, err := zw.Create("project.json")
	if err != nil {
		h.logger.Error("create zip entry error", "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	if _, err := pw.Write(manifestJSON); err != nil {
		h.logger.Error("write zip entry error", "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	if h.artSvc != nil {
		storageSessionID := projectSessionPrefix + exp.project.ID
		for _, entry := range exp.manifest {
			loc := h.artSvc.Resolve("", userID, storageSessionID, entry.Filename)
			content, _, err := h.artSvc.Inner.Load(ctx, loc, nil)
			if err != nil {
				h.logger.Warn("load artifact for export error", "key", entry.Filename, "error", err)
				continue
			}
			aw, err := zw.Create(zipArtifactDir + entry.Filename)
			if err != nil {
				h.logger.Warn("create zip artifact entry error", "key", entry.Filename, "error", err)
				continue
			}
			_, _ = aw.Write(content)
		}
	}
	if err := zw.Close(); err != nil {
		h.logger.Error("close zip error", "error", err)
		return nil, failSession(http.StatusInternalServerError, errInternal)
	}
	return buf.Bytes(), nil
}

func exportFilename(projectName string) string {
	return fmt.Sprintf("project_%s.zip", strings.ReplaceAll(projectName, " ", "_"))
}

type projectArchive struct {
	Version string `json:"version"`
	Project struct {
		Name           string  `json:"name"`
		Description    *string `json:"description"`
		SystemPrompt   *string `json:"systemPrompt"`
		DefaultAgentID *string `json:"defaultAgentId"`
	} `json:"project"`
	Artifacts []artifactManifestEntry `json:"artifacts"`
}

type projectImportRequest struct {
	Archive     []byte
	CustomName  string
	OptionsJSON string
	UserID      string
	Versions    []string
	LimitStatus int
}

type importedProject struct {
	Project           *store.Project
	ArtifactsImported int
	NeedsProcessing   bool
}

func readProjectArchive(zr *zip.Reader, versions []string, limitStatus int) (projectArchive, *sessionFailure) {
	var archive projectArchive
	var raw []byte
	found := false
	for _, f := range zr.File {
		if f.Name != "project.json" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return archive, failSession(http.StatusBadRequest, "cannot read project.json")
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		raw = data
		if err := json.Unmarshal(data, &archive); err != nil {
			return archive, failSession(http.StatusBadRequest, "invalid project.json format")
		}
		found = true
		break
	}
	if !found {
		return archive, failSession(http.StatusBadRequest, "ZIP must contain project.json")
	}
	if !slices.Contains(versions, archive.Version) {
		return archive, failSession(statusOrBadRequest(limitStatus), "unsupported export version: "+archive.Version)
	}
	if archive.Version == exportVersionEpoch {
		var legacy projectExportData
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return archive, failSession(http.StatusBadRequest, "invalid project.json format")
		}
	}
	return archive, nil
}

func archiveArtifactBytes(zr *zip.Reader) int64 {
	var total int64
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, zipArtifactDir) || f.FileInfo().IsDir() || f.UncompressedSize64 > maxPerFileUploadBytes {
			continue
		}
		total += int64(f.UncompressedSize64)
	}
	return total
}

func statusOrBadRequest(status int) int {
	if status == 0 {
		return http.StatusBadRequest
	}
	return status
}

func (h *projectHandler) importProject(ctx context.Context, in projectImportRequest) (importedProject, *sessionFailure) {
	if int64(len(in.Archive)) > maxZipUploadBytes {
		return importedProject{}, failSession(statusOrBadRequest(in.LimitStatus), fmt.Sprintf("ZIP file exceeds maximum allowed size of %d MB", maxZipUploadBytes>>20))
	}
	zr, err := zip.NewReader(bytes.NewReader(in.Archive), int64(len(in.Archive)))
	if err != nil {
		return importedProject{}, failSession(http.StatusBadRequest, "invalid ZIP file")
	}
	archive, fail := readProjectArchive(zr, in.Versions, in.LimitStatus)
	if fail != nil {
		return importedProject{}, fail
	}
	customName := in.CustomName
	if in.OptionsJSON != "" {
		parsed, fail := customNameFromOptions(in.OptionsJSON)
		if fail != nil {
			return importedProject{}, fail
		}
		customName = parsed
	}
	name, nameField := archive.Project.Name, fieldName
	if custom := strings.TrimSpace(customName); custom != "" {
		name, nameField = custom, fieldCustomName
	}
	name = strings.TrimSpace(name)
	if !validProjectName(name) {
		return importedProject{}, failProjectField(nameField, errProjectNameInvalid)
	}
	if fail := h.validateProjectText(archive.Project.Description, archive.Project.SystemPrompt); fail != nil {
		return importedProject{}, fail
	}
	if archiveArtifactBytes(zr) > maxProjectSizeBytes {
		return importedProject{}, failSession(statusOrBadRequest(in.LimitStatus), fmt.Sprintf("project size exceeds maximum allowed of %d MB", maxProjectSizeBytes>>20))
	}
	project := &store.Project{
		Name:           name,
		UserID:         in.UserID,
		Description:    archive.Project.Description,
		SystemPrompt:   archive.Project.SystemPrompt,
		DefaultAgentID: archive.Project.DefaultAgentID,
	}
	if err := h.createProjectWithOwner(ctx, project); err != nil {
		h.logger.Error("create imported project error", "error", err)
		return importedProject{}, failSession(http.StatusInternalServerError, errInternal)
	}
	manifestByName := make(map[string]artifactManifestEntry, len(archive.Artifacts))
	for _, entry := range archive.Artifacts {
		manifestByName[entry.Filename] = entry
	}
	imported, needsProcessing := h.importArtifacts(ctx, zr, manifestByName, project.ID, in.UserID)
	return importedProject{Project: project, ArtifactsImported: imported, NeedsProcessing: needsProcessing}, nil
}

type projectFile struct {
	Name        string
	ContentType string
	Content     []byte
	Custom      map[string]any
}

func (h *projectArtifactHandler) storeProjectFile(ctx context.Context, userID, projectID string, file projectFile) (UploadedFileInfo, bool, error) {
	mimeType := resolveMimeType(file.Name, file.ContentType, file.Content)
	loc := h.artSvc.Resolve("", userID, projectSessionPrefix+projectID, file.Name)
	version, err := h.artSvc.Inner.Save(ctx, loc, file.Content, mimeType)
	if err != nil {
		return UploadedFileInfo{}, false, err
	}
	meta := &artifact.VersionMetadata{MIMEType: mimeType, SizeBytes: int64(len(file.Content))}
	if file.Custom != nil {
		meta.Custom = file.Custom
		if desc, ok := file.Custom["description"].(string); ok {
			meta.Description = desc
		}
	}
	_ = h.artSvc.Inner.SaveMetadata(ctx, loc, version, meta)
	info := UploadedFileInfo{Filename: file.Name, Size: len(file.Content), MIMEType: mimeType}
	return info, convert.ShouldConvert(file.Name, mimeType) || convert.IsTextFile(mimeType), nil
}

func (h *projectArtifactHandler) describeProjectFile(ctx context.Context, userID, projectID, filename string, description *string) *sessionFailure {
	loc := h.artSvc.Resolve("", userID, projectSessionPrefix+projectID, filename)
	meta, err := h.artSvc.Inner.GetVersionMetadata(ctx, loc, nil)
	if err != nil || meta == nil {
		return failSession(http.StatusNotFound, "artifact not found")
	}
	if description != nil {
		meta.Description = *description
	}
	versions, err := h.artSvc.Inner.ListVersions(ctx, loc)
	if err != nil || len(versions) == 0 {
		return failSession(http.StatusNotFound, "artifact not found")
	}
	if err := h.artSvc.Inner.SaveMetadata(ctx, loc, versions[len(versions)-1], meta); err != nil {
		h.logger.Error("save metadata error", "error", err)
		return failSession(http.StatusInternalServerError, "failed to update metadata")
	}
	h.invalidateAllCache(userID)
	return nil
}

func (h *projectArtifactHandler) removeProjectFile(ctx context.Context, userID, projectID, filename string) (existed bool, fail *sessionFailure) {
	storageSessionID := projectSessionPrefix + projectID
	loc := h.artSvc.Resolve("", userID, storageSessionID, filename)
	versions, listErr := h.artSvc.Inner.ListVersions(ctx, loc)
	if listErr != nil {
		h.logger.Warn("list versions for delete gate; assuming file existed",
			"projectID", projectID, "filename", filename, "error", listErr)
	}
	staleIndexIsWorseThanNeedlessRebuild := listErr != nil
	existed = staleIndexIsWorseThanNeedlessRebuild || len(versions) > 0

	if err := h.artSvc.Inner.Delete(ctx, loc); err != nil {
		h.logger.Error("delete project artifact error", "error", err)
		return false, failSession(http.StatusInternalServerError, "failed to delete artifact")
	}
	const convertedSuffix = ".converted.txt"
	if !strings.HasSuffix(filename, convertedSuffix) {
		_ = h.artSvc.Inner.Delete(ctx, h.artSvc.Resolve("", userID, storageSessionID, filename+convertedSuffix))
	}
	if existed {
		h.invalidateAllCache(userID)
	}
	return existed, nil
}

func (h *projectArtifactHandler) ownedProjectForArtifacts(ctx context.Context, projectID, userID, action string) *sessionFailure {
	if _, err := checkProjectOwnership(ctx, h.projectRepo, h.logger, projectID, userID); err != nil {
		return projectOwnerFailure(err, "not authorized to "+action+" this project's artifacts")
	}
	return nil
}
