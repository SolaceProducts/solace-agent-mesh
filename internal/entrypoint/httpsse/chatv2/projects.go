// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/apikey"
)

const GateProjectReader apicontract.Gate = "projectReader"

const GateProjectOwner apicontract.Gate = "projectOwner"

const projectNotFoundMessage = "project not found"

var projectsTag = apicontract.Tag{Name: "Chat Projects", Group: tagGroup, Text: "Group files and instructions into a project that sessions start from, and export a project or import one."}

const projectIndexText = "Files in a project are indexed so an agent can search them. The index is rebuilt after the files change, which takes a while for large files, and the rebuild runs after the response. " +
	"The response is 202 with an operation: follow it with GET /operations/{id} until its status is succeeded or failed. The file is saved before the response whatever happens to the index. "

const projectUploadLimitText = "The gateway refuses a body larger than its upload limit (gateway_max_upload_size_bytes) with 413 before this route runs. "

const projectPath = "/projects/{id}"

const (
	ExportVersion       = "2.0"
	ExportVersionLegacy = "1.0"
)

type Project struct {
	ID             string              `json:"id" example:"0190f5e7-5e6f-7b8c-9d0e-1f2a3b4c5d6e"`
	Type           string              `json:"type" example:"project"`
	Name           string              `json:"name" example:"Support runbooks"`
	Description    *string             `json:"description" example:"Runbooks the support agents consult"`
	SystemPrompt   *string             `json:"systemPrompt" example:"Answer from the runbooks and cite the runbook's name."`
	DefaultAgentID *string             `json:"defaultAgentId" example:"Support"`
	ArtifactCount  *int                `json:"artifactCount" example:"4"`
	IsPinned       bool                `json:"isPinned" example:"false"`
	CreatedBy      string              `json:"createdBy" example:"jane.doe@example.com"`
	CreatedTime    apicontract.Instant `json:"createdTime"`
	UpdatedTime    apicontract.Instant `json:"updatedTime"`
}

type ListProjectsRequest struct {
	apicontract.StrictRequest
	Page   apicontract.Page `json:"-"`
	Expand string           `query:"expand" json:"-" example:"artifactCount"`
}

type CreateProjectRequest struct {
	Name           string  `json:"name" validate:"required" example:"Support runbooks"`
	Description    *string `json:"description" example:"Runbooks the support agents consult"`
	SystemPrompt   *string `json:"systemPrompt" example:"Answer from the runbooks and cite the runbook's name."`
	DefaultAgentID *string `json:"defaultAgentId" example:"Support"`
}

type UpdateProjectRequest struct {
	ID             string                    `path:"id" json:"-"`
	Name           apicontract.Patch[string] `json:"name" example:"Support runbooks"`
	Description    apicontract.Patch[string] `json:"description" example:"Runbooks the support agents consult"`
	SystemPrompt   apicontract.Patch[string] `json:"systemPrompt" example:"Answer from the runbooks and cite the runbook's name."`
	DefaultAgentID apicontract.Patch[string] `json:"defaultAgentId" example:"Support"`
}

type ProjectPinRequest struct {
	ID       string `path:"id" json:"-"`
	IsPinned *bool  `json:"isPinned" validate:"required" example:"true"`
}

type ImportProjectRequest struct {
	File       apicontract.UploadedFile `form:"file" json:"-"`
	CustomName string                   `form:"customName" json:"-" example:"Support runbooks (copy)"`
	Token      CallerToken              `json:"-"`
}

type ProjectArtifactsRequest struct {
	apicontract.StrictRequest
	ID   string           `path:"id" json:"-"`
	Page apicontract.Page `json:"-"`
}

type AddProjectArtifactRequest struct {
	ID          string                   `path:"id" json:"-"`
	File        apicontract.UploadedFile `form:"file" json:"-"`
	Description string                   `form:"description" json:"-" example:"Escalation runbook"`
	Token       CallerToken              `json:"-"`
}

type ProjectArtifactRequest struct {
	apicontract.StrictRequest
	ProjectID string      `path:"projectId" json:"-"`
	Filename  string      `path:"filename,text" json:"-" example:"runbook.md"`
	Token     CallerToken `json:"-"`
}

type UpdateProjectArtifactRequest struct {
	ProjectID   string                    `path:"projectId" json:"-"`
	Filename    string                    `path:"filename,text" json:"-" example:"runbook.md"`
	Description apicontract.Patch[string] `json:"description" example:"Escalation runbook"`
}

func ProjectNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: projectNotFoundMessage}
}

func ProjectRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodPost, Path: "/projects", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatProject", Summary: "Create a project",
				Text: "Creates an empty project owned by the caller and returns it. Add files with POST /projects/{id}/artifacts.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.CreateProject), "Unable to create the project")},
		{Method: http.MethodPost, Path: "/projects/import", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "importChatProject", Summary: "Create a project from an export",
				Text: "Creates a project owned by the caller from an archive that GET /projects/{id}/export produced, with its files. " +
					"The operation's resourceId is the new project. Files the archive holds under a name the gateway reserves, or that are over 50 MB, are skipped; the whole archive may not hold more than 100 MB of files. " +
					projectIndexText + projectUploadLimitText + "The Content-Type of the request must be multipart/form-data.",
				Errors: []int{http.StatusUnprocessableEntity, http.StatusRequestEntityTooLarge}, Tag: projectsTag},
			Handler: apicontract.Handle(callIf(d.ImportProject), "Unable to import the project")},
		{Method: http.MethodGet, Path: "/projects", Gate: GateProjectReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatProjects", Summary: "Get a list of projects",
				Text: "Returns one page of the projects the caller owns and, when sharing is configured, those shared with the caller.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.ListProjects), "Unable to list projects")},
		{Method: http.MethodGet, Path: projectPath, Gate: GateProjectReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatProject", Summary: "Get a project",
				Text: "Returns a project the caller owns or that is shared with the caller. Any other project answers 404, the same as one that does not exist.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.GetProject), "Unable to get the project")},
		{Method: http.MethodPatch, Path: projectPath, Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatProject", Summary: "Update a project",
				Text: "Changes the project's name, description, instructions or default agent. Only the fields sent change. A project the caller does not own answers 404.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.UpdateProject), "Unable to update the project")},
		{Method: http.MethodDelete, Path: projectPath, Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatProject", Summary: "Delete a project",
				Text: "Deletes the project, the sessions that belong to it and its shares. A project the caller does not own answers 404.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.DeleteProject), "Unable to delete the project")},
		{Method: http.MethodPut, Path: "/projects/{id}/pin", Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "pinChatProject", Summary: "Update the pin of a project",
				Text: "Pins the project when isPinned is true and unpins it when it is false, and returns the project. A project the caller does not own answers 404.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.PinProject), "Unable to pin the project")},
		{Method: http.MethodGet, Path: "/projects/{id}/export", Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "exportChatProject", Summary: "Get an export of a project",
				Text: "Sends a ZIP archive with the project's settings in project.json and its files under artifacts/. Sessions are not exported. " +
					"The export's project.json has version " + ExportVersion + ", and POST /projects/import reads it. " + projectDownloadText + "A project the caller does not own answers 404.",
				FileTypes: []string{"application/zip"}, Tag: projectsTag},
			Handler: apicontract.Handle(callIf(d.ExportProject), "Unable to export the project")},
	}
}

const projectDownloadText = "The archive is sent as an attachment. A browser cannot send the Authorization header from a link, so fetch it with the Bearer header and turn the response into a blob (fetch, then URL.createObjectURL) instead of putting the URL in an <a href>. "

func ProjectArtifactRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/projects/{id}/artifacts", Gate: GateProjectReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatProjectArtifacts", Summary: "Get a list of the artifacts of a project",
				Text: "Returns one page of the files a project holds, by name. Download one with GET /sessions/{sessionId}/artifacts/{filename}?projectId={id}, where sessionId is any session of the caller.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.ListProjectArtifacts), "Unable to list the project's artifacts")},
		{Method: http.MethodPost, Path: "/projects/{id}/artifacts", Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "uploadChatProjectArtifact", Summary: "Create an artifact in a project",
				Text: "Stores the file in the project as the next version of the file with its name. The operation's resourceId is the project. " +
					projectIndexText + projectUploadLimitText + "The Content-Type of the request must be multipart/form-data. A project the caller does not own answers 404.",
				Errors: []int{http.StatusRequestEntityTooLarge}, Tag: projectsTag},
			Handler: apicontract.Handle(callIf(d.AddProjectArtifact), "Unable to add the file to the project")},
		{Method: http.MethodPatch, Path: "/projects/{projectId}/artifacts/{filename}", Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatProjectArtifact", Summary: "Update an artifact of a project",
				Text: "Changes the description of the latest version of a file and returns the file. A project the caller does not own, or a file it does not hold, answers 404.",
				Tag:  projectsTag},
			Handler: apicontract.Handle(callIf(d.UpdateProjectArtifact), "Unable to update the project's artifact")},
		{Method: http.MethodDelete, Path: "/projects/{projectId}/artifacts/{filename}", Gate: GateProjectOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatProjectArtifact", Summary: "Delete an artifact of a project",
				Text: "Deletes every version of the file from the project, then rebuilds the project's search index after the response; the rebuild is not reported as an operation. " +
					"A project the caller does not own, or a file it does not hold, answers 404.",
				Tag: projectsTag},
			Handler: apicontract.Handle(callIf(d.DeleteProjectArtifact), "Unable to delete the project's artifact")},
	}
}

func OperationRoutes(deps Deps) []apicontract.Route {
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/operations/{id}", Gate: GateOperationOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatOperation", Summary: "Get an operation",
				Text: "Returns the state of work that a call accepted with 202 and a Location header. Poll it until status is succeeded or failed. " +
					"An operation is kept for as long as the task events of the gateway are, and then answers 404, as it does for another user's. " +
					"If the gateway restarts while the work runs, the operation reports inProgress for 30 minutes and then failed; change a file of the project again to start a new rebuild.",
				Tag: operationsTag},
			Handler: apicontract.Handle(callIf(deps.ReadOperation), "Unable to get the operation")},
	}
}

const GateOperationOwner apicontract.Gate = "operationOwner"

var operationsTag = apicontract.Tag{Name: "Chat Operations", Group: tagGroup, Text: "Follow work that the gateway accepted to finish after it responded."}

const (
	OperationIndexProject = "index_project"
)

type CallerToken string

func OperationNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: "operation not found"}
}

func init() {
	apicontract.RegisterFieldReader(readCallerToken)
}

func readCallerToken(_ http.ResponseWriter, r *http.Request) (CallerToken, bool) {
	token, _ := apikey.BearerCredential(r.Header.Get("Authorization"))
	return CallerToken(token), true
}
