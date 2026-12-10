// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/scheduler"
)

const configTaskReadOnlyMessage = "config-sourced tasks are read-only (enable/disable only)"

type scheduledFailure struct {
	status        int
	field         string
	message       string
	publicMessage string
	cause         error
}

func failTask(status int, message string) *scheduledFailure {
	return &scheduledFailure{status: status, message: message}
}

func invalidTaskField(field, message string) *scheduledFailure {
	return &scheduledFailure{status: 400, field: field, message: message}
}

func invalidTaskFieldFrom(field, message, publicMessage string, err error) *scheduledFailure {
	return &scheduledFailure{status: 400, field: field, message: message, publicMessage: publicMessage, cause: err}
}

func scheduleFailurePublicMessage(field string) string {
	if field == "timezone" {
		return "the timezone is not valid"
	}
	return "the schedule is not valid"
}

func (h *scheduledTaskHandler) internalFailure(message, logMsg string, err error, attrs ...any) *scheduledFailure {
	if clientCanceled(err) {
		return failTask(statusClientClosed, msgRequestCanceled)
	}
	h.logger.Error(logMsg, append(attrs, "error", err)...)
	return failTask(http.StatusInternalServerError, message)
}

func (f *scheduledFailure) write(w http.ResponseWriter) {
	writeError(w, f.status, f.message)
}

func (f *scheduledFailure) asError() error {
	switch {
	case f == nil:
		return nil
	case f.field != "":
		return invalidField(f.field, f.publicOr())
	default:
		return &apicontract.CallerError{Status: f.status, Message: f.publicOr(), Cause: f.cause}
	}
}

func (f *scheduledFailure) publicOr() string {
	if f.publicMessage != "" {
		return f.publicMessage
	}
	return f.message
}

func scheduleFailureField(err error) string {
	if errors.Is(err, scheduler.ErrInvalidTimezone) {
		return "timezone"
	}
	return "scheduleExpression"
}

func (e *scheduledTaskFieldError) failure() *scheduledFailure {
	if e == nil {
		return nil
	}
	return &scheduledFailure{status: e.code, field: e.field, message: e.message, publicMessage: e.publicMessage}
}

func (h *scheduledTaskHandler) foreignNamespace(ctx context.Context, task *store.ScheduledTask, logCtx string) bool {
	if task.Namespace == h.core.Config().Namespace {
		return false
	}
	h.logger.Warn("scheduled task access denied",
		"op", logCtx,
		"reason", "namespace mismatch",
		"callerUser", resolveUserIDCtx(ctx, h.core),
		"scheduledTaskID", task.ID)
	return true
}

func (h *scheduledTaskHandler) ownedTask(ctx context.Context, taskID, logCtx string) (*store.ScheduledTask, *scheduledFailure) {
	task, err := h.repo.GetByID(ctx, taskID)
	if err != nil {
		h.logger.Error("load scheduled task", "op", logCtx, "error", err)
		return nil, failTask(500, errMsgTaskLoadFailed)
	}
	if task == nil || task.DeletedAt != nil || h.foreignNamespace(ctx, task, logCtx) {
		return nil, failTask(404, errMsgTaskNotFound)
	}
	if task.UserID != nil && !artifact.SameOwner(*task.UserID, resolveUserIDCtx(ctx, h.core)) {
		return nil, failTask(404, errMsgTaskNotFound)
	}
	return task, nil
}

func (h *scheduledTaskHandler) ownedTaskForWrite(ctx context.Context, taskID, logCtx string) (*store.ScheduledTask, *scheduledFailure) {
	task, fail := h.ownedTask(ctx, taskID, logCtx)
	if fail != nil {
		return nil, fail
	}
	if task.UserID == nil {
		return nil, failTask(404, errMsgTaskNotFound)
	}
	return task, nil
}

func (h *scheduledTaskHandler) ownedExecutionForWrite(ctx context.Context, execID, logCtx string) (*store.ScheduledTaskExecution, *scheduledFailure) {
	exec, fail := h.ownedExecution(ctx, execID, logCtx)
	if fail != nil {
		return nil, fail
	}
	if _, fail := h.ownedTaskForWrite(ctx, exec.ScheduledTaskID, logCtx); fail != nil {
		if fail.status == 404 {
			return nil, failTask(404, errMsgExecNotFound)
		}
		return nil, fail
	}
	return exec, nil
}

