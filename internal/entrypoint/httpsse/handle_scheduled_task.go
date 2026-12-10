// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const (
	errMsgTaskNotFound   = "scheduled task not found"
	errMsgTaskLoadFailed = "failed to get scheduled task"
	errMsgExecNotFound   = "execution not found"
)

func deriveTaskStatus(enabled bool, consecutiveFailureCount int) string {
	if !enabled {
		return "paused"
	}
	if consecutiveFailureCount > 0 {
		return "error"
	}
	return "active"
}

func requireRegisteredAgent(core *entrypoint.GatewayCore, name, targetType string) *scheduledTaskFieldError {
	if targetType == "workflow" {
		return nil
	}
	reg := core.AgentRegistry()
	if reg == nil {
		return nil
	}
	if reg.FindByConfiguredName(name) != nil {
		return nil
	}
	return badField("targetAgentName", fmt.Sprintf("targetAgentName %q is not a registered agent", name))
}

func (h *scheduledTaskHandler) requireRegisteredAgentForUpdate(task *store.ScheduledTask, fields map[string]any) *scheduledTaskFieldError {
	name := task.TargetAgentName
	if v, ok := fields["target_agent_name"].(string); ok {
		name = v
	}
	targetType := task.TargetType
	if v, ok := fields["target_type"].(string); ok {
		targetType = v
	}
	return requireRegisteredAgent(h.core, name, targetType)
}

type scheduledTaskHandler struct {
	core        *entrypoint.GatewayCore
	repo        *store.ScheduledTaskRepo
	service     *entrypoint.ScheduledTaskService
	sessKeyRepo *store.GatewaySessionKeyRepo
	artSvc      *artifact.ScopedService
	logger      *slog.Logger
}

func (h *scheduledTaskHandler) loadOwnedTask(w http.ResponseWriter, r *http.Request, logCtx string) (task *store.ScheduledTask, userID string, ok bool) {
	taskID := r.PathValue("id")
	if err := validatePathUUID(taskID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, "", false
	}
	task, fail := h.ownedTask(r.Context(), taskID, logCtx)
	if fail != nil {
		fail.write(w)
		return nil, "", false
	}
	return task, resolveUserID(r, h.core), true
}

type scheduledTaskResponse struct {
	ID                      string                `json:"id"`
	Name                    string                `json:"name"`
	Description             *string               `json:"description"`
	Namespace               string                `json:"namespace,omitempty"`
	ScheduleType            string                `json:"scheduleType"`
	ScheduleExpression      string                `json:"scheduleExpression"`
	Timezone                string                `json:"timezone"`
	TargetAgentName         string                `json:"targetAgentName"`
	TargetType              string                `json:"targetType"`
	TaskMessage             any                   `json:"taskMessage"`
	TaskMetadata            any                   `json:"taskMetadata,omitempty"`
	Enabled                 bool                  `json:"enabled"`
	Status                  string                `json:"status"`
	MaxRetries              int                   `json:"maxRetries"`
	RetryDelaySeconds       int                   `json:"retryDelaySeconds"`
	TimeoutSeconds          int                   `json:"timeoutSeconds"`
	Source                  string                `json:"source"`
	RunCount                int                   `json:"runCount"`
	ConsecutiveFailureCount int                   `json:"consecutiveFailureCount"`
	NotificationConfig      any                   `json:"notificationConfig,omitempty"`
	NextRunTime             *string               `json:"nextRunTime"`
	LastRunTime             *string               `json:"lastRunTime"`
	CreatedTime             string                `json:"createdAt"`
	UpdatedTime             string                `json:"updatedAt"`
	CreatedBy               string                `json:"createdBy"`
	UserID                  *string               `json:"userId,omitempty"`
	LastExecution           *lastExecutionSummary `json:"lastExecution,omitempty"`
	LastCompletedExecution  *lastExecutionSummary `json:"lastCompletedExecution,omitempty"`
	RunAs                   *string               `json:"runAs,omitempty"`
}

