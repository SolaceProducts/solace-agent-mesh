// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/openapigen"
)

const Prefix = "/api/v2/chat"

const GateSignedIn apicontract.Gate = "signedIn"

var GateDocs = map[apicontract.Gate]string{
	GateSignedIn:            "any signed-in caller. No scope is required.",
	GateCaller:              "any signed-in caller. No scope is required. The answer describes that caller only. A request with no signed-in caller gets 401.",
	GatePreLogin:            "anyone, signed in or not. The answer describes the deployment and nothing about the caller.",
	GateAgentInvoke:         "any signed-in caller. Whether the caller may use the agent the message names is checked on send, and a caller who may not gets 403.",
	GateAgentVisible:        "any signed-in caller. The list holds only the agents the caller may invoke, so an agent the caller cannot use is left out and is not an error.",
	GateTaskStream:          "the user who started the task, or a caller holding the `activity:*:read` scope. Anyone else gets 404.",
	GateTaskInputReader:     "the user who started the task, or a caller holding the `activity:*:read` scope. Anyone else gets 204 with no body.",
	GateTaskReader:          "the user who started the task, or a caller holding the `activity:*:read` scope. Anyone else gets 404.",
	GateTaskTrace:           "the user who started the task, a caller holding the `activity:*:read` scope, or a caller whose agent trace grants cover every agent that took part in the task. Anyone else gets 404.",
	GateTaskOwner:           "the user who started the task. A read scope does not admit a caller. Anyone else gets 404.",
	GateSessionOwner:        "the user who owns the session. A read scope does not admit a caller. Anyone else gets 404.",
	GateArtifactOwner:       "the user who owns the session the file is stored in. A read scope does not admit a caller. Deleting a file in another user's session and copying from another user's session answer 404. An upload or a copy into a session id that is not the caller's writes to the caller's own storage and never reaches the other user's files.",
	GateArtifactReader:      "the user who owns the session the file is stored in or, for a file in a project, any user who may view that project. A download, a version or a read through a project the caller may not view answers 404, and a list of another user's session is empty.",
	GateScheduledArtifact:   "the user who created the scheduled task that produced the file. Anyone else gets 404.",
	GateMemoryOwner:         "any signed-in caller, who reads and changes only their own memory. No request can name another user's memory.",
	GateProjectMemoryMember: "the owner of the project, or a user the project is shared with. Anyone else gets 404.",
	GateProjectMemoryOwner:  "the owner of the project. A user the project is shared with gets 403. Anyone else gets 404.",
	GateProjectReader:       "the user who owns the project or, when sharing is configured, a user the project is shared with. Anyone else gets 404.",
	GateProjectOwner:        "the user who owns the project. A user the project is shared with can read it but not change it. Anyone else gets 404.",
	GateOperationOwner:      "the user who started the work. Anyone else gets 404.",
	GateScheduledTaskReader: "the user who owns the scheduled task or, for a namespace-level task with no owner, any caller in the namespace. Anyone else gets 404.",
	GateFeedbackOwner:       "the user who started the task and owns the session. Anyone else gets 404.",
	GatePeopleSearch:        "any signed-in caller. No scope is required. The directory is open to every signed-in caller by design, and the identity service decides which profile fields it returns.",
	GatePromptGroupReader:   "the user who owns the prompt group or, when sharing is configured, a user the group is shared with. Anyone else gets 404. For a prompt version, the group that holds it decides.",
	GatePromptGroupEditor:   "the user who owns the prompt group or, when sharing is configured, a user the group is shared with edit access. A user who may only read it gets 404, the same as one it is not shared with. For a prompt version, the group that holds it decides.",
	GatePromptGroupOwner:    "the user who owns the prompt group. A user the group is shared with can read it but not delete it. Anyone else gets 404. For a prompt version, the group that holds it decides.",
	GatePromptShareOwner:    "only the user who owns the prompt group. A user the group is shared with, even as an editor, cannot read or change its shares. Anyone else gets 404, so a caller cannot learn that a group exists.",
	GateScheduledTaskOwner:  "the user who owns the scheduled task. An ownerless task can be read by the namespace but not changed through this API. Anyone else gets 404.",
}

