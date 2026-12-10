// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/strutil"
)

const zipContentType = "application/zip"

type projectExportDataV2 struct {
	Version    string                  `json:"version"`
	ExportedAt apicontract.Instant     `json:"exportedAt"`
	Project    projectExportMetaV2     `json:"project"`
	Artifacts  []artifactManifestEntry `json:"artifacts"`
}

type projectExportMetaV2 struct {
	Name           string                     `json:"name"`
	Description    *string                    `json:"description"`
	SystemPrompt   *string                    `json:"systemPrompt"`
	DefaultAgentID *string                    `json:"defaultAgentId"`
	Metadata       projectExportMetaSummaryV2 `json:"metadata"`
}

type projectExportMetaSummaryV2 struct {
	OriginalCreatedAt apicontract.Instant `json:"originalCreatedAt"`
	ArtifactCount     int                 `json:"artifactCount"`
	TotalSizeBytes    int64               `json:"totalSizeBytes"`
}

func (h *projectHandler) chatV2Routes() []apicontract.Route {
	return chatv2.ProjectRoutes(chatv2.Deps{
		CreateProject: h.createChatProject,
		ImportProject: h.importChatProject,
		ListProjects:  h.listChatProjects,
		GetProject:    h.getChatProject,
		UpdateProject: h.updateChatProject,
		DeleteProject: h.deleteChatProject,
		PinProject:    h.pinChatProject,
		ExportProject: h.exportChatProject,
	})
}

func (h *projectArtifactHandler) chatV2Routes(reader *projectHandler) []apicontract.Route {
	routes := chatv2.ProjectArtifactRoutes(chatv2.Deps{
		ListProjectArtifacts:  reader.listChatProjectArtifacts,
		AddProjectArtifact:    h.addChatProjectArtifact,
		UpdateProjectArtifact: h.updateChatProjectArtifact,
		DeleteProjectArtifact: h.deleteChatProjectArtifact,
	})
	for i := range routes {
		if routes[i].Method == http.MethodPost && routes[i].Gate == chatv2.GateProjectOwner {
			routes[i].BeforeDecode = h.requireProjectOwner
		}
	}
	return routes
}

func (h *projectArtifactHandler) requireProjectOwner(r *http.Request) error {
	if fail := h.ownedProjectForArtifacts(r.Context(), r.PathValue("id"), h.callerID(r.Context()), "upload to"); fail != nil {
		return projectFailure(fail)
	}
	return nil
}

func (h *projectHandler) callerID(ctx context.Context) string {
	return resolveUserIDCtx(ctx, h.core)
}

func (h *projectArtifactHandler) callerID(ctx context.Context) string {
	return resolveUserIDCtx(ctx, h.core)
}

func projectFailure(fail *sessionFailure) error {
	if fail.status == http.StatusNotFound || fail.status == http.StatusForbidden {
		return chatv2.ProjectNotFound()
	}
	return fail.asError()
}

func chatProjectOf(p *store.Project) chatv2.Project {
	return chatv2.Project{
		ID:             p.ID,
		Type:           "project",
		Name:           p.Name,
		Description:    p.Description,
		SystemPrompt:   p.SystemPrompt,
		DefaultAgentID: p.DefaultAgentID,
		IsPinned:       p.IsPinned,
		CreatedBy:      p.UserID,
		CreatedTime:    apicontract.Instant(p.CreatedAt),
		UpdatedTime:    apicontract.InstantOf(p.UpdatedAt),
	}
}

func (h *projectHandler) chatProjectWithCount(ctx context.Context, project *store.Project, userID string) chatv2.Project {
	out := chatProjectOf(project)
	if h.artSvc != nil {
		count := countProjectArtifacts(ctx, h.artSvc, userID, project.UserID, project.ID)
		out.ArtifactCount = &count
	}
	return out
}

func (h *projectHandler) createChatProject(ctx context.Context, req chatv2.CreateProjectRequest) (chatv2.Project, error) {
	project, fail := h.createProject(ctx, h.callerID(ctx), projectFields{
		Name: req.Name, Description: req.Description, SystemPrompt: req.SystemPrompt, DefaultAgentID: req.DefaultAgentID,
	})
	if fail != nil {
		return chatv2.Project{}, fail.asError()
	}
	return h.chatProjectWithCount(ctx, project, project.UserID), nil
}

