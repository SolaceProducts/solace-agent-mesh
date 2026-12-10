// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
)

const (
	ownershipMine      = "mine"
	ownershipNamespace = "namespace"
)

func (h *scheduledTaskHandler) chatV2TaskRoutes() []apicontract.Route {
	return chatv2.ScheduledTaskRoutes(chatv2.Deps{
		ListScheduledTasks:           h.listChatScheduledTasks,
		CreateScheduledTask:          h.createChatScheduledTask,
		GetScheduledTask:             h.getChatScheduledTask,
		UpdateScheduledTask:          h.updateChatScheduledTask,
		DeleteScheduledTask:          h.deleteChatScheduledTask,
		RunScheduledTask:             h.runChatScheduledTask,
		EnableScheduledTask:          h.enableChatScheduledTask,
		DisableScheduledTask:         h.disableChatScheduledTask,
		ListScheduledTaskExecutions:  h.listChatScheduledTaskExecutions,
		GetScheduledTaskExecution:    h.getChatScheduledTaskExecution,
		DeleteScheduledTaskExecution: h.deleteChatScheduledTaskExecution,
		ReadSchedulerStatus:          h.readChatSchedulerStatus,
		PreviewScheduledTimes:        previewChatScheduledTimes,
	})
}

func (h *taskBuilderHandler) chatV2Routes() []apicontract.Route {
	return chatv2.ScheduledTaskBuilderRoutes(chatv2.Deps{
		CreateBuilderMessage:  h.createChatBuilderMessage,
		ReadBuilderGreeting:   h.readChatBuilderGreeting,
		CheckScheduleConflict: h.checkChatScheduleConflict,
	})
}

func chatRunSummaryOf(e *store.ScheduledTaskExecution) *chatv2.ScheduledTaskRunSummary {
	dto := executionToLastSummary(e)
	if dto == nil {
		return nil
	}
	return &chatv2.ScheduledTaskRunSummary{
		ID: dto.ID, Status: dto.Status, TriggerType: dto.TriggerType, DurationMs: dto.DurationMs, ErrorMessage: dto.ErrorMessage,
		ScheduledForTime: apicontract.Instant(e.ScheduledFor),
		StartedTime:      apicontract.InstantOf(e.StartedAt),
		CompletedTime:    apicontract.InstantOf(e.CompletedAt),
	}
}

func chatScheduledTaskOf(v taskView) chatv2.ScheduledTask {
	t, dto := v.task, v.dto()
	return chatv2.ScheduledTask{
		ID: t.ID, Type: "scheduledTask", Name: t.Name, Description: apicontract.NullIfEmpty(t.Description),
		ScheduleType: t.ScheduleType, ScheduleExpression: t.ScheduleExpression, Timezone: t.Timezone,
		TargetAgentName: t.TargetAgentName, TargetType: t.TargetType,
		TaskMessage: dto.TaskMessage, TaskMetadata: dto.TaskMetadata, NotificationConfig: dto.NotificationConfig,
		Enabled: t.Enabled, Status: dto.Status,
		MaxRetries: t.MaxRetries, RetryDelaySeconds: t.RetryDelaySeconds, TimeoutSeconds: t.TimeoutSeconds,
		Source: t.Source, RunCount: t.RunCount, ConsecutiveFailureCount: t.ConsecutiveFailureCount,
		NextRunTime: apicontract.InstantOf(t.NextRunAt), LastRunTime: apicontract.InstantOf(t.LastRunAt),
		CreatedBy: t.CreatedBy, OwnerID: t.UserID, RunAs: apicontract.NullIfEmpty(t.RunAs),
		CreatedTime: apicontract.Instant(t.CreatedAt), UpdatedTime: apicontract.Instant(t.UpdatedAt),
		LastExecution: chatRunSummaryOf(v.last), LastCompletedExecution: chatRunSummaryOf(v.lastCompleted),
	}
}