func Access(rt apicontract.Route) openapigen.Access {
	if rt.Gate == "" && rt.Scope != "" {
		return openapigen.Access{Scopes: rt.Scopes()}
	}
	doc, ok := GateDocs[rt.Gate]
	if !ok || doc == "" {
		panic(fmt.Sprintf("%s %s: gate %q has no entry in GateDocs", rt.Method, rt.Path, rt.Gate))
	}
	return openapigen.Access{Gate: doc}
}

const tagGroup = "Chat"

var configTag = apicontract.Tag{Name: "Chat Config", Group: tagGroup, Text: "Read what this gateway offers its chat users."}

type Deps struct {
	ReadConfig                   func(ctx context.Context) (ChatConfig, error)
	ReadLoginConfig              func(ctx context.Context) (ChatLoginConfig, error)
	ReadUser                     func(ctx context.Context, req struct{}) (ChatUser, error)
	ReadUserCapabilities         func(ctx context.Context, req ReadUserCapabilitiesRequest) (ChatUserCapabilities, error)
	ReadTask                     func(ctx context.Context, taskID string) (Task, error)
	ExportTask                   func(ctx context.Context, taskID string) (apicontract.Download, error)
	CancelTask                   func(ctx context.Context, taskID string) (Task, error)
	Send                         func(w http.ResponseWriter, r *http.Request)
	StreamTask                   func(w http.ResponseWriter, r *http.Request)
	ReadPendingInput             func(ctx context.Context, taskID string) (*PendingInput, error)
	AnswerInput                  func(ctx context.Context, answer UserInputAnswer) (UserInputAnswered, error)
	ListSessions                 func(ctx context.Context, req ListSessionsRequest) (apicontract.List[Session], error)
	SearchSessions               func(ctx context.Context, req SearchSessionsRequest) (apicontract.List[Session], error)
	CreateSession                func(ctx context.Context, req CreateSessionRequest) (Session, error)
	GetSession                   func(ctx context.Context, req apicontract.IDRequest) (Session, error)
	UpdateSession                func(ctx context.Context, req UpdateSessionRequest) (Session, error)
	DeleteSession                func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
	SetSessionProject            func(ctx context.Context, req SessionProjectRequest) (Session, error)
	MarkSessionViewed            func(ctx context.Context, req apicontract.IDRequest) (Session, error)
	GenerateSessionTitle         func(ctx context.Context, req GenerateSessionTitleRequest) (Session, error)
	ListSessionMessages          func(ctx context.Context, req SessionMessagesRequest) (apicontract.List[SessionMessage], error)
	ReadUnconsumedEvents         func(ctx context.Context, req UnconsumedEventsRequest) (UnconsumedEvents, error)
	ReadContextUsage             func(ctx context.Context, req ContextUsageRequest) (ContextUsage, error)
	CompactSession               func(ctx context.Context, req CompactSessionRequest) (Compaction, error)
	SaveChatTask                 func(ctx context.Context, req SaveChatTaskRequest) (SessionChatTask, error)
	ListChatTasks                func(ctx context.Context, req ListChatTasksRequest) (apicontract.List[SessionChatTask], error)
	ListAgents                   func(ctx context.Context, req ListAgentsRequest) (apicontract.List[ChatAgent], error)
	UploadArtifact               func(ctx context.Context, req UploadArtifactRequest) (ChatArtifact, error)
	ListAllArtifacts             func(ctx context.Context, req ListAllArtifactsRequest) (apicontract.List[ChatArtifact], error)
	ListSessionArtifacts         func(ctx context.Context, req ListSessionArtifactsRequest) (apicontract.List[ChatArtifact], error)
	ListArtifactVersions         func(ctx context.Context, req ListArtifactVersionsRequest) (apicontract.List[ArtifactVersion], error)
	DownloadArtifact             func(ctx context.Context, req DownloadArtifactRequest) (apicontract.FileResponse, error)
	DownloadArtifactVersion      func(ctx context.Context, req DownloadArtifactVersionRequest) (apicontract.FileResponse, error)
	DownloadArtifactByURI        func(ctx context.Context, req DownloadArtifactByURIRequest) (apicontract.FileResponse, error)
	DeleteArtifact               func(ctx context.Context, req ArtifactRequest) (struct{}, error)
	CopyArtifacts                func(ctx context.Context, req CopyArtifactsRequest) (ArtifactCopyResult, error)
	DownloadScheduledArtifact    func(ctx context.Context, req ScheduledArtifactRequest) (apicontract.FileResponse, error)
	ListVolumeFiles              func(ctx context.Context, req ListVolumeFilesRequest) (apicontract.List[VolumeFile], error)
	DownloadVolumeFile           func(ctx context.Context, req DownloadVolumeFileRequest) (apicontract.StreamedFile, error)
	ListMemories                 func(ctx context.Context, req ListMemoriesRequest) (apicontract.List[MemoryEntry], error)
	CreateMemory                 func(ctx context.Context, req CreateMemoryRequest) (MemoryEntry, error)
	UpdateMemory                 func(ctx context.Context, req UpdateMemoryRequest) (MemoryEntry, error)
	DeleteMemory                 func(ctx context.Context, req DeleteMemoryRequest) (struct{}, error)
	EraseMemories                func(ctx context.Context, req struct{}) (MemoryErasure, error)
	GetMemorySettings            func(ctx context.Context, req struct{}) (MemorySettings, error)
	UpdateMemorySettings         func(ctx context.Context, req UpdateMemorySettingsRequest) (MemorySettings, error)
	ListMemoryAuditEvents        func(ctx context.Context, req ListMemoriesRequest) (apicontract.List[MemoryAuditEvent], error)
	ListProjectMemories          func(ctx context.Context, req ListProjectMemoriesRequest) (apicontract.List[MemoryEntry], error)
	DeleteProjectMemory          func(ctx context.Context, req DeleteProjectMemoryRequest) (struct{}, error)
	ListMemoryReviews            func(ctx context.Context, req ListMemoryReviewsRequest) (apicontract.List[MemoryEntry], error)
	UpdateMemoryReview           func(ctx context.Context, req UpdateMemoryReviewRequest) (MemoryEntry, error)
	CreateProject                func(ctx context.Context, req CreateProjectRequest) (Project, error)
	ImportProject                func(ctx context.Context, req ImportProjectRequest) (apicontract.Accepted, error)
	ListProjects                 func(ctx context.Context, req ListProjectsRequest) (apicontract.List[Project], error)
	GetProject                   func(ctx context.Context, req apicontract.IDRequest) (Project, error)
	UpdateProject                func(ctx context.Context, req UpdateProjectRequest) (Project, error)
	DeleteProject                func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
	PinProject                   func(ctx context.Context, req ProjectPinRequest) (Project, error)
	ExportProject                func(ctx context.Context, req apicontract.IDRequest) (apicontract.FileResponse, error)
	ListProjectArtifacts         func(ctx context.Context, req ProjectArtifactsRequest) (apicontract.List[ChatArtifact], error)
	AddProjectArtifact           func(ctx context.Context, req AddProjectArtifactRequest) (apicontract.Accepted, error)
	UpdateProjectArtifact        func(ctx context.Context, req UpdateProjectArtifactRequest) (ChatArtifact, error)
	DeleteProjectArtifact        func(ctx context.Context, req ProjectArtifactRequest) (struct{}, error)
	ReadOperation                func(ctx context.Context, req apicontract.IDRequest) (apicontract.Operation, error)
	ListScheduledTasks           func(ctx context.Context, req ListScheduledTasksRequest) (apicontract.List[ScheduledTask], error)
	CreateScheduledTask          func(ctx context.Context, req CreateScheduledTaskRequest) (ScheduledTask, error)
	GetScheduledTask             func(ctx context.Context, req apicontract.IDRequest) (ScheduledTask, error)
	UpdateScheduledTask          func(ctx context.Context, req UpdateScheduledTaskRequest) (ScheduledTask, error)
	DeleteScheduledTask          func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
	RunScheduledTask             func(ctx context.Context, req apicontract.IDRequest) (apicontract.Accepted, error)
	EnableScheduledTask          func(ctx context.Context, req apicontract.IDRequest) (ScheduledTask, error)
	DisableScheduledTask         func(ctx context.Context, req apicontract.IDRequest) (ScheduledTask, error)
	ListScheduledTaskExecutions  func(ctx context.Context, req ListScheduledTaskExecutionsRequest) (apicontract.List[ScheduledTaskExecution], error)
	GetScheduledTaskExecution    func(ctx context.Context, req apicontract.IDRequest) (ScheduledTaskExecution, error)
	DeleteScheduledTaskExecution func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
	ReadSchedulerStatus          func(ctx context.Context, req struct{}) (SchedulerStatus, error)
	PreviewScheduledTimes        func(ctx context.Context, req PreviewScheduleRequest) (SchedulePreview, error)
	CreateBuilderMessage         func(ctx context.Context, req CreateScheduledTaskBuilderMessageRequest) (BuilderReply, error)
	ReadBuilderGreeting          func(ctx context.Context, req struct{}) (BuilderReply, error)
	CheckScheduleConflict        func(ctx context.Context, req CheckScheduleConflictRequest) (ScheduleConflict, error)
	ListVolumes                  func(ctx context.Context, req ListVolumesRequest) (apicontract.List[Volume], error)
	CreateVolume                 func(ctx context.Context, req CreateVolumeRequest) (Volume, error)
	ReadVolumeUsage              func(ctx context.Context, req struct{}) (VolumeUsage, error)
	GetVolume                    func(ctx context.Context, req VolumeRequest) (Volume, error)
	DeleteVolume                 func(ctx context.Context, req VolumeRequest) (struct{}, error)
	CreateFeedback               func(ctx context.Context, req CreateFeedbackRequest) (Feedback, error)
	ListFeedback                 func(ctx context.Context, req ListFeedbackRequest) (apicontract.List[Feedback], error)
	ListPeople                   func(ctx context.Context, req ListPeopleRequest) (apicontract.List[ChatPerson], error)
	CreatePromptGroup            func(ctx context.Context, req CreatePromptGroupRequest) (PromptGroup, error)
	ImportPromptGroup            func(ctx context.Context, req ImportPromptGroupRequest) (PromptImportResult, error)
	ListPromptGroups             func(ctx context.Context, req ListPromptGroupsRequest) (apicontract.List[PromptGroup], error)
	GetPromptGroup               func(ctx context.Context, req apicontract.IDRequest) (PromptGroup, error)
	UpdatePromptGroup            func(ctx context.Context, req UpdatePromptGroupRequest) (PromptGroup, error)
	DeletePromptGroup            func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
	PinPromptGroup               func(ctx context.Context, req PromptGroupPinRequest) (PromptGroup, error)
	ExportPromptGroup            func(ctx context.Context, req apicontract.IDRequest) (apicontract.FileResponse, error)
	ListPromptGroupShares        func(ctx context.Context, req ListPromptGroupSharesRequest) (apicontract.List[PromptGroupShare], error)
	CreatePromptGroupShares      func(ctx context.Context, req CreatePromptGroupSharesRequest) (apicontract.CreatedCollection[PromptGroupShare], error)
	ReplacePromptGroupShares     func(ctx context.Context, req ReplacePromptGroupSharesRequest) (apicontract.Collection[PromptGroupShare], error)
	UpdatePromptGroupShare       func(ctx context.Context, req UpdatePromptGroupShareRequest) (PromptGroupShare, error)
	DeletePromptGroupShare       func(ctx context.Context, req DeletePromptGroupShareRequest) (struct{}, error)
	ListPromptGroupPrompts       func(ctx context.Context, req ListPromptGroupPromptsRequest) (apicontract.List[Prompt], error)
	CreatePrompt                 func(ctx context.Context, req CreatePromptRequest) (Prompt, error)
	UpdatePrompt                 func(ctx context.Context, req UpdatePromptRequest) (Prompt, error)
	MakePromptProduction         func(ctx context.Context, req apicontract.IDRequest) (Prompt, error)
	DeletePrompt                 func(ctx context.Context, req apicontract.IDRequest) (struct{}, error)
}

func Routes(deps Deps) []apicontract.Route {
	return slices.Concat(ConfigRoutes(deps), UserRoutes(deps), MessageRoutes(deps), TaskRoutes(deps), EventRoutes(deps), SessionRoutes(deps), AgentRoutes(deps), ArtifactRoutes(deps), ScheduledArtifactRoutes(deps), MemoryRoutes(deps), ProjectRoutes(deps), ProjectArtifactRoutes(deps), OperationRoutes(deps), ScheduledTaskRoutes(deps), ScheduledTaskBuilderRoutes(deps), PeopleRoutes(deps), FeedbackRoutes(deps), PromptGroupRoutes(deps), PromptShareRoutes(deps), PromptRoutes(deps), VolumeRoutes(deps))
}

func TagGroups() map[string]string { return apicontract.TagGroupsOf(Routes(Deps{})) }

func TagDescriptions() map[string]string { return apicontract.TagDescriptionsOf(Routes(Deps{})) }

func DocPackage() string { return configType().PkgPath() }
