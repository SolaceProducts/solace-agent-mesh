// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"net/http"
	"net/url"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

const GateScheduledTaskReader apicontract.Gate = "scheduledTaskReader"

const GateScheduledTaskOwner apicontract.Gate = "scheduledTaskOwner"

var scheduledTasksTag = apicontract.Tag{
	Name: "Chat Scheduled Tasks", Group: tagGroup,
	Text: "Schedule a message to an agent, run it on demand, read what each run produced, and get help writing a schedule.",
}

const scheduledTaskPath = "/scheduledTasks/{id}"

const RunScheduledTaskOperation = "run_scheduled_task"

type ScheduledTask struct {
	ID                      string                   `json:"id" example:"0190f5e9-3c4d-7e5f-8a6b-7c8d9e0f1a2b"`
	Type                    string                   `json:"type" example:"scheduledTask"`
	Name                    string                   `json:"name" example:"Daily digest"`
	Description             *string                  `json:"description" example:"Summarize yesterday's tickets."`
	ScheduleType            string                   `json:"scheduleType" example:"cron"`
	ScheduleExpression      string                   `json:"scheduleExpression" example:"0 9 * * 1-5"`
	Timezone                string                   `json:"timezone" example:"Europe/Warsaw"`
	TargetAgentName         string                   `json:"targetAgentName" example:"Support"`
	TargetType              string                   `json:"targetType" example:"agent"`
	TaskMessage             any                      `json:"taskMessage" example:"[{\"kind\":\"text\",\"text\":\"Summarize yesterday's tickets.\"}]"`
	TaskMetadata            any                      `json:"taskMetadata" example:"{\"project_id\":\"0190f5e7-5e6f-7b8c-9d0e-1f2a3b4c5d6e\"}"`
	Enabled                 bool                     `json:"enabled" example:"true"`
	Status                  string                   `json:"status" example:"active"`
	MaxRetries              int                      `json:"maxRetries" example:"0"`
	RetryDelaySeconds       int                      `json:"retryDelaySeconds" example:"60"`
	TimeoutSeconds          int                      `json:"timeoutSeconds" example:"3600"`
	Source                  string                   `json:"source" example:"ui"`
	RunCount                int                      `json:"runCount" example:"12"`
	ConsecutiveFailureCount int                      `json:"consecutiveFailureCount" example:"0"`
	NotificationConfig      any                      `json:"notificationConfig" example:"{\"on_success\":true,\"on_failure\":true,\"include_artifacts\":true}"`
	NextRunTime             apicontract.Instant      `json:"nextRunTime"`
	LastRunTime             apicontract.Instant      `json:"lastRunTime"`
	CreatedBy               string                   `json:"createdBy" example:"jane.doe@example.com"`
	OwnerID                 *string                  `json:"ownerId" example:"jane.doe@example.com"`
	RunAs                   *string                  `json:"runAs" example:"system:nightly-reports"`
	CreatedTime             apicontract.Instant      `json:"createdTime"`
	UpdatedTime             apicontract.Instant      `json:"updatedTime"`
	LastExecution           *ScheduledTaskRunSummary `json:"lastExecution"`
	LastCompletedExecution  *ScheduledTaskRunSummary `json:"lastCompletedExecution"`
}

func (t ScheduledTask) Location() string {
	return Prefix + "/scheduledTasks/" + url.PathEscape(t.ID)
}

type ScheduledTaskRunSummary struct {
	ID               string              `json:"id" example:"0190f5f1-4a2b-7c3d-8e9f-0a1b2c3d4e5f"`
	Status           string              `json:"status" example:"completed"`
	ScheduledForTime apicontract.Instant `json:"scheduledForTime"`
	StartedTime      apicontract.Instant `json:"startedTime"`
	CompletedTime    apicontract.Instant `json:"completedTime"`
	DurationMs       *int64              `json:"durationMs" example:"4210"`
	ErrorMessage     *string             `json:"errorMessage" example:"The agent could not reach the model."`
	TriggerType      string              `json:"triggerType" example:"scheduled"`
}