func chatScheduledTaskExecutionOf(e *store.ScheduledTaskExecution, sessionID string) chatv2.ScheduledTaskExecution {
	dto := executionToDTO(e)
	return chatv2.ScheduledTaskExecution{
		ID: e.ID, Type: "scheduledTaskExecution", ScheduledTaskID: e.ScheduledTaskID, Status: e.Status,
		A2ATaskID: e.A2ATaskID, SessionID: apicontract.NullIfEmpty(&sessionID),
		ScheduledForTime: apicontract.Instant(e.ScheduledFor),
		StartedTime:      apicontract.InstantOf(e.StartedAt),
		CompletedTime:    apicontract.InstantOf(e.CompletedAt),
		DurationMs:       dto.DurationMs, ResultSummary: dto.ResultSummary, ErrorMessage: e.ErrorMessage,
		Artifacts: dto.Artifacts, NotificationsSent: dto.NotificationsSent,
		RetryCount: e.RetryCount, TriggerType: dto.TriggerType, TriggeredBy: e.TriggeredBy, TaskSnapshot: dto.TaskSnapshot,
		RunAs: apicontract.NullIfEmpty(e.RunAs),
	}
}

func (h *scheduledTaskHandler) chatExecutionsOf(ctx context.Context, execs []*store.ScheduledTaskExecution) []chatv2.ScheduledTaskExecution {
	ids := make([]string, len(execs))
	for i, e := range execs {
		ids[i] = e.ID
	}
	sessions := h.executionSessionIDs(ctx, ids)
	out := make([]chatv2.ScheduledTaskExecution, len(execs))
	for i, e := range execs {
		out[i] = chatScheduledTaskExecutionOf(e, sessions[e.ID])
	}
	return out
}

func (h *scheduledTaskHandler) callerID(ctx context.Context) string {
	return resolveUserIDCtx(ctx, h.core)
}

func (h *scheduledTaskHandler) listChatScheduledTasks(ctx context.Context, req chatv2.ListScheduledTasksRequest) (apicontract.List[chatv2.ScheduledTask], error) {
	ownership, err := ownershipOf(req.Ownership)
	if err != nil {
		return apicontract.List[chatv2.ScheduledTask]{}, err
	}
	if req.Enabled != "" && req.Enabled != "true" {
		return apicontract.List[chatv2.ScheduledTask]{}, invalidField("enabled", "must be true")
	}
	views, total, fail := h.listScheduledTasks(ctx, h.callerID(ctx), ownership, req.Enabled == "true", req.Page.Size, (req.Page.Number-1)*req.Page.Size)
	if fail != nil {
		return apicontract.List[chatv2.ScheduledTask]{}, fail.asError()
	}
	items := make([]chatv2.ScheduledTask, len(views))
	for i, v := range views {
		items[i] = chatScheduledTaskOf(v)
	}
	return apicontract.List[chatv2.ScheduledTask]{Items: items, Total: total}, nil
}

func ownershipOf(text string) (string, error) {
	switch text {
	case "":
		return ownershipNamespace, nil
	case ownershipMine, ownershipNamespace:
		return text, nil
	default:
		return "", invalidField("ownership", "must be mine or namespace")
	}
}

func (h *scheduledTaskHandler) createChatScheduledTask(ctx context.Context, req chatv2.CreateScheduledTaskRequest) (chatv2.ScheduledTask, error) {
	if fail := refuseMachineCaller(ctx); fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	task, fail := h.createScheduledTask(ctx, createScheduledTaskRequest{
		Name: req.Name, Description: req.Description, ScheduleType: req.ScheduleType, ScheduleExpression: req.ScheduleExpression,
		Timezone: req.Timezone, TargetAgentName: req.TargetAgentName, TargetType: req.TargetType,
		TaskMessage: req.TaskMessage, TaskMetadata: req.TaskMetadata, MaxRetries: req.MaxRetries,
		RetryDelaySeconds: req.RetryDelaySeconds, TimeoutSeconds: req.TimeoutSeconds,
		NotificationConfig: req.NotificationConfig, Source: req.Source, Enabled: req.Enabled, RunAs: req.RunAs,
	}, h.callerID(ctx))
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	return chatScheduledTaskOf(taskView{task: task}), nil
}

func (h *scheduledTaskHandler) getChatScheduledTask(ctx context.Context, req apicontract.IDRequest) (chatv2.ScheduledTask, error) {
	task, fail := h.ownedTask(ctx, req.ID, "get")
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	return chatScheduledTaskOf(h.viewTask(ctx, task)), nil
}

func (h *scheduledTaskHandler) updateChatScheduledTask(ctx context.Context, req chatv2.UpdateScheduledTaskRequest) (chatv2.ScheduledTask, error) {
	if fail := refuseMachineCaller(ctx); fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	task, fail := h.ownedTaskForWrite(ctx, req.ID, "update")
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	if task.Source == "config" && touchesMoreThanEnabled(req) {
		return chatv2.ScheduledTask{}, failTask(http.StatusForbidden, configTaskReadOnlyMessage).asError()
	}
	fields, err := updateFieldsOf(req)
	if err != nil {
		return chatv2.ScheduledTask{}, err
	}
	updated, fail := h.updateScheduledTask(ctx, task, fields)
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	return chatScheduledTaskOf(h.viewTask(ctx, updated)), nil
}