func (h *scheduledTaskHandler) executionParentFailure(ctx context.Context, exec *store.ScheduledTaskExecution, logCtx string) *scheduledFailure {
	task, err := h.repo.GetByID(ctx, exec.ScheduledTaskID)
	if err != nil {
		h.logger.Error("load parent task", "op", logCtx, "error", err)
		return failTask(500, errMsgTaskLoadFailed)
	}
	if task == nil || task.DeletedAt != nil || h.foreignNamespace(ctx, task, logCtx) {
		return failTask(404, errMsgExecNotFound)
	}
	if callerUserID := resolveUserIDCtx(ctx, h.core); task.UserID != nil && !artifact.SameOwner(*task.UserID, callerUserID) {
		h.logger.Warn("scheduled execution access denied",
			"op", logCtx,
			"reason", "not the parent task owner",
			"callerUser", callerUserID,
			"scheduledTaskID", exec.ScheduledTaskID)
		return failTask(404, errMsgExecNotFound)
	}
	return nil
}

func (h *scheduledTaskHandler) ownedExecution(ctx context.Context, execID, logCtx string) (*store.ScheduledTaskExecution, *scheduledFailure) {
	exec, err := h.repo.GetExecutionByID(ctx, execID)
	if err != nil {
		h.logger.Error("load execution", "op", logCtx, "error", err)
		return nil, failTask(500, "failed to get execution")
	}
	if exec == nil {
		return nil, failTask(404, errMsgExecNotFound)
	}
	if fail := h.executionParentFailure(ctx, exec, logCtx); fail != nil {
		return nil, fail
	}
	return exec, nil
}

func refuseMachineCaller(ctx context.Context) *scheduledFailure {
	if isMachineCallerCtx(ctx) {
		return failTask(403, msgScheduledTasksNeedUserAccount)
	}
	return nil
}

type taskView struct {
	task          *store.ScheduledTask
	last          *store.ScheduledTaskExecution
	lastCompleted *store.ScheduledTaskExecution
}

func (v taskView) dto() scheduledTaskResponse {
	dto := taskToDTO(v.task)
	dto.LastExecution = executionToLastSummary(v.last)
	dto.LastCompletedExecution = executionToLastSummary(v.lastCompleted)
	return dto
}

func (h *scheduledTaskHandler) viewTasks(ctx context.Context, tasks []*store.ScheduledTask) []taskView {
	taskIDs := make([]string, len(tasks))
	for i, t := range tasks {
		taskIDs[i] = t.ID
	}
	lastByTask, lastErr := h.repo.FindLastExecutionsByTasks(ctx, taskIDs)
	if lastErr != nil {
		h.logger.Warn("fetch last executions for task list", "error", lastErr)
		lastByTask = nil
	}
	lastCompletedByTask, completedErr := h.repo.FindLastCompletedExecutionsByTasks(ctx, taskIDs)
	if completedErr != nil {
		h.logger.Warn("fetch last completed executions for task list", "error", completedErr)
		lastCompletedByTask = nil
	}
	views := make([]taskView, len(tasks))
	for i, t := range tasks {
		views[i] = taskView{task: t, last: lastByTask[t.ID], lastCompleted: lastCompletedByTask[t.ID]}
	}
	return views
}

func (h *scheduledTaskHandler) viewTask(ctx context.Context, task *store.ScheduledTask) taskView {
	view := taskView{task: task}
	if lastByTask, err := h.repo.FindLastExecutionsByTasks(ctx, []string{task.ID}); err == nil {
		view.last = lastByTask[task.ID]
	} else {
		h.logger.Warn("fetch last execution for task", "taskID", task.ID, "error", err)
	}
	if lastCompleted, err := h.repo.FindLastCompletedExecutionByTask(ctx, task.ID); err == nil {
		view.lastCompleted = lastCompleted
	} else {
		h.logger.Warn("fetch last completed execution for task", "taskID", task.ID, "error", err)
	}
	return view
}

