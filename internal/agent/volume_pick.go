// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const volumeSlotKey = "volume_slot"

type volumePickPaused struct {
	requestID string
	timeout   time.Duration
	slot      string
}

func (p *volumePickPaused) Error() string {
	return "waiting for the user to pick a volume"
}

func (p *volumePickPaused) pendingResult() *tool.Result {
	return tool.Pending("Waiting for a volume to be picked", tool.WithData(map[string]any{
		"pending_kind":   session.PendingKindToolApproval,
		"hil_request_id": p.requestID,
		"hil_timeout_ns": float64(p.timeout),
		volumeSlotKey:    p.slot,
	}), tool.WithTrustedPending(tool.TrustedPendingVolumePick))
}

func (a *Agent) settleVolumePick(ctx context.Context, state *TaskExecutionState, sp *StatusPublisher, toolCtx *tool.Context, held pausedToolCall, resp *a2a.UserInputResponseData, logger *slog.Logger) *tool.Result {
	tc, call := held.toolCall, held.approval
	callCtx := *toolCtx
	callCtx.PrepareCall(tc.ID, tc.Name)
	callCtx.AgentMemory = a.memoryForCall(callCtx.AgentMemory, state)
	callCtx.PauseResume = false
	callCtx.PauseRemoteTools = false
	logger = logger.With("toolCallID", tc.ID, "tool", tc.Name)

	if a.svc == nil || a.svc.Volumes() == nil {
		return tool.Error(fmt.Sprintf("volume resolution for %s: volume service not available", tc.Name))
	}
	vrc := &volumeResolveCtx{ctx: ctx, sp: sp, userID: callCtx.Caller().Sub, sessionID: callCtx.SessionID, callerVolumeIDs: callCtx.CallerVolumeIDs}
	if _, err := a.pickedVolume(vrc, call.volumeSlot, resp); err != nil {
		return tool.Error(fmt.Sprintf("volume resolution for %s: %v", tc.Name, err))
	}
	if refused, _ := a.refusalToRunApprovedCall(ctx, state, logger); refused != nil {
		return refused
	}
	if a.tools.GetTool(tc.Name) == nil {
		return tool.Error(fmt.Sprintf("A volume was picked, but %q was removed from this agent's tools while the pick was waiting, so it was not run.", tc.Name))
	}
	if failed := a.prepareToolCall(ctx, sp, tc.Name, &callCtx); failed != nil {
		return failed
	}
	if hilCfg, gated := a.approvalGateFor(tc.Name, &callCtx, call.args); gated {
		if refused, refusal := a.checkToolApproval(ctx, sp, tc.Name, call.args, hilCfg, &callCtx); refused != nil {
			a.auditApprovalRefusal(ctx, &callCtx, tc.Name, refusal)
			return refused
		}
		callCtx.ApprovalReason = tool.ApprovalHuman
	}
	args, err := json.Marshal(call.args)
	if err != nil {
		logger.Error("cannot encode the arguments of a call held for a volume pick", "error", err)
		return tool.Error("A volume was picked, but the call's arguments could not be read back; it was not run.")
	}
	logger.Debug("running a call held for a volume pick")
	return a.runHeldCall(ctx, &callCtx, tc, string(args))
}