func touchesMoreThanEnabled(req chatv2.UpdateScheduledTaskRequest) bool {
	return req.Name.Set || req.Description.Set || req.ScheduleType.Set || req.ScheduleExpression.Set || req.Timezone.Set ||
		req.TargetAgentName.Set || req.TargetType.Set || req.TaskMessage.Set || req.TaskMetadata.Set || req.MaxRetries.Set ||
		req.RetryDelaySeconds.Set || req.TimeoutSeconds.Set || req.NotificationConfig.Set || req.RunAs.Set
}

func updateFieldsOf(req chatv2.UpdateScheduledTaskRequest) (map[string]json.RawMessage, error) {
	details := map[string][]string{}
	fields := map[string]json.RawMessage{}
	set := func(name string, set, null bool, value any, clearable bool) {
		switch {
		case !set:
		case null && !clearable:
			details[name] = []string{"cannot be null"}
		case null:
			fields[name] = json.RawMessage("null")
		default:
			raw, err := json.Marshal(value)
			if err != nil {
				details[name] = []string{"is not valid JSON"}
				return
			}
			fields[name] = raw
		}
	}
	if name, ok := apicontract.RequiredPatch(details, "name", req.Name); ok {
		set("name", true, false, *name, false)
	}
	set("description", req.Description.Set, req.Description.Null, req.Description.Value, true)
	set("scheduleType", req.ScheduleType.Set, req.ScheduleType.Null, req.ScheduleType.Value, false)
	set("scheduleExpression", req.ScheduleExpression.Set, req.ScheduleExpression.Null, req.ScheduleExpression.Value, false)
	set("timezone", req.Timezone.Set, req.Timezone.Null, req.Timezone.Value, false)
	set("targetAgentName", req.TargetAgentName.Set, req.TargetAgentName.Null, req.TargetAgentName.Value, false)
	set("targetType", req.TargetType.Set, req.TargetType.Null, req.TargetType.Value, false)
	set("taskMessage", req.TaskMessage.Set, req.TaskMessage.Null, req.TaskMessage.Value, false)
	set("taskMetadata", req.TaskMetadata.Set, req.TaskMetadata.Null, req.TaskMetadata.Value, true)
	set("maxRetries", req.MaxRetries.Set, req.MaxRetries.Null, req.MaxRetries.Value, false)
	set("retryDelaySeconds", req.RetryDelaySeconds.Set, req.RetryDelaySeconds.Null, req.RetryDelaySeconds.Value, false)
	set("timeoutSeconds", req.TimeoutSeconds.Set, req.TimeoutSeconds.Null, req.TimeoutSeconds.Value, false)
	set("enabled", req.Enabled.Set, req.Enabled.Null, req.Enabled.Value, false)
	set("notificationConfig", req.NotificationConfig.Set, req.NotificationConfig.Null, req.NotificationConfig.Value, true)
	set("runAs", req.RunAs.Set, req.RunAs.Null, req.RunAs.Value, true)
	if len(details) > 0 {
		return nil, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
	}
	return fields, nil
}

func (h *scheduledTaskHandler) deleteChatScheduledTask(ctx context.Context, req apicontract.IDRequest) (struct{}, error) {
	task, fail := h.ownedTaskForWrite(ctx, req.ID, "delete")
	if fail != nil {
		return struct{}{}, fail.asError()
	}
	return struct{}{}, h.deleteScheduledTask(ctx, task, h.callerID(ctx)).asError()
}

func (h *scheduledTaskHandler) runChatScheduledTask(ctx context.Context, req apicontract.IDRequest) (apicontract.Accepted, error) {
	if fail := refuseMachineCaller(ctx); fail != nil {
		return apicontract.Accepted{}, fail.asError()
	}
	task, fail := h.ownedTaskForWrite(ctx, req.ID, "run")
	if fail != nil {
		return apicontract.Accepted{}, fail.asError()
	}
	userID := h.callerID(ctx)
	execID, fail := h.runScheduledTask(ctx, task, userID)
	if fail != nil {
		return apicontract.Accepted{}, fail.asError()
	}
	return chatv2.RunAccepted(execID, task.ID, userID, apicontract.Instant(time.Now().UnixMilli())), nil
}