type lastExecutionSummary struct {
	ID           string  `json:"id"`
	Status       string  `json:"status"`
	ScheduledFor string  `json:"scheduledFor"`
	StartedAt    *string `json:"startedAt,omitempty"`
	CompletedAt  *string `json:"completedAt,omitempty"`
	DurationMs   *int64  `json:"durationMs,omitempty"`
	ErrorMessage *string `json:"errorMessage,omitempty"`
	TriggerType  string  `json:"triggerType"`
}

type executionResponse struct {
	ID                string  `json:"id"`
	ScheduledTaskID   string  `json:"scheduledTaskId"`
	Status            string  `json:"status"`
	A2ATaskID         *string `json:"a2aTaskId,omitempty"`
	ScheduledFor      string  `json:"scheduledFor"`
	StartedAt         *string `json:"startedAt,omitempty"`
	CompletedAt       *string `json:"completedAt,omitempty"`
	DurationMs        *int64  `json:"durationMs,omitempty"`
	ResultSummary     any     `json:"resultSummary,omitempty"`
	ErrorMessage      *string `json:"errorMessage,omitempty"`
	Artifacts         any     `json:"artifacts,omitempty"`
	NotificationsSent any     `json:"notificationsSent,omitempty"`
	RetryCount        int     `json:"retryCount"`
	TriggerType       string  `json:"triggerType"`
	SessionID         *string `json:"sessionId,omitempty"`
	TriggeredBy       *string `json:"triggeredBy,omitempty"`
	TaskSnapshot      any     `json:"taskSnapshot,omitempty"`
	RunAs             *string `json:"runAs,omitempty"`
}

type createScheduledTaskRequest struct {
	Name               string  `json:"name"`
	Description        *string `json:"description"`
	ScheduleType       string  `json:"scheduleType"`
	ScheduleExpression string  `json:"scheduleExpression"`
	Timezone           string  `json:"timezone"`
	TargetAgentName    string  `json:"targetAgentName"`
	TargetType         string  `json:"targetType"`
	TaskMessage        any     `json:"taskMessage"`
	TaskMetadata       any     `json:"taskMetadata"`
	MaxRetries         *int    `json:"maxRetries"`
	RetryDelaySeconds  *int    `json:"retryDelaySeconds"`
	TimeoutSeconds     *int    `json:"timeoutSeconds"`
	NotificationConfig any     `json:"notificationConfig"`
	Source             string  `json:"source"`
	Enabled            *bool   `json:"enabled"`
	UserLevel          *bool   `json:"userLevel"`
	RunAs              *string `json:"runAs"`
}

type previewRequest struct {
	ScheduleType       string `json:"scheduleType"`
	ScheduleExpression string `json:"scheduleExpression"`
	Timezone           string `json:"timezone"`
	Count              int    `json:"count"`
}

func executionToLastSummary(e *store.ScheduledTaskExecution) *lastExecutionSummary {
	if e == nil {
		return nil
	}
	triggerType := e.TriggerType
	if triggerType == "" {
		triggerType = store.TriggerTypeScheduled
	}
	s := &lastExecutionSummary{
		ID:           e.ID,
		Status:       e.Status,
		ScheduledFor: epochMsToISO8601(e.ScheduledFor),
		StartedAt:    optionalISO8601(e.StartedAt),
		CompletedAt:  optionalISO8601(e.CompletedAt),
		ErrorMessage: e.ErrorMessage,
		TriggerType:  triggerType,
	}
	if e.StartedAt != nil && e.CompletedAt != nil {
		d := *e.CompletedAt - *e.StartedAt
		s.DurationMs = &d
	}
	return s
}

