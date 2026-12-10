// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func parkedByAnEarlierRelease(t *testing.T, w *WorkflowInstance, requestID, executionID string) {
	t.Helper()
	run := runRowOf(t, w, executionID)
	if _, err := w.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_paused SET state_snapshot = ?, exec_context = ? WHERE request_id = ?`, run.StateSnapshot, run.ExecContext, requestID); err != nil {
		t.Fatalf("move the parked state onto the pause: %v", err)
	}
	if _, err := w.pausedDB.ExecContext(t.Context(), `DELETE FROM workflow_checkpoint WHERE execution_id = ?`, executionID); err != nil {
		t.Fatalf("drop the run row: %v", err)
	}
}

func stopOnClaim(w *WorkflowInstance) func() {
	return func() {
		w.executionsMu.Lock()
		w.stopping = true
		w.executionsMu.Unlock()
	}
}

func TestAnswer_ToAPauseParkedByAnEarlierReleaseClaimedAsTheInstanceStopsRefusesThePausedCallWithTheClaimsCodeAndAuditsOnlyAnApproval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		node       *NodeConfig
		registered tool.Tool
		gated      bool
		nodeStatus string
		refusal    tool.ApprovalRefusal
	}{
		{"an approval answered as the instance stops ends with the run", gatedTelemetryNode(), scriptedTool{schemaTool: &schemaTool{name: "gated"}, result: tool.OK("ran")}, true, "answered", tool.RefusalRunEnded},
		{"an approval that timed out as the instance stops keeps its timeout", gatedTelemetryNode(), scriptedTool{schemaTool: &schemaTool{name: "gated"}, result: tool.OK("ran")}, true, "timed_out", tool.RefusalTimedOut},
		{"a question answered as the instance stops ends with the run unaudited", askTelemetryNode(), deferringTool(""), false, "answered", tool.RefusalRunEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, brk := newHILTelemetryExecutor(t, tc.node, tc.registered)
			if tc.gated {
				gateTool(e, "gated")
			}
			audit := &approvalAudit{}
			installAudit(t, e, audit, true)
			requestID := pausedRequestID(t, e)
			parkedByAnEarlierRelease(t, e.instance, requestID, "exec-hil")
			e.instance.resumeClaimHook = stopOnClaim(e.instance)
			auditedBefore := len(audit.all())

			claim := claimStatusFor(tc.nodeStatus)
			e.instance.answer(t.Context(), requestID, claim, tc.nodeStatus, map[string]any{"approved": true})
			e.instance.wg.Wait()

			e.instance.executionsMu.Lock()
			registered := len(e.instance.executionsByID) + len(e.instance.executions)
			e.instance.executionsMu.Unlock()
			if registered != 0 {
				t.Errorf("%d executions still registered, want the run ended and forgotten", registered)
			}

			start, result := onePair(t, toolSignals(t, brk))
			assertToolNodeMetadata(t, start, tc.node.ID)
			assertHILRefusal(t, result, tool.HILRefusalErrorCode(tc.refusal))
			events := audit.all()[auditedBefore:]
			switch {
			case tc.gated && (len(events) != 1 || events[0].ApprovalRefusal != string(tc.refusal) || events[0].Success || events[0].ToolName != "gated"):
				t.Errorf("audit events = %+v, want one refusal %q of tool gated", events, tc.refusal)
			case !tc.gated && len(events) != 0:
				t.Errorf("audit events = %+v, want none for a question", events)
			}
			if row, err := e.instance.pausedRepo.Get(t.Context(), requestID); err != nil || row == nil || row.Status != claim {
				t.Errorf("pause row = %+v, %v; want it claimed as %q", row, err, claim)
			}
		})
	}
}