type ScheduledTaskExecution struct {
	ID                string              `json:"id" example:"0190f5f1-4a2b-7c3d-8e9f-0a1b2c3d4e5f"`
	Type              string              `json:"type" example:"scheduledTaskExecution"`
	ScheduledTaskID   string              `json:"scheduledTaskId" example:"0190f5e9-3c4d-7e5f-8a6b-7c8d9e0f1a2b"`
	Status            string              `json:"status" example:"completed"`
	A2ATaskID         *string             `json:"a2aTaskId" example:"0190f5f3-7d8e-7f9a-8b0c-2d3e4f5a6b7c"`
	SessionID         *string             `json:"sessionId" example:"0190f5ee-1d2e-7f3a-9b4c-5d6e7f8a9b0c"`
	ScheduledForTime  apicontract.Instant `json:"scheduledForTime"`
	StartedTime       apicontract.Instant `json:"startedTime"`
	CompletedTime     apicontract.Instant `json:"completedTime"`
	DurationMs        *int64              `json:"durationMs" example:"4210"`
	ResultSummary     any                 `json:"resultSummary" example:"{\"agentResponse\":\"12 tickets were closed.\"}"`
	ErrorMessage      *string             `json:"errorMessage" example:"The agent could not reach the model."`
	Artifacts         any                 `json:"artifacts" example:"[{\"filename\":\"digest.pdf\",\"version\":0}]"`
	NotificationsSent any                 `json:"notificationsSent" example:"[{\"channel\":\"inbox\",\"status\":\"sent\"}]"`
	RetryCount        int                 `json:"retryCount" example:"0"`
	TriggerType       string              `json:"triggerType" example:"manual"`
	TriggeredBy       *string             `json:"triggeredBy" example:"jane.doe@example.com"`
	TaskSnapshot      any                 `json:"taskSnapshot" example:"{\"name\":\"Daily digest\",\"targetAgentName\":\"Support\"}"`
	RunAs             *string             `json:"runAs" example:"system:nightly-reports"`
}

type SchedulerStatus struct {
	ID                     string `json:"id" example:"sam-gateway-0"`
	Type                   string `json:"type" example:"schedulerStatus"`
	Namespace              string `json:"namespace" example:"sam/prod"`
	ActiveTasksCount       int    `json:"activeTasksCount" example:"7"`
	RunningExecutionsCount int    `json:"runningExecutionsCount" example:"1"`
	PendingExecutionsCount int    `json:"pendingExecutionsCount" example:"0"`
}

type SchedulePreview struct {
	NextTimes          []apicontract.Instant `json:"nextTimes"`
	ScheduleType       string                `json:"scheduleType" example:"cron"`
	ScheduleExpression string                `json:"scheduleExpression" example:"0 9 * * 1-5"`
	Timezone           string                `json:"timezone" example:"UTC"`
}

type ListScheduledTasksRequest struct {
	apicontract.StrictRequest
	Page      apicontract.Page `json:"-"`
	Ownership string           `query:"ownership" json:"-" example:"mine"`
	Enabled   string           `query:"enabled" json:"-" example:"true"`
}