func (h *projectHandler) listChatProjects(ctx context.Context, req chatv2.ListProjectsRequest) (apicontract.List[chatv2.Project], error) {
	wantCount, problem := apicontract.ExpandOnly(req.Expand, "artifactCount")
	if problem != "" {
		return apicontract.List[chatv2.Project]{}, invalidField("expand", problem)
	}
	userID := h.callerID(ctx)
	projects, total, fail := h.accessiblePage(ctx, userID, req.Page.Size, (req.Page.Number-1)*req.Page.Size)
	if fail != nil {
		return apicontract.List[chatv2.Project]{}, fail.asError()
	}
	items := make([]chatv2.Project, len(projects))
	for i, project := range projects {
		items[i] = chatProjectOf(project)
		if wantCount && h.artSvc != nil {
			count := countProjectArtifacts(ctx, h.artSvc, userID, project.UserID, project.ID)
			items[i].ArtifactCount = &count
		}
	}
	return apicontract.List[chatv2.Project]{Items: items, Total: total}, nil
}

func (h *projectHandler) getChatProject(ctx context.Context, req apicontract.IDRequest) (chatv2.Project, error) {
	userID := h.callerID(ctx)
	project, fail := h.viewableProject(ctx, req.ID, userID)
	if fail != nil {
		return chatv2.Project{}, projectFailure(fail)
	}
	return h.chatProjectWithCount(ctx, project, userID), nil
}

func changeOf(p apicontract.Patch[string]) fieldChange {
	if !p.Set {
		return fieldChange{}
	}
	if p.Null {
		return fieldChange{Set: true}
	}
	return fieldChange{Set: true, Value: &p.Value}
}

func (h *projectHandler) updateChatProject(ctx context.Context, req chatv2.UpdateProjectRequest) (chatv2.Project, error) {
	details := map[string][]string{}
	name, _ := apicontract.RequiredPatch(details, fieldName, req.Name)
	if len(details) > 0 {
		return chatv2.Project{}, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
	}
	userID := h.callerID(ctx)
	project, fail := h.ownedProject(ctx, req.ID, userID, "update")
	if fail != nil {
		return chatv2.Project{}, projectFailure(fail)
	}
	if fail := h.updateProject(ctx, project, userID, projectChanges{
		Name:           name,
		Description:    changeOf(req.Description),
		SystemPrompt:   changeOf(req.SystemPrompt),
		DefaultAgentID: changeOf(req.DefaultAgentID),
	}); fail != nil {
		return chatv2.Project{}, fail.asError()
	}
	return h.chatProjectWithCount(ctx, project, userID), nil
}

func (h *projectHandler) deleteChatProject(ctx context.Context, req apicontract.IDRequest) (struct{}, error) {
	userID := h.callerID(ctx)
	if _, fail := h.ownedProject(ctx, req.ID, userID, "delete"); fail != nil {
		return struct{}{}, projectFailure(fail)
	}
	return struct{}{}, h.deleteProject(ctx, req.ID, userID).asError()
}

func (h *projectHandler) pinChatProject(ctx context.Context, req chatv2.ProjectPinRequest) (chatv2.Project, error) {
	userID := h.callerID(ctx)
	project, fail := h.ownedProject(ctx, req.ID, userID, "pin")
	if fail != nil {
		return chatv2.Project{}, projectFailure(fail)
	}
	if fail := h.updateProject(ctx, project, userID, projectChanges{IsPinned: req.IsPinned}); fail != nil {
		return chatv2.Project{}, fail.asError()
	}
	return h.chatProjectWithCount(ctx, project, userID), nil
}