func (h *scheduledTaskHandler) enableChatScheduledTask(ctx context.Context, req apicontract.IDRequest) (chatv2.ScheduledTask, error) {
	if fail := refuseMachineCaller(ctx); fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	task, fail := h.ownedTaskForWrite(ctx, req.ID, "enable")
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	updated, fail := h.enableScheduledTask(ctx, task.ID)
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	return chatScheduledTaskOf(h.viewTask(ctx, updated)), nil
}

func (h *scheduledTaskHandler) disableChatScheduledTask(ctx context.Context, req apicontract.IDRequest) (chatv2.ScheduledTask, error) {
	task, fail := h.ownedTaskForWrite(ctx, req.ID, "disable")
	if fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	if fail := h.disableScheduledTask(ctx, task.ID); fail != nil {
		return chatv2.ScheduledTask{}, fail.asError()
	}
	reloaded, err := h.repo.GetByID(ctx, task.ID)
	if err != nil || reloaded == nil {
		h.logger.Error("reload scheduled task after disable", "taskID", task.ID, "error", err)
		return chatv2.ScheduledTask{}, failTask(http.StatusInternalServerError, errMsgTaskLoadFailed).asError()
	}
	return chatScheduledTaskOf(h.viewTask(ctx, reloaded)), nil
}

func (h *scheduledTaskHandler) listChatScheduledTaskExecutions(ctx context.Context, req chatv2.ListScheduledTaskExecutionsRequest) (apicontract.List[chatv2.ScheduledTaskExecution], error) {
	none := apicontract.List[chatv2.ScheduledTaskExecution]{}
	ownership, err := ownershipOf(req.Ownership)
	if err != nil {
		return none, err
	}
	q := store.ExecutionQuery{
		Namespace: h.core.Config().Namespace, UserID: h.callerID(ctx), OwnOnly: ownership == ownershipMine,
		Ascending: req.Sort.Field != "" && !req.Sort.Desc,
		Limit:     req.Page.Size, Offset: (req.Page.Number - 1) * req.Page.Size,
	}
	details := map[string][]string{}
	q.TaskID = uuidFilter(details, "scheduledTaskId", req.ScheduledTaskID)
	q.A2ATaskID = uuidFilter(details, "a2aTaskId", req.A2ATaskID)
	q.ScheduledAfter = timeFilter(details, "fromTime", req.FromTime)
	q.ScheduledBefore = timeFilter(details, "toTime", req.ToTime)
	if len(details) > 0 {
		return none, &apicontract.CallerError{Status: http.StatusUnprocessableEntity, Message: apicontract.MsgValidationFailed, Details: details}
	}
	execs, total, fail := h.listVisibleExecutions(ctx, q)
	if fail != nil {
		return none, fail.asError()
	}
	return apicontract.List[chatv2.ScheduledTaskExecution]{Items: h.chatExecutionsOf(ctx, execs), Total: total}, nil
}

func uuidFilter(details map[string][]string, name, value string) *string {
	switch {
	case value == "":
		return nil
	case !apicontract.IsCanonicalUUID(value):
		details[name] = []string{"must be a UUID"}
		return nil
	default:
		return &value
	}
}

func timeFilter(details map[string][]string, name, value string) *int64 {
	ms, err := parseOptionalRFC3339(value)
	if err != nil {
		details[name] = []string{"must be an RFC 3339 time"}
		return nil
	}
	return ms
}

func (h *scheduledTaskHandler) getChatScheduledTaskExecution(ctx context.Context, req apicontract.IDRequest) (chatv2.ScheduledTaskExecution, error) {
	exec, fail := h.ownedExecution(ctx, req.ID, "get execution")
	if fail != nil {
		return chatv2.ScheduledTaskExecution{}, fail.asError()
	}
	return h.chatExecutionsOf(ctx, []*store.ScheduledTaskExecution{exec})[0], nil
}

func (h *scheduledTaskHandler) deleteChatScheduledTaskExecution(ctx context.Context, req apicontract.IDRequest) (struct{}, error) {
	exec, fail := h.ownedExecutionForWrite(ctx, req.ID, "delete execution")
	if fail != nil {
		return struct{}{}, fail.asError()
	}
	return struct{}{}, h.deleteExecution(ctx, exec).asError()
}