type CreateScheduledTaskRequest struct {
	Name               string  `json:"name" example:"Daily digest"`
	Description        *string `json:"description" example:"Summarize yesterday's tickets."`
	ScheduleType       string  `json:"scheduleType" example:"cron"`
	ScheduleExpression string  `json:"scheduleExpression" example:"0 9 * * 1-5"`
	Timezone           string  `json:"timezone" example:"Europe/Warsaw"`
	TargetAgentName    string  `json:"targetAgentName" example:"Support"`
	TargetType         string  `json:"targetType" example:"agent"`
	TaskMessage        any     `json:"taskMessage" example:"[{\"kind\":\"text\",\"text\":\"Summarize yesterday's tickets.\"}]"`
	TaskMetadata       any     `json:"taskMetadata" example:"{\"project_id\":\"0190f5e7-5e6f-7b8c-9d0e-1f2a3b4c5d6e\"}"`
	MaxRetries         *int    `json:"maxRetries" example:"0"`
	RetryDelaySeconds  *int    `json:"retryDelaySeconds" example:"60"`
	TimeoutSeconds     *int    `json:"timeoutSeconds" example:"3600"`
	NotificationConfig any     `json:"notificationConfig" example:"{\"on_success\":true,\"on_failure\":true,\"include_artifacts\":true}"`
	Source             string  `json:"source" example:"ui"`
	Enabled            *bool   `json:"enabled" example:"true"`
	RunAs              *string `json:"runAs" example:"system:nightly-reports"`
}

type UpdateScheduledTaskRequest struct {
	ID                 string                    `path:"id" json:"-"`
	Name               apicontract.Patch[string] `json:"name" example:"Daily digest"`
	Description        apicontract.Patch[string] `json:"description" example:"Summarize yesterday's tickets."`
	ScheduleType       apicontract.Patch[string] `json:"scheduleType" example:"cron"`
	ScheduleExpression apicontract.Patch[string] `json:"scheduleExpression" example:"0 9 * * 1-5"`
	Timezone           apicontract.Patch[string] `json:"timezone" example:"Europe/Warsaw"`
	TargetAgentName    apicontract.Patch[string] `json:"targetAgentName" example:"Support"`
	TargetType         apicontract.Patch[string] `json:"targetType" example:"agent"`
	TaskMessage        apicontract.Patch[any]    `json:"taskMessage" example:"[{\"kind\":\"text\",\"text\":\"Summarize yesterday's tickets.\"}]"`
	TaskMetadata       apicontract.Patch[any]    `json:"taskMetadata" example:"{\"project_id\":\"0190f5e7-5e6f-7b8c-9d0e-1f2a3b4c5d6e\"}"`
	MaxRetries         apicontract.Patch[int]    `json:"maxRetries" example:"0"`
	RetryDelaySeconds  apicontract.Patch[int]    `json:"retryDelaySeconds" example:"60"`
	TimeoutSeconds     apicontract.Patch[int]    `json:"timeoutSeconds" example:"3600"`
	Enabled            apicontract.Patch[bool]   `json:"enabled" example:"true"`
	NotificationConfig apicontract.Patch[any]    `json:"notificationConfig" example:"{\"on_success\":true,\"on_failure\":true}"`
	RunAs              apicontract.Patch[string] `json:"runAs" example:"system:nightly-reports"`
}

type ListScheduledTaskExecutionsRequest struct {
	apicontract.StrictRequest
	Page            apicontract.Page      `json:"-"`
	Sort            apicontract.SortOrder `sort:"scheduledForTime" json:"-"`
	ScheduledTaskID string                `query:"scheduledTaskId" json:"-" example:"0190f5e9-3c4d-7e5f-8a6b-7c8d9e0f1a2b"`
	A2ATaskID       string                `query:"a2aTaskId" json:"-" example:"0190f5f3-7d8e-7f9a-8b0c-2d3e4f5a6b7c"`
	Ownership       string                `query:"ownership" json:"-" example:"mine"`
	FromTime        string                `query:"fromTime" json:"-" example:"2026-11-01T00:00:00.000Z"`
	ToTime          string                `query:"toTime" json:"-" example:"2026-11-30T23:59:59.999Z"`
}

type PreviewScheduleRequest struct {
	ScheduleType       string `json:"scheduleType" example:"cron"`
	ScheduleExpression string `json:"scheduleExpression" example:"0 9 * * 1-5"`
	Timezone           string `json:"timezone" example:"UTC"`
	Count              int    `json:"count" example:"5"`
}