func taskToDTO(t *store.ScheduledTask) scheduledTaskResponse {
	resp := scheduledTaskResponse{
		ID:                      t.ID,
		Name:                    t.Name,
		Description:             t.Description,
		ScheduleType:            t.ScheduleType,
		ScheduleExpression:      t.ScheduleExpression,
		Timezone:                t.Timezone,
		TargetAgentName:         t.TargetAgentName,
		TargetType:              t.TargetType,
		Enabled:                 t.Enabled,
		Status:                  deriveTaskStatus(t.Enabled, t.ConsecutiveFailureCount),
		MaxRetries:              t.MaxRetries,
		RetryDelaySeconds:       t.RetryDelaySeconds,
		TimeoutSeconds:          t.TimeoutSeconds,
		Source:                  t.Source,
		RunCount:                t.RunCount,
		ConsecutiveFailureCount: t.ConsecutiveFailureCount,
		NextRunTime:             optionalISO8601(t.NextRunAt),
		LastRunTime:             optionalISO8601(t.LastRunAt),
		CreatedTime:             epochMsToISO8601(t.CreatedAt),
		UpdatedTime:             epochMsToISO8601(t.UpdatedAt),
		CreatedBy:               t.CreatedBy,
		UserID:                  t.UserID,
		RunAs:                   t.RunAs,
	}

	var msgParsed any
	if err := json.Unmarshal([]byte(t.TaskMessage), &msgParsed); err == nil {
		resp.TaskMessage = msgParsed
	} else {
		resp.TaskMessage = t.TaskMessage
	}

	if t.TaskMetadata != nil {
		var metaParsed any
		if err := json.Unmarshal([]byte(*t.TaskMetadata), &metaParsed); err == nil {
			resp.TaskMetadata = metaParsed
		}
	}

	if t.NotificationConfig != nil {
		var ncParsed any
		if err := json.Unmarshal([]byte(*t.NotificationConfig), &ncParsed); err == nil {
			resp.NotificationConfig = ncParsed
		}
	}

	return resp
}

func legacyTriggerTypeOrScheduled(stored string) string {
	if stored == "" {
		return store.TriggerTypeScheduled
	}
	return stored
}

func executionToDTO(e *store.ScheduledTaskExecution) executionResponse {
	triggerType := legacyTriggerTypeOrScheduled(e.TriggerType)
	resp := executionResponse{
		ID:              e.ID,
		ScheduledTaskID: e.ScheduledTaskID,
		Status:          e.Status,
		A2ATaskID:       e.A2ATaskID,
		ScheduledFor:    epochMsToISO8601(e.ScheduledFor),
		StartedAt:       optionalISO8601(e.StartedAt),
		CompletedAt:     optionalISO8601(e.CompletedAt),
		ErrorMessage:    e.ErrorMessage,
		RetryCount:      e.RetryCount,
		TriggerType:     triggerType,
		TriggeredBy:     e.TriggeredBy,
		RunAs:           e.RunAs,
	}

	if e.StartedAt != nil && e.CompletedAt != nil {
		d := *e.CompletedAt - *e.StartedAt
		resp.DurationMs = &d
	}

	if e.ResultSummary != nil {
		var parsed any
		if err := json.Unmarshal([]byte(*e.ResultSummary), &parsed); err == nil {
			resp.ResultSummary = backfillLegacyResultSummary(parsed)
		}
	}
	if e.Artifacts != nil {
		var parsed any
		if err := json.Unmarshal([]byte(*e.Artifacts), &parsed); err == nil {
			resp.Artifacts = parsed
		}
	}
	if e.NotificationsSent != nil {
		var parsed any
		if err := json.Unmarshal([]byte(*e.NotificationsSent), &parsed); err == nil {
			resp.NotificationsSent = parsed
		}
	}
	if e.TaskSnapshot != nil {
		var parsed any
		if err := json.Unmarshal([]byte(*e.TaskSnapshot), &parsed); err == nil {
			resp.TaskSnapshot = parsed
		}
	}

	return resp
}

