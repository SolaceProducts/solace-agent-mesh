// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
)

type delegationTool interface {
	delegationTarget() string
}

func (t *peerAgentTool) delegationTarget() string { return t.peerName }

func (t *workflowAgentTool) delegationTarget() string { return t.peerName }

func (t *subTaskTool) delegationTarget() string { return t.agent.cfg.Name }

func openPeerCalls(state *TaskExecutionState) []*PendingToolCall {
	var open []*PendingToolCall
	for _, pc := range state.PendingCalls {
		if (pc.Kind == PendingCallPeer || pc.Kind == PendingCallWorkflow) && pc.SubTaskID != "" && pc.Result == nil {
			open = append(open, pc)
		}
	}
	return open
}

func isStoredPeerCall(kind string) bool {
	return kind == session.PendingKindPeer || kind == session.PendingKindWorkflowPeer
}

func (a *Agent) delegationTargetOf(toolName string) string {
	if target, ok := a.tools.GetTool(toolName).(delegationTool); ok {
		return target.delegationTarget()
	}
	return ""
}

type storedPeerCall struct {
	delegatedTo  string
	toolName     string
	subTaskID    string
	parentTaskID string
	traceID      string
}

func (a *Agent) cancelExpiredPeerCall(ctx context.Context, pending *session.PendingCall, cp *session.TaskCheckpoint) {
	if !isStoredPeerCall(pending.Kind) {
		return
	}
	a.cancelStoredPeerCall(ctx, storedPeerCall{
		delegatedTo: targetRecordedInCheckpoint(pending, cp), toolName: pending.ToolName, subTaskID: pending.CorrID,
		parentTaskID: pending.TaskID, traceID: pending.TraceID,
	})
}

func targetRecordedInCheckpoint(pending *session.PendingCall, cp *session.TaskCheckpoint) string {
	if cp == nil {
		return ""
	}
	state, err := unmarshalTaskState(cp.State)
	if err != nil {
		return ""
	}
	if pc := state.PendingCalls[pending.ToolCallID]; pc != nil && pc.SubTaskID == pending.CorrID {
		return pc.DelegatedTo
	}
	return ""
}

func (a *Agent) cancelStoredPeerCall(ctx context.Context, call storedPeerCall) {
	target := call.delegatedTo
	if target == "" {
		target = a.delegationTargetOf(call.toolName)
	}
	if target == "" {
		a.logger.Warn("cannot cancel a paused peer call: its checkpoint names no target and its tool is not registered here",
			"tool", call.toolName, "subTaskID", call.subTaskID, "taskID", call.parentTaskID, "traceID", call.traceID)
		return
	}
	a.peerRouter.CancelAtPeer(ctx, call.subTaskID, a.cfg.Name, target, call.parentTaskID, call.traceID)
}