func ExecutionLocation(executionID string) string {
	return Prefix + "/scheduledTaskExecutions/" + url.PathEscape(executionID)
}

func RunAccepted(executionID, taskID, createdBy string, now apicontract.Instant) apicontract.Accepted {
	return apicontract.Accepted{
		Operation: apicontract.Operation{
			ID: executionID, Type: apicontract.OperationResource, ResourceID: &taskID, OperationType: RunScheduledTaskOperation,
			CreatedBy: createdBy, CreatedTime: now, Status: apicontract.OperationPending,
		},
		Location: ExecutionLocation(executionID),
	}
}

func ScheduledTaskNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: "scheduled task not found"}
}

func ScheduledTaskExecutionNotFound() error {
	return &apicontract.CallerError{Status: http.StatusNotFound, Message: "execution not found"}
}

const scheduledTaskVisibilityText = "A task that belongs to another user answers 404, the same as one that does not exist; a namespace-level task with no owner is visible to everyone in the namespace. "

const scheduledTaskOwnerText = "Only the task's owner may do this. A task that belongs to another user answers 404, the same as one that does not exist, and so does a namespace-level task with no owner, which this API does not change. "

func ScheduledTaskRoutes(deps Deps) []apicontract.Route {
	d := deps
	return []apicontract.Route{
		{Method: http.MethodGet, Path: "/scheduledTasks", Gate: GateScheduledTaskReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatScheduledTasks", Summary: "Get a list of scheduled tasks",
				Text: "Returns one page of the caller's scheduled tasks and, unless ownership is mine, the namespace-level tasks that have no owner, newest first. Each task carries its last run and its last run that ended.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.ListScheduledTasks), "Unable to list scheduled tasks")},
		{Method: http.MethodPost, Path: "/scheduledTasks", Gate: GateCaller, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "createChatScheduledTask", Summary: "Create a scheduled task",
				Text: "Creates a task owned by the caller and returns it with a server-chosen id. An enabled interval task fires at once; any other enabled task fires when its schedule says. " +
					"An agent that is not registered with the gateway, an expression that is not valid for its type, and a time zone that does not exist fail with 422. A name the caller already uses answers 409. A machine credential answers 403, because a task keeps firing as its owner.",
				Errors: []int{http.StatusForbidden, http.StatusConflict}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.CreateScheduledTask), "Unable to create scheduled task")},
		{Method: http.MethodGet, Path: scheduledTaskPath, Gate: GateScheduledTaskReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatScheduledTask", Summary: "Get a scheduled task",
				Text: scheduledTaskVisibilityText + "The task carries its last run and its last run that ended.", Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.GetScheduledTask), "Unable to get scheduled task")},
		{Method: http.MethodPatch, Path: scheduledTaskPath, Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "updateChatScheduledTask", Summary: "Update a scheduled task",
				Text:   scheduledTaskOwnerText + "Only the fields sent change. A change to the schedule moves the next run. A task whose source is config accepts only enabled and fails with 403 for any other field. A name another task of the owner already uses answers 409.",
				Errors: []int{http.StatusForbidden, http.StatusConflict}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.UpdateScheduledTask), "Unable to update scheduled task")},
		{Method: http.MethodDelete, Path: scheduledTaskPath, Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatScheduledTask", Summary: "Delete a scheduled task",
				Text:   scheduledTaskOwnerText + "Stops the schedule and removes the task. Its runs stop being readable with it. A task whose source is config fails with 403.",
				Errors: []int{http.StatusForbidden}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.DeleteScheduledTask), "Unable to delete scheduled task")},
		{Method: http.MethodPut, Path: "/scheduledTasks/{id}/run", Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "runChatScheduledTask", Summary: "Update a scheduled task to run it now",
				Text: scheduledTaskOwnerText + "Records a manual run, which runs even when the task is disabled, and answers 202 with an operation whose id is the id of the run. " +
					"The operation's operationType is run_scheduled_task and its resourceId is the task. Poll the run at the Location header until its status is completed, quiet, failed, timeout, cancelled or skipped. " +
					"A run of the task that is still in progress answers 409, and a spent budget answers 429.",
				Errors: []int{http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.RunScheduledTask), "Unable to run scheduled task")},
		{Method: http.MethodPut, Path: "/scheduledTasks/{id}/enable", Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "enableChatScheduledTask", Summary: "Update a scheduled task to enable it",
				Text:   scheduledTaskOwnerText + "Turns the schedule on, clears the count of failed runs in a row, and moves the next run to the schedule's next time without firing at once.",
				Errors: []int{http.StatusForbidden}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.EnableScheduledTask), "Unable to enable scheduled task")},
		{Method: http.MethodPut, Path: "/scheduledTasks/{id}/disable", Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "disableChatScheduledTask", Summary: "Update a scheduled task to disable it",
				Text: scheduledTaskOwnerText + "Turns the schedule off. A run already in progress finishes, and the task can still be run on demand.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.DisableScheduledTask), "Unable to disable scheduled task")},
		{Method: http.MethodGet, Path: "/scheduledTaskExecutions", Gate: GateScheduledTaskReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "listChatScheduledTaskExecutions", Summary: "Get a list of scheduled task executions",
				Text: "Returns one page of the runs of the tasks the caller may see, newest first. Filter by scheduledTaskId for the runs of one task, by a2aTaskId for the run that sent a chat task, and by fromTime and toTime for a period. " +
					"For the latest runs, send pageSize with the default order. A task another user owns has no runs for the caller.",
				Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.ListScheduledTaskExecutions), "Unable to list scheduled task executions")},
		{Method: http.MethodGet, Path: "/scheduledTaskExecutions/{id}", Gate: GateScheduledTaskReader, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatScheduledTaskExecution", Summary: "Get a scheduled task execution",
				Text: "A run is visible when its task is. A run of a task that belongs to another user answers 404, the same as one that does not exist. " +
					"The run's sessionId names the chat session it created, which only the session's owner reads through the sessions routes.",
				Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.GetScheduledTaskExecution), "Unable to get scheduled task execution")},
		{Method: http.MethodDelete, Path: "/scheduledTaskExecutions/{id}", Gate: GateScheduledTaskOwner, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "deleteChatScheduledTaskExecution", Summary: "Delete a scheduled task execution",
				Text: "Deletes the record of one run. The session and files the run produced are kept. Only the owner of the run's task may do this. A run of a task that belongs to another user answers 404, and so does a run of a namespace-level task with no owner. " +
					"A run that is still in progress or still being finished answers 409; delete it once its status is completed, quiet, failed, timeout, cancelled or skipped.",
				Errors: []int{http.StatusConflict}, Tag: scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.DeleteScheduledTaskExecution), "Unable to delete scheduled task execution")},
		{Method: http.MethodGet, Path: "/scheduledTasks/scheduler/status", Gate: GateSignedIn, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "getChatSchedulerStatus", Summary: "Get the status of the scheduler",
				Text: "Returns how many tasks are enabled and how many runs are in progress or waiting in the gateway's namespace. The counts are for the namespace, not the caller.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.ReadSchedulerStatus), "Unable to get the scheduler status")},
		{Method: http.MethodPost, Path: "/scheduledTasks/preview", Gate: GateSignedIn, Stability: apicontract.StabilityDraft,
			Doc: apicontract.Doc{ID: "previewChatScheduledTaskTimes", Summary: "Create a preview of scheduled times",
				Text: "Lists the next times a schedule would fire, without creating a task. It stores nothing. An invalid type, expression or time zone fails with 422, and so does a cron expression that never fires.",
				Tag:  scheduledTasksTag},
			Handler: apicontract.Handle(callIf(d.PreviewScheduledTimes), "Unable to preview the schedule")},
	}
}