func (h *scheduledTaskHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createScheduledTaskRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	task, fail := h.createScheduledTask(r.Context(), req, resolveUserID(r, h.core))
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusCreated, taskToDTO(task))
}

func (h *scheduledTaskHandler) handleList(w http.ResponseWriter, r *http.Request) {
	page, pageSize, pageErr := parsePagination(r)
	if pageErr != nil {
		writeError(w, http.StatusBadRequest, pageErr.Error())
		return
	}
	enabledOnly := r.URL.Query().Get("enabledOnly") == "true"

	ownership := cmp.Or(r.URL.Query().Get("ownership"), "namespace")
	switch ownership {
	case "mine", "namespace", "all":
	default:
		writeError(w, http.StatusBadRequest, "ownership must be one of: mine, namespace, all")
		return
	}
	if ownership == "all" {
		ownership = "namespace"
	}

	views, total, fail := h.listScheduledTasks(r.Context(), resolveUserID(r, h.core), ownership, enabledOnly, pageSize, (page-1)*pageSize)
	if fail != nil {
		fail.write(w)
		return
	}
	dtos := make([]scheduledTaskResponse, len(views))
	for i, v := range views {
		dtos[i] = v.dto()
	}
	writeJSON(w, http.StatusOK, PaginatedResponse[scheduledTaskResponse]{
		Data: dtos,
		Meta: PaginationMeta{Pagination: newPaginationInfo(page, pageSize, total)},
	})
}

func (h *scheduledTaskHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadOwnedTask(w, r, "get")
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, h.viewTask(r.Context(), task).dto())
}

func (h *scheduledTaskHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadOwnedTask(w, r, "update")
	if !ok {
		return
	}
	var rawFields map[string]json.RawMessage
	if decErr := decodeJSON(r, &rawFields); decErr != nil {
		badRequestFromDecode(w, decErr)
		return
	}
	updated, fail := h.updateScheduledTask(r.Context(), task, rawFields)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, taskToDTO(updated))
}

func (h *scheduledTaskHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	task, userID, ok := h.loadOwnedTask(w, r, "delete")
	if !ok {
		return
	}
	if fail := h.deleteScheduledTask(r.Context(), task, userID); fail != nil {
		fail.write(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *scheduledTaskHandler) handleEnable(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadOwnedTask(w, r, "enable")
	if !ok {
		return
	}
	updated, fail := h.enableScheduledTask(r.Context(), task.ID)
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":   true,
		"message":   "Task enabled successfully",
		"taskId":    task.ID,
		"nextRunAt": updated.NextRunAt,
	})
}

func (h *scheduledTaskHandler) handleDisable(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadOwnedTask(w, r, "disable")
	if !ok {
		return
	}
	if fail := h.disableScheduledTask(r.Context(), task.ID); fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "Task disabled successfully",
		"taskId":  task.ID,
	})
}

func (h *scheduledTaskHandler) handleTrigger(w http.ResponseWriter, r *http.Request) {
	task, userID, ok := h.loadOwnedTask(w, r, "trigger")
	if !ok {
		return
	}
	taskID := task.ID

	execID, fail := h.triggerScheduledTask(r.Context(), task, userID)
	if fail != nil {
		fail.write(w)
		return
	}

	resourceURL := fmt.Sprintf("/api/v1/scheduledTasks/%s/executions", taskID)
	w.Header().Set("Location", resourceURL)
	writeJSON(w, http.StatusAccepted, OperationResponse{
		ID:          execID,
		Status:      OperationPending,
		ResourceURL: resourceURL,
	})
}

func (h *scheduledTaskHandler) handleRun(w http.ResponseWriter, r *http.Request) {
	task, userID, ok := h.loadOwnedTask(w, r, "run")
	if !ok {
		return
	}
	if _, fail := h.runScheduledTask(r.Context(), task, userID); fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "Task triggered",
		"taskId":  task.ID,
	})
}