func (h *projectHandler) exportChatProject(ctx context.Context, req apicontract.IDRequest) (apicontract.FileResponse, error) {
	userID := h.callerID(ctx)
	project, fail := h.ownedProject(ctx, req.ID, userID, "export")
	if fail != nil {
		return apicontract.FileResponse{}, projectFailure(fail)
	}
	exp, fail := h.collectProjectExport(ctx, project, userID)
	if fail != nil {
		return apicontract.FileResponse{}, fail.asError()
	}
	manifest, err := json.MarshalIndent(h.instantExportData(exp, time.Now().UnixMilli()), "", "  ")
	if err != nil {
		h.logger.Error("marshal project export error", "error", err)
		return apicontract.FileResponse{}, fail500()
	}
	archive, fail := h.zipProjectExport(ctx, userID, exp, manifest)
	if fail != nil {
		return apicontract.FileResponse{}, fail.asError()
	}
	return apicontract.FileResponse{
		ContentType: zipContentType, Filename: exportFilename(project.Name), Size: int64(len(archive)),
		Body: io.NopCloser(bytes.NewReader(archive)),
	}, nil
}

func fail500() error {
	return failSession(http.StatusInternalServerError, errInternal).asError()
}

func (h *projectHandler) instantExportData(exp projectExport, exportedAt int64) projectExportDataV2 {
	meta := h.exportMeta(exp)
	return projectExportDataV2{
		Version:    chatv2.ExportVersion,
		ExportedAt: apicontract.Instant(exportedAt),
		Project: projectExportMetaV2{
			Name: meta.Name, Description: meta.Description, SystemPrompt: meta.SystemPrompt, DefaultAgentID: meta.DefaultAgentID,
			Metadata: projectExportMetaSummaryV2{
				OriginalCreatedAt: apicontract.Instant(meta.Metadata.OriginalCreatedAt),
				ArtifactCount:     meta.Metadata.ArtifactCount,
				TotalSizeBytes:    meta.Metadata.TotalSizeBytes,
			},
		},
		Artifacts: exp.manifest,
	}
}

func (h *projectHandler) importChatProject(ctx context.Context, req chatv2.ImportProjectRequest) (apicontract.Accepted, error) {
	if !h.indexer.canAcceptOperations() {
		return apicontract.Accepted{}, errIndexingUnavailable
	}
	userID := h.callerID(ctx)
	imported, fail := h.importProject(ctx, projectImportRequest{
		Archive: req.File.Data, CustomName: req.CustomName, UserID: userID,
		Versions: []string{chatv2.ExportVersion, chatv2.ExportVersionLegacy}, LimitStatus: http.StatusUnprocessableEntity,
	})
	if fail != nil {
		return apicontract.Accepted{}, fail.asError()
	}
	accepted, err := h.indexer.acceptedIndexing(imported.Project.ID, userID, string(req.Token), imported.NeedsProcessing && h.artSvc != nil)
	if err != nil {
		h.discardImportedProject(ctx, imported.Project.ID, userID)
	}
	return accepted, err
}

func (h *projectHandler) discardImportedProject(ctx context.Context, projectID, userID string) {
	if fail := h.deleteProject(context.WithoutCancel(ctx), projectID, userID); fail != nil {
		h.logger.Error("roll back imported project", "projectID", projectID, "httpStatus", fail.status)
	}
}

func (h *projectHandler) listChatProjectArtifacts(ctx context.Context, req chatv2.ProjectArtifactsRequest) (apicontract.List[chatv2.ChatArtifact], error) {
	userID := h.callerID(ctx)
	project, fail := h.viewableProject(ctx, req.ID, userID)
	if fail != nil {
		return apicontract.List[chatv2.ChatArtifact]{}, projectFailure(fail)
	}
	if h.artSvc == nil {
		return apicontract.List[chatv2.ChatArtifact]{}, nil
	}
	infos, err := listScopeArtifactInfos(ctx, h.artSvc, project.UserID, projectSessionPrefix+project.ID)
	if err != nil {
		h.logger.Error("list project artifact keys error", "projectID", project.ID, "userFP", strutil.PIIFingerprint(userID), "error", err)
		return apicontract.List[chatv2.ChatArtifact]{}, nil
	}
	return apicontract.PageOf(projectArtifactsOf(admittedInfos(infos, userID, project.UserID), project.ID), req.Page), nil
}