func (h *scheduledTaskHandler) listScheduledTasks(ctx context.Context, userID, ownership string, enabledOnly bool, limit, offset int) ([]taskView, int, *scheduledFailure) {
	tasks, total, err := h.service.ListTasks(ctx, userID, ownership, enabledOnly, limit, offset)
	if err != nil {
		return nil, 0, h.internalFailure("failed to list scheduled tasks", "list scheduled tasks", err)
	}
	return h.viewTasks(ctx, tasks), total, nil
}

func (h *scheduledTaskHandler) createScheduledTask(ctx context.Context, req createScheduledTaskRequest, userID string) (*store.ScheduledTask, *scheduledFailure) {
	req.Name = strings.TrimSpace(req.Name)
	if req.Description != nil {
		trimmed := strings.TrimSpace(*req.Description)
		req.Description = &trimmed
	}

	switch {
	case req.Name == "":
		return nil, invalidTaskField("name", "name is required")
	case req.ScheduleType == "":
		return nil, invalidTaskField("scheduleType", "scheduleType is required")
	case req.ScheduleExpression == "":
		return nil, invalidTaskField("scheduleExpression", "scheduleExpression is required")
	case req.TargetAgentName == "":
		return nil, invalidTaskField("targetAgentName", "targetAgentName is required")
	case req.TaskMessage == nil:
		return nil, invalidTaskField("taskMessage", "taskMessage is required")
	}

	switch req.ScheduleType {
	case "cron", "interval", "one_time":
	default:
		return nil, invalidTaskField("scheduleType", "scheduleType must be one of: cron, interval, one_time")
	}

	targetType := req.TargetType
	if targetType == "" {
		targetType = "agent"
	}
	if targetType != "agent" && targetType != "workflow" {
		return nil, invalidTaskField("targetType", "targetType must be one of: agent, workflow")
	}

	if vErr := requireRegisteredAgent(h.core, req.TargetAgentName, targetType); vErr != nil {
		return nil, vErr.failure()
	}

	tz := req.Timezone
	if tz == "" {
		tz = "UTC"
	}
	source := req.Source
	if source == "" {
		source = entrypoint.TaskSourceUI
	}
	if !entrypoint.IsAPISettableTaskSource(source) {
		return nil, invalidTaskField("source", "source must be one of: ui, chat")
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	maxRetries := 0
	if req.MaxRetries != nil {
		maxRetries = *req.MaxRetries
	}
	retryDelay := 60
	if req.RetryDelaySeconds != nil {
		retryDelay = *req.RetryDelaySeconds
	}
	timeout := 3600
	if req.TimeoutSeconds != nil {
		timeout = *req.TimeoutSeconds
	}
	for _, check := range []*scheduledTaskFieldError{
		limitError(entrypoint.MaxRetriesLimit, maxRetries),
		limitError(entrypoint.RetryDelaySecondsLimit, retryDelay),
		limitError(entrypoint.TimeoutSecondsLimit, timeout),
	} {
		if check != nil {
			return nil, check.failure()
		}
	}

	normalizedTZ, ok := entrypoint.NormalizeUserTimezone(tz)
	if !ok {
		return nil, invalidTaskField("timezone", "invalid timezone: "+tz)
	}
	tz = normalizedTZ

	if err := scheduler.ValidateExpression(
		scheduler.ScheduleType(req.ScheduleType), req.ScheduleExpression, tz,
	); err != nil {
		field := scheduleFailureField(err)
		return nil, invalidTaskFieldFrom(field, "invalid schedule expression: "+err.Error(), scheduleFailurePublicMessage(field), err)
	}

	taskMsgBytes, err := json.Marshal(req.TaskMessage)
	if err != nil {
		return nil, invalidTaskField("taskMessage", "invalid taskMessage")
	}
	if msgErr := validateTaskMessage(taskMsgBytes); msgErr != nil {
		return nil, msgErr.failure()
	}

	var taskMetadata *string
	if req.TaskMetadata != nil {
		metaBytes, err := json.Marshal(req.TaskMetadata)
		if err != nil {
			return nil, invalidTaskField("taskMetadata", "invalid taskMetadata")
		}
		if metaErr := validateTaskMetadata(metaBytes); metaErr != nil {
			return nil, metaErr.failure()
		}
		s := string(metaBytes)
		taskMetadata = &s
	}

	var notificationConfig *string
	if req.NotificationConfig != nil {
		ncBytes, err := json.Marshal(req.NotificationConfig)
		if err != nil {
			return nil, invalidTaskField("notificationConfig", "invalid notificationConfig")
		}
		ncStr := string(ncBytes)
		if err := entrypoint.ValidateNotificationConfig(ncStr); err != nil {
			return nil, invalidTaskFieldFrom("notificationConfig", "invalid notificationConfig: "+err.Error(), "notificationConfig is not valid", err)
		}
		notificationConfig = &ncStr
	}

	runAs, fail := h.createRunAs(ctx, req.RunAs)
	if fail != nil {
		return nil, fail
	}

	task := &store.ScheduledTask{
		ID:                 idgen.New(),
		Name:               req.Name,
		Description:        req.Description,
		Namespace:          h.core.Config().Namespace,
		UserID:             &userID,
		CreatedBy:          userID,
		ScheduleType:       req.ScheduleType,
		ScheduleExpression: req.ScheduleExpression,
		Timezone:           tz,
		TargetAgentName:    req.TargetAgentName,
		TargetType:         targetType,
		TaskMessage:        string(taskMsgBytes),
		TaskMetadata:       taskMetadata,
		NotificationConfig: notificationConfig,
		Enabled:            enabled,
		MaxRetries:         maxRetries,
		RetryDelaySeconds:  retryDelay,
		TimeoutSeconds:     timeout,
		Source:             source,
		RunAs:              runAs,
	}

	if enabled {
		next, err := entrypoint.FirstRunAt(task, time.Now(), req.ScheduleType == "interval")
		if err != nil {
			h.logger.Error("first run time of scheduled task", "userID", userID, "error", err)
			return nil, failTask(500, "failed to create scheduled task")
		}
		task.NextRunAt = next
	}

	if err := h.repo.Create(ctx, task); err != nil {
		if dbutil.IsUniqueViolation(err) {
			return nil, failTask(409, fmt.Sprintf("a scheduled task named %q already exists", task.Name))
		}
		h.logger.Error("create scheduled task", "userID", userID, "error", err)
		return nil, failTask(500, "failed to create scheduled task")
	}
	return task, nil
}

const msgNoUpdateFields = "no fields to update were supplied"

func (h *scheduledTaskHandler) updateScheduledTask(ctx context.Context, task *store.ScheduledTask, rawFields map[string]json.RawMessage) (*store.ScheduledTask, *scheduledFailure) {
	if len(rawFields) == 0 {
		return nil, invalidTaskField("body", msgNoUpdateFields)
	}
	dropUnchangedLimits(rawFields, task)
	if len(rawFields) == 0 {
		return task, nil
	}

	if task.Source == "config" {
		for key := range rawFields {
			if key != "enabled" {
				return nil, failTask(403, configTaskReadOnlyMessage)
			}
		}
	}

	fields, scheduleChanged, vErr := buildScheduledTaskUpdateFields(rawFields)
	if vErr != nil {
		return nil, vErr.failure()
	}
	if fail := h.applyRunAsUpdate(ctx, task, rawFields, fields); fail != nil {
		return nil, fail
	}

	_, nameChanged := fields["target_agent_name"]
	_, typeChanged := fields["target_type"]
	if nameChanged || typeChanged {
		if vErr := h.requireRegisteredAgentForUpdate(task, fields); vErr != nil {
			return nil, vErr.failure()
		}
	}

	if scheduleChanged {
		st := task.ScheduleType
		if v, ok := fields["schedule_type"].(string); ok {
			st = v
		}
		storedExpr := strings.TrimSpace(task.ScheduleExpression)
		expr := storedExpr
		if v, ok := fields["schedule_expression"].(string); ok {
			expr = v
		}
		tz := task.Timezone
		if v, ok := fields["timezone"].(string); ok {
			tz = v
		}
		validate := scheduler.ValidateExpression
		if st == task.ScheduleType && expr == storedExpr {
			validate = scheduler.ValidateStoredExpression
		}
		if valErr := validate(scheduler.ScheduleType(st), expr, tz); valErr != nil {
			field := scheduleFailureField(valErr)
			return nil, invalidTaskFieldFrom(field, "invalid schedule expression: "+valErr.Error(), scheduleFailurePublicMessage(field), valErr)
		}
		if expr != task.ScheduleExpression {
			fields["schedule_expression"] = expr
		}
	}

	updated, upErr := h.service.ApplyUpdate(ctx, task.ID, fields, scheduleChanged)
	if upErr != nil {
		if errors.Is(upErr, entrypoint.ErrTaskNameConflict) {
			return nil, failTask(409, "a scheduled task with this name already exists")
		}
		h.logger.Error("update scheduled task", "error", upErr)
		return nil, failTask(500, "failed to update scheduled task")
	}
	return updated, nil
}

func (h *scheduledTaskHandler) deleteScheduledTask(ctx context.Context, task *store.ScheduledTask, userID string) *scheduledFailure {
	if task.Source == "config" {
		return failTask(403, "config-sourced tasks cannot be deleted")
	}
	if err := h.service.DeleteTask(ctx, task.ID, userID); err != nil {
		h.logger.Error("soft delete scheduled task", "error", err)
		return failTask(500, "failed to delete scheduled task")
	}
	return nil
}

func (h *scheduledTaskHandler) enableScheduledTask(ctx context.Context, taskID string) (*store.ScheduledTask, *scheduledFailure) {
	updated, err := h.service.EnableTask(ctx, taskID)
	if err != nil {
		h.logger.Error("enable scheduled task", "error", err)
		return nil, failTask(500, "failed to enable scheduled task")
	}
	return updated, nil
}

func (h *scheduledTaskHandler) disableScheduledTask(ctx context.Context, taskID string) *scheduledFailure {
	if err := h.service.DisableTask(ctx, taskID); err != nil {
		h.logger.Error("disable scheduled task", "error", err)
		return failTask(500, "failed to disable scheduled task")
	}
	return nil
}

func (h *scheduledTaskHandler) runScheduledTask(ctx context.Context, task *store.ScheduledTask, userID string) (string, *scheduledFailure) {
	execID, err := h.service.TriggerTaskNow(ctx, task.ID, userID)
	return execID, h.runFailure(err, task, userID, "run scheduled task", "failed to run scheduled task")
}

func (h *scheduledTaskHandler) triggerScheduledTask(ctx context.Context, task *store.ScheduledTask, userID string) (string, *scheduledFailure) {
	execID, err := h.service.ExecuteNow(ctx, task.ID)
	return execID, h.runFailure(err, task, userID, "trigger scheduled task", "failed to trigger scheduled task")
}

func (h *scheduledTaskHandler) runFailure(err error, task *store.ScheduledTask, userID, logMsg, message string) *scheduledFailure {
	if refusal, spent := entrypoint.BudgetRefusal(err); spent {
		fail := failTask(429, entrypoint.ScheduledRunRefusedText(refusal, task.ResolveOwnerUserID() == userID))
		fail.cause = refusal
		return fail
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, entrypoint.ErrTaskNotFound):
		return failTask(404, errMsgTaskNotFound)
	case errors.Is(err, entrypoint.ErrTaskAlreadyRunning):
		return failTask(409, msgTaskAlreadyExecuting)
	default:
		h.logger.Error(logMsg, "taskID", task.ID, "error", err)
		return failTask(500, message)
	}
}