func (h *scheduledTaskHandler) handleListExecutions(w http.ResponseWriter, r *http.Request) {
	task, _, ok := h.loadOwnedTask(w, r, "executions")
	if !ok {
		return
	}
	taskID := task.ID

	page, pageSize, pageErr := parsePagination(r)
	if pageErr != nil {
		writeError(w, http.StatusBadRequest, pageErr.Error())
		return
	}
	offset := (page - 1) * pageSize

	startDate, err := parseOptionalRFC3339(r.URL.Query().Get("startDate"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "startDate must be an RFC 3339 timestamp")
		return
	}
	endDate, err := parseOptionalRFC3339(r.URL.Query().Get("endDate"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "endDate must be an RFC 3339 timestamp")
		return
	}

	execs, err := h.repo.FindExecutionsByTask(r.Context(), taskID, pageSize, offset, startDate, endDate)
	if err != nil {
		writeInternalError(w, h.logger, "failed to list executions", "list executions", err)
		return
	}

	total, err := h.repo.CountExecutionsByTask(r.Context(), taskID, startDate, endDate)
	if err != nil {
		writeInternalError(w, h.logger, "failed to count executions", "count executions", err)
		return
	}

	dtos := make([]executionResponse, len(execs))
	dtoPtrs := make([]*executionResponse, len(execs))
	for i, e := range execs {
		dtos[i] = executionToDTO(e)
		dtoPtrs[i] = &dtos[i]
	}
	h.attachSessionIDs(r.Context(), dtoPtrs)

	writeJSON(w, http.StatusOK, PaginatedResponse[executionResponse]{
		Data: dtos,
		Meta: PaginationMeta{Pagination: newPaginationInfo(page, pageSize, total)},
	})
}

func (h *scheduledTaskHandler) handleRecentExecutions(w http.ResponseWriter, r *http.Request) {
	pageSize, parseErr := func() (int, error) {
		if raw := r.URL.Query().Get("pageSize"); raw != "" {
			_, sz, err := parsePagination(r)
			return sz, err
		}
		return 50, nil
	}()
	if parseErr != nil {
		writeError(w, http.StatusBadRequest, parseErr.Error())
		return
	}

	userID := resolveUserID(r, h.core)
	namespace := h.core.Config().Namespace

	execs, err := h.repo.FindRecentExecutions(r.Context(), namespace, &userID, pageSize)
	if err != nil {
		writeInternalError(w, h.logger, "failed to list recent executions", "list recent executions", err)
		return
	}

	dtos := make([]executionResponse, len(execs))
	dtoPtrs := make([]*executionResponse, len(execs))
	for i, e := range execs {
		dtos[i] = executionToDTO(e)
		dtoPtrs[i] = &dtos[i]
	}
	h.attachSessionIDs(r.Context(), dtoPtrs)

	total := len(dtos)
	writeJSON(w, http.StatusOK, PaginatedResponse[executionResponse]{
		Data: dtos,
		Meta: PaginationMeta{Pagination: newPaginationInfo(1, pageSize, total)},
	})
}

func (h *scheduledTaskHandler) attachSessionIDs(ctx context.Context, dtos []*executionResponse) {
	execIDs := make([]string, 0, len(dtos))
	for _, d := range dtos {
		execIDs = append(execIDs, d.ID)
	}
	mapping := h.executionSessionIDs(ctx, execIDs)
	for _, d := range dtos {
		if sid, ok := mapping[d.ID]; ok {
			s := sid
			d.SessionID = &s
		}
	}
}