func (h *scheduledTaskHandler) readChatSchedulerStatus(ctx context.Context, _ struct{}) (chatv2.SchedulerStatus, error) {
	status, fail := h.schedulerStatus(ctx)
	if fail != nil {
		return chatv2.SchedulerStatus{}, fail.asError()
	}
	return chatv2.SchedulerStatus{
		ID: status.instanceID, Type: "schedulerStatus", Namespace: status.namespace, ActiveTasksCount: status.activeTasks,
		RunningExecutionsCount: status.runningExecution, PendingExecutionsCount: status.pendingExecution,
	}, nil
}

func previewChatScheduledTimes(_ context.Context, req chatv2.PreviewScheduleRequest) (chatv2.SchedulePreview, error) {
	preview, fail := previewSchedule(previewRequest{
		ScheduleType: req.ScheduleType, ScheduleExpression: req.ScheduleExpression, Timezone: req.Timezone, Count: req.Count,
	})
	if fail != nil {
		return chatv2.SchedulePreview{}, fail.asError()
	}
	times := make([]apicontract.Instant, len(preview.times))
	for i, t := range preview.times {
		times[i] = apicontract.Instant(t.UnixMilli())
	}
	return chatv2.SchedulePreview{
		NextTimes: times, ScheduleType: req.ScheduleType, ScheduleExpression: req.ScheduleExpression, Timezone: preview.timezone,
	}, nil
}

func (h *taskBuilderHandler) createChatBuilderMessage(ctx context.Context, req chatv2.CreateScheduledTaskBuilderMessageRequest) (chatv2.BuilderReply, error) {
	if fail := refuseMachineCaller(ctx); fail != nil {
		return chatv2.BuilderReply{}, fail.asError()
	}
	history := make([]ConversationTurn, len(req.ConversationHistory))
	for i, turn := range req.ConversationHistory {
		history[i] = ConversationTurn{Role: turn.Role, Content: turn.Content}
	}
	agents := make([]AvailableAgent, len(req.AvailableAgents))
	for i, agent := range req.AvailableAgents {
		skills := make([]Skill, len(agent.Skills))
		for j, skill := range agent.Skills {
			skills[j] = Skill{Name: skill.Name, Description: skill.Description}
		}
		agents[i] = AvailableAgent{Name: agent.Name, DisplayName: agent.DisplayName, Description: agent.Description, Skills: skills}
	}
	reply, fail := h.converse(ctx, &TaskBuilderChatRequest{
		Message: req.Message, ConversationHistory: history, CurrentTask: req.CurrentTask, AvailableAgents: agents,
	}, httputil.ParseClientSurface(req.ClientSurface))
	if fail != nil {
		return chatv2.BuilderReply{}, fail.asError()
	}
	return chatBuilderReplyOf(reply), nil
}

func (h *taskBuilderHandler) readChatBuilderGreeting(context.Context, struct{}) (chatv2.BuilderReply, error) {
	return chatBuilderReplyOf(h.assistant.greeting()), nil
}

func (h *taskBuilderHandler) checkChatScheduleConflict(ctx context.Context, req chatv2.CheckScheduleConflictRequest) (chatv2.ScheduleConflict, error) {
	result := h.checkConflict(ctx, &ValidateConflictRequest{
		Instructions: req.Instructions, ScheduleType: req.ScheduleType, ScheduleExpression: req.ScheduleExpression,
		Timezone: req.Timezone, TargetAgent: req.TargetAgent,
	}, httputil.ParseClientSurface(req.ClientSurface))
	return chatv2.ScheduleConflict{Conflict: result.Conflict, Reason: result.Reason, AffectedFields: nonNilList(result.AffectedFields)}, nil
}

func chatBuilderReplyOf(r *TaskBuilderChatResponse) chatv2.BuilderReply {
	updates := r.TaskUpdates
	if updates == nil {
		updates = map[string]any{}
	}
	reply := chatv2.BuilderReply{
		Message: r.Message, TaskUpdates: updates, Confidence: r.Confidence, ReadyToSave: r.ReadyToSave,
		IsError: r.IsError, IsWarning: r.IsWarning,
	}
	if c := r.InlineComponent; c != nil {
		suggestions := make([]chatv2.BuilderSuggestion, len(c.Suggestions))
		for i, s := range c.Suggestions {
			suggestions[i] = chatv2.BuilderSuggestion{Name: s.Name, Reason: s.Reason}
		}
		reply.InlineComponent = &chatv2.BuilderInlineComponent{Type: c.Type, Prompt: c.Prompt, Suggestions: suggestions, AllowOther: c.AllowOther}
	}
	return reply
}