func (h *scheduledTaskHandler) executionSessionIDs(ctx context.Context, execIDs []string) map[string]string {
	if h.sessKeyRepo == nil || len(execIDs) == 0 {
		return nil
	}
	mapping, err := h.sessKeyRepo.GetByGatewayAndExternalKeys(ctx, store.GatewayTypeScheduled, execIDs)
	if err != nil {
		h.logger.Warn("attach session ids: mapping lookup failed", "error", err)
		return nil
	}
	return mapping
}

func (h *scheduledTaskHandler) listVisibleExecutions(ctx context.Context, q store.ExecutionQuery) ([]*store.ScheduledTaskExecution, int, *scheduledFailure) {
	execs, err := h.repo.FindVisibleExecutions(ctx, q)
	if err != nil {
		return nil, 0, h.internalFailure("failed to list executions", "list executions", err)
	}
	total, err := h.repo.CountVisibleExecutions(ctx, q)
	if err != nil {
		return nil, 0, h.internalFailure("failed to count executions", "count executions", err)
	}
	return execs, total, nil
}

const msgUnfinishedExecution = "an execution that is still running or finishing cannot be deleted"

func (h *scheduledTaskHandler) deleteExecution(ctx context.Context, exec *store.ScheduledTaskExecution) *scheduledFailure {
	if isUnfinishedExecution(exec) {
		return failTask(409, msgUnfinishedExecution)
	}
	if err := h.repo.DeleteExecution(ctx, exec.ID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return failTask(404, errMsgExecNotFound)
		}
		h.logger.Error("delete execution", "executionID", exec.ID, "error", err)
		return failTask(500, "failed to delete execution")
	}
	return nil
}

