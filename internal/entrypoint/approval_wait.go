// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"encoding/json"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

var withheldStatusObservers []func(ctx context.Context, s *ScheduledTaskService, a2aTaskID string, event *a2a.TaskStatusUpdateEvent)

func (s *ScheduledTaskService) observeStatus(ctx context.Context, a2aTaskID string, event *a2a.TaskStatusUpdateEvent) {
	for _, observe := range withheldStatusObservers {
		observe(ctx, s, a2aTaskID, event)
	}
}

func approvalWaitOf(event *a2a.TaskStatusUpdateEvent) (a2a.AwaitingApproval, bool) {
	if event.Status.Message == nil {
		return a2a.AwaitingApproval{}, false
	}
	for _, part := range event.Status.Message.Parts {
		raw, ok := part.Metadata[a2a.PartMetaAwaitingApproval]
		if !ok {
			continue
		}
		encoded, err := json.Marshal(raw)
		var wait a2a.AwaitingApproval
		if err != nil || json.Unmarshal(encoded, &wait) != nil || wait.RequestID == "" || wait.SinceMs <= 0 {
			return a2a.AwaitingApproval{}, false
		}
		return wait, true
	}
	return a2a.AwaitingApproval{}, false
}

func approvalWaitingUntil(event *a2a.TaskStatusUpdateEvent) (requestID string, until int64, waiting bool) {
	wait, ok := approvalWaitOf(event)
	if !ok || wait.Ended || wait.ExpiresAtMs <= 0 {
		return "", 0, false
	}
	return wait.RequestID, wait.ExpiresAtMs + store.ApprovalWaitGraceMs, true
}

func endedApprovalWaitOf(event *a2a.TaskStatusUpdateEvent) (requestID string, ended bool) {
	wait, ok := approvalWaitOf(event)
	if !ok || !wait.Ended {
		return "", false
	}
	return wait.RequestID, true
}

func (g *GatewayCore) holdTaskForApproval(taskID, requestID string, until int64) {
	if g.tasks == nil {
		return
	}
	g.holdTaskForEvent(taskID)
	g.pauseTaskTimeoutForUserInput(taskID, requestID, until)
}