func (h *scheduledTaskHandler) handleExecutionByA2ATask(w http.ResponseWriter, r *http.Request) {
	a2aTaskID := r.PathValue("a2aTaskId")
	if err := validatePathUUID(a2aTaskID); err != nil {
		writeError(w, http.StatusNotFound, errMsgExecNotFound)
		return
	}

	exec, err := h.repo.GetExecutionByA2ATaskID(r.Context(), a2aTaskID)
	if err != nil {
		h.logger.Error("get execution by a2a task", "error", err)
		writeError(w, http.StatusInternalServerError, "failed to get execution")
		return
	}
	if exec == nil {
		writeError(w, http.StatusNotFound, errMsgExecNotFound)
		return
	}
	if !h.authorizeExecutionParent(w, r, exec, "get execution by a2a task") {
		return
	}

	dto := executionToDTO(exec)
	h.attachSessionIDs(r.Context(), []*executionResponse{&dto})
	writeJSON(w, http.StatusOK, dto)
}

func (h *scheduledTaskHandler) handleSchedulerStatus(w http.ResponseWriter, r *http.Request) {
	status, fail := h.schedulerStatus(r.Context())
	if fail != nil {
		fail.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instanceId":             status.instanceID,
		"namespace":              status.namespace,
		"activeTasksCount":       status.activeTasks,
		"runningExecutionsCount": status.runningExecution,
		"schedulerRunning":       true,
		"pendingResultsCount":    status.pendingExecution,
	})
}

func (h *scheduledTaskHandler) handlePreview(w http.ResponseWriter, r *http.Request) {
	var req previewRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	preview, fail := previewSchedule(req)
	if fail != nil {
		fail.write(w)
		return
	}
	formatted := make([]string, 0, len(preview.times))
	for _, t := range preview.times {
		formatted = append(formatted, t.Format(time.RFC3339))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nextTimes":          formatted,
		"scheduleType":       req.ScheduleType,
		"scheduleExpression": req.ScheduleExpression,
		"timezone":           preview.timezone,
	})
}

func backfillLegacyResultSummary(parsed any) any {
	m, ok := parsed.(map[string]any)
	if !ok {
		return parsed
	}
	if _, hasNew := m["agentResponse"]; !hasNew {
		if v, ok := m["text"].(string); ok && v != "" {
			m["agentResponse"] = v
			if _, hasFull := m["agentResponseFull"]; !hasFull {
				m["agentResponseFull"] = v
			}
		}
	}
	if _, hasNew := m["messages"]; !hasNew {
		if v, ok := m["history"]; ok {
			m["messages"] = v
		}
	}
	return m
}

func parseOptionalRFC3339(raw string) (*int64, error) {
	if raw == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, err
	}
	ms := t.UnixMilli()
	return &ms, nil
}

func (h *scheduledTaskHandler) loadOwnedExecution(w http.ResponseWriter, r *http.Request, logCtx string) (*store.ScheduledTaskExecution, bool) {
	execID := r.PathValue("id")
	if err := validatePathUUID(execID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return nil, false
	}
	exec, fail := h.ownedExecution(r.Context(), execID, logCtx)
	if fail != nil {
		fail.write(w)
		return nil, false
	}
	return exec, true
}

func (h *scheduledTaskHandler) authorizeExecutionParent(w http.ResponseWriter, r *http.Request, exec *store.ScheduledTaskExecution, logCtx string) bool {
	if fail := h.executionParentFailure(r.Context(), exec, logCtx); fail != nil {
		fail.write(w)
		return false
	}
	return true
}

func (h *scheduledTaskHandler) handleGetExecution(w http.ResponseWriter, r *http.Request) {
	exec, ok := h.loadOwnedExecution(w, r, "get execution")
	if !ok {
		return
	}
	dto := executionToDTO(exec)
	h.attachSessionIDs(r.Context(), []*executionResponse{&dto})
	writeJSON(w, http.StatusOK, dto)
}

func (h *scheduledTaskHandler) handleDeleteExecution(w http.ResponseWriter, r *http.Request) {
	exec, ok := h.loadOwnedExecution(w, r, "delete execution")
	if !ok {
		return
	}
	if fail := h.deleteExecution(r.Context(), exec); fail != nil {
		fail.write(w)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