type schedulerStatus struct {
	instanceID       string
	namespace        string
	activeTasks      int
	runningExecution int
	pendingExecution int
}

func (h *scheduledTaskHandler) schedulerStatus(ctx context.Context) (schedulerStatus, *scheduledFailure) {
	namespace := h.core.Config().Namespace
	activeCount, err := h.repo.CountByNamespace(ctx, namespace, nil, true)
	if err != nil {
		return schedulerStatus{}, h.internalFailure("failed to get scheduler status", "count active tasks", err)
	}
	runningCount, pendingCount, err := h.repo.CountOpenExecutions(ctx, namespace)
	if err != nil {
		return schedulerStatus{}, h.internalFailure("failed to get scheduler status", "count open executions", err)
	}
	instanceID, hostErr := os.Hostname()
	if hostErr != nil || instanceID == "" {
		instanceID = h.core.Config().GatewayID
	}
	return schedulerStatus{
		instanceID: instanceID, namespace: namespace,
		activeTasks: activeCount, runningExecution: runningCount, pendingExecution: pendingCount,
	}, nil
}

type schedulePreview struct {
	times    []time.Time
	timezone string
}

func previewSchedule(req previewRequest) (schedulePreview, *scheduledFailure) {
	switch req.ScheduleType {
	case "":
		return schedulePreview{}, invalidTaskField("scheduleType", "scheduleType is required")
	case "cron", "interval", "one_time":
	default:
		return schedulePreview{}, invalidTaskField("scheduleType", "scheduleType must be one of: cron, interval, one_time")
	}
	if req.ScheduleExpression == "" {
		return schedulePreview{}, invalidTaskField("scheduleExpression", "scheduleExpression is required")
	}

	tz := req.Timezone
	if tz == "" {
		tz = "UTC"
	}
	normalizedTZ, ok := entrypoint.NormalizeUserTimezone(tz)
	if !ok {
		return schedulePreview{}, invalidTaskField("timezone", "invalid timezone: "+tz)
	}
	tz = normalizedTZ
	count := min(req.Count, 50)
	if count <= 0 {
		count = 5
	}

	times, err := scheduler.PreviewNextTimes(scheduler.ScheduleType(req.ScheduleType), req.ScheduleExpression, tz, count)
	if err != nil {
		field := scheduleFailureField(err)
		return schedulePreview{}, invalidTaskFieldFrom(field, "invalid schedule: "+err.Error(), scheduleFailurePublicMessage(field), err)
	}
	if len(times) == 0 && req.ScheduleType == string(scheduler.ScheduleTypeCron) {
		return schedulePreview{}, invalidTaskField("scheduleExpression", "invalid schedule: the cron expression never fires")
	}
	return schedulePreview{times: times, timezone: tz}, nil
}