func projectArtifactsOf(infos []ArtifactInfoResponse, projectID string) []chatv2.ChatArtifact {
	out := make([]chatv2.ChatArtifact, len(infos))
	for i, info := range infos {
		out[i] = chatArtifactOf(info)
		out[i].ProjectID = &projectID
	}
	return out
}

func (h *projectArtifactHandler) addChatProjectArtifact(ctx context.Context, req chatv2.AddProjectArtifactRequest) (apicontract.Accepted, error) {
	if problem := uploadNameProblem(req.File.Name); problem != "" {
		return apicontract.Accepted{}, invalidField("file", problem)
	}
	if !h.indexer.canAcceptOperations() {
		return apicontract.Accepted{}, errIndexingUnavailable
	}
	userID := h.callerID(ctx)
	if fail := h.ownedProjectForArtifacts(ctx, req.ID, userID, "upload to"); fail != nil {
		return apicontract.Accepted{}, projectFailure(fail)
	}
	operationID := h.indexer.recordOperation(req.ID, userID)
	if operationID == "" {
		return apicontract.Accepted{}, errIndexingUnavailable
	}
	var custom map[string]any
	if req.Description != "" {
		custom = map[string]any{"description": req.Description}
	}
	_, indexable, err := h.storeProjectFile(ctx, userID, req.ID, projectFile{
		Name: req.File.Name, ContentType: req.File.ContentType, Content: req.File.Data, Custom: custom,
	})
	if err != nil {
		h.logger.Error("save project artifact error", "filename", req.File.Name, "error", err)
		h.indexer.abandonOperation(operationID, "the file was not saved")
		return apicontract.Accepted{}, fail500()
	}
	h.invalidateAllCache(userID)
	h.indexer.startOperation(operationID, req.ID, userID, string(req.Token), indexable)
	return indexingAccepted(operationID, req.ID, userID, indexable), nil
}

func (h *projectArtifactHandler) updateChatProjectArtifact(ctx context.Context, req chatv2.UpdateProjectArtifactRequest) (chatv2.ChatArtifact, error) {
	if req.Description.Set && req.Description.Null {
		return chatv2.ChatArtifact{}, invalidField("description", "cannot be null; send an empty string to clear it")
	}
	if uploadNameProblem(req.Filename) != "" {
		return chatv2.ChatArtifact{}, chatv2.ArtifactNotFound()
	}
	userID := h.callerID(ctx)
	if fail := h.ownedProjectForArtifacts(ctx, req.ProjectID, userID, "modify"); fail != nil {
		return chatv2.ChatArtifact{}, projectFailure(fail)
	}
	var description *string
	if req.Description.Set {
		description = &req.Description.Value
	}
	if fail := h.describeProjectFile(ctx, userID, req.ProjectID, req.Filename, description); fail != nil {
		return chatv2.ChatArtifact{}, artifactFailure(fail)
	}
	infos, err := listScopeArtifactInfos(ctx, h.artSvc, userID, projectSessionPrefix+req.ProjectID)
	if err != nil {
		return chatv2.ChatArtifact{}, fail500()
	}
	for _, info := range projectArtifactsOf(infos, req.ProjectID) {
		if info.ID == req.Filename {
			return info, nil
		}
	}
	return chatv2.ChatArtifact{}, chatv2.ArtifactNotFound()
}

func (h *projectArtifactHandler) deleteChatProjectArtifact(ctx context.Context, req chatv2.ProjectArtifactRequest) (struct{}, error) {
	if uploadNameProblem(req.Filename) != "" {
		return struct{}{}, chatv2.ArtifactNotFound()
	}
	userID := h.callerID(ctx)
	if fail := h.ownedProjectForArtifacts(ctx, req.ProjectID, userID, "delete from"); fail != nil {
		return struct{}{}, projectFailure(fail)
	}
	existed, fail := h.removeProjectFile(ctx, userID, req.ProjectID, req.Filename)
	if fail != nil {
		return struct{}{}, fail.asError()
	}
	if !existed {
		return struct{}{}, chatv2.ArtifactNotFound()
	}
	if h.indexer != nil {
		h.indexer.triggerIndexRebuild(req.ProjectID, userID, string(req.Token), "")
	}
	return struct{}{}, nil
}
