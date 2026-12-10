// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func withApproverSets(a *Agent) {
	a.svc.FeatureRegistry().Register(
		features.Definition{Key: features.KeyNotifyService, Default: true},
		features.Definition{Key: features.KeyHILApproverSets, Default: true},
	)
}

func approverPauseReplica(t *testing.T, store session.Store, name string) (*Agent, *mockLLM, *mockBroker, *approvalRuns) {
	t.Helper()
	replica, mock, brk := replicaOf(t, store, name, withApproverSets)
	runs := &approvalRuns{}
	gateApprovalTool(t, replica, runs, time.Hour)
	gate := replica.cfg.HILToolConfigs[approvalTool]
	gate.Approvers = tool.HILApprovers{Users: []string{approverAlice, approverBob}}
	replica.SetHILToolConfigs(map[string]HILToolConfig{approvalTool: gate})
	return replica, mock, brk, runs
}

func startApproverTask(t *testing.T, holder *Agent, mock *mockLLM, taskID string) (*TaskExecutionState, string) {
	t.Helper()
	mock.responses = []*llm.ChatResponse{{
		FinishReason: "tool_calls",
		ToolCalls:    []llm.ToolCall{{ID: "call-send", Name: approvalTool, Arguments: approvalToolArgs}},
	}, {Content: "All done."}}
	resp, err := holder.HandleTask(t.Context(), taskID, concUserMessage("send the weekly report", "m-"+taskID), approvalUser(taskID))
	if err != nil || resp != nil {
		t.Fatalf("the task should pause on the approver approval: resp=%v err=%v", resp, err)
	}
	state := holder.pausedTasks.Load(taskID)
	if state == nil {
		t.Fatal("the task did not pause on its approver approval")
	}
	state.mu.Lock()
	pc := state.PendingCalls["call-send"]
	state.mu.Unlock()
	if pc == nil || pc.Kind != PendingCallApproverApproval || pc.HILRequestID == "" {
		t.Fatalf("pending call = %+v, want an approver_approval call", pc)
	}
	return state, pc.HILRequestID
}

func notifiedApprovers(brk *mockBroker, requestID string) bool {
	for _, m := range brk.getPublished() {
		if strings.HasPrefix(m.topic, "test-ns/sam/v1/notify/request/") && strings.Contains(string(m.payload), requestID) && strings.Contains(string(m.payload), approverBob) {
			return true
		}
	}
	return false
}

func TestApproverGatePausesTheTaskAndRunsOnTheApproversAnswer(t *testing.T) {
	forEachDurableStore(t, func(t *testing.T, store session.Store) {
		holder, mock, brk, runs := approverPauseReplica(t, store, "holder")
		_, requestID := startApproverTask(t, holder, mock, "task-approvers")

		if !notifiedApprovers(brk, requestID) {
			t.Fatal("the approvers were not sent the approval request")
		}
		if publishedUserInputRequest(brk, requestID) {
			t.Error("the task owner was shown an approval prompt for a call only the approvers may approve")
		}
		if holder.taskRunningHereForTest("task-approvers") {
			t.Error("the task holds a running turn while it waits on its approvers")
		}

		holder.handleNotifyHILResponse(notifyAnswer(t, approve(requestID, true)))

		assertResumedToCompletion(t, holder, mock, brk, "task-approvers", approvalToolOut)
		if runs.Load() != 1 {
			t.Errorf("the approved call ran %d times, want 1", runs.Load())
		}
	})
}

func TestTaskOwnerCannotAnswerTheirOwnApproverApprovalOnAnyPath(t *testing.T) {
	store := session.NewMemoryStore()
	holder, holderLLM, _, holderRuns := approverPauseReplica(t, store, "holder")
	other, _, _, otherRuns := approverPauseReplica(t, store, "other")
	_, requestID := startApproverTask(t, holder, holderLLM, "task-self")
	owner := hilSenderUser(concurrentUser.UserID)

	for name, replica := range map[string]*Agent{"holder": holder, "other": other} {
		if got := replica.routeUserInputResponse(t.Context(), approve(requestID, true), owner); got != hilRefused {
			t.Errorf("%s: owner's answer delivery = %v, want refused", name, got)
		}
	}
	settled := make(chan bool, 1)
	if !other.recordAnswerForTaskHeldElsewhereThen(approve(requestID, true), owner, func(recorded bool) { settled <- recorded }) {
		t.Fatal("could not queue the owner's answer for recording")
	}
	select {
	case <-settled:
	case <-time.After(5 * time.Second):
		t.Fatal("the queued owner's answer was never settled")
	}
	holder.expectApproverAnswer("task-early", "req-early", time.Hour)
	if got := holder.stashEarlyAnswer(approve("req-early", true), owner); got != hilRefused {
		t.Errorf("owner's early answer = %v, want refused", got)
	}
	if got := holder.stashEarlyAnswer(approve("req-early", true), hilSenderNotifyService); got != hilDelivered {
		t.Errorf("approvers' early answer = %v, want held", got)
	}

	cp, err := store.GetCheckpoint(context.Background(), "task-self")
	if err != nil || cp == nil || len(cp.ToolResults) != 0 {
		t.Fatalf("checkpoint = %+v, %v; want it still waiting with nothing recorded", cp, err)
	}
	if holderRuns.Load()+otherRuns.Load() != 0 {
		t.Error("the task owner approved their own call")
	}
}

func TestApproversAnswerAfterTheHolderDiedRunsTheCallOnceElsewhere(t *testing.T) {
	store := session.NewMemoryStore()
	holder, holderLLM, _, holderRuns := approverPauseReplica(t, store, "holder")
	survivor, survivorLLM, survivorBrk, survivorRuns := approverPauseReplica(t, store, "survivor")
	state, requestID := startApproverTask(t, holder, holderLLM, "task-kill")
	holder.pausedTasks.Delete("task-kill")
	loseOwner(t, store, state, 1)
	survivorLLM.responses = []*llm.ChatResponse{{Content: "All done."}}

	survivor.handleNotifyHILResponse(notifyAnswer(t, approve(requestID, true)))

	assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, "task-kill", approvalToolOut)
	if survivorRuns.Load() != 1 || holderRuns.Load() != 0 {
		t.Errorf("runs: survivor %d, dead holder %d; want 1 and 0", survivorRuns.Load(), holderRuns.Load())
	}
}

func TestApproverRefusalFromTheNotificationServiceIsReportedWhenResumed(t *testing.T) {
	holder, mock, brk, runs := approverPauseReplica(t, session.NewMemoryStore(), "holder")
	_, requestID := startApproverTask(t, holder, mock, "task-lookup-down")

	holder.handleNotifyHILResponse(notifyAnswer(t, &a2a.UserInputResponseData{
		Type: "user_input_response", RequestID: requestID, Status: "cancelled",
		Data: map[string]any{"reason": a2a.NotifyRefusalApproverLookupDown},
	}))

	assertResumedToCompletion(t, holder, mock, brk, "task-lookup-down", "could not look up its approvers")
	if runs.Load() != 0 {
		t.Errorf("a refused approval ran its call %d times", runs.Load())
	}
}

func TestCancellingAnApproverPauseWithdrawsTheRequest(t *testing.T) {
	holder, mock, brk, runs := approverPauseReplica(t, session.NewMemoryStore(), "holder")
	_, requestID := startApproverTask(t, holder, mock, "task-withdraw")

	holder.handleCancelRequest(&a2a.Request{ID: "req-cancel", Params: map[string]any{"id": "task-withdraw"}})

	if !waitUntil(func() bool {
		for _, m := range publishedOn(brk, a2a.NotifyReplyTopic("test-ns", requestID)) {
			if strings.Contains(string(m.payload), a2a.HILStatusWithdrawn) {
				return true
			}
		}
		return false
	}) {
		t.Fatal("cancelling the task did not withdraw the request from the approvers")
	}
	if runs.Load() != 0 {
		t.Errorf("a cancelled approval ran its call %d times", runs.Load())
	}
}

func TestApproverPauseCannotBeAdoptedByTheBuildBeforeIt(t *testing.T) {
	holder, mock, _, _ := approverPauseReplica(t, session.NewMemoryStore(), "holder")
	state, _ := startApproverTask(t, holder, mock, "task-version")

	blob, err := marshalTaskState(state)
	if err != nil {
		t.Fatal(err)
	}
	if got := stampedVersion(t, blob); got != checkpointVersionV4 {
		t.Fatalf("an approver pause is stamped version %d, want %d", got, checkpointVersionV4)
	}
	if _, olderErr := unmarshalTaskStateUpTo(blob, checkpointVersionV3); olderErr == nil {
		t.Fatal("a build that only knows version 3 read an approver pause")
	}
	restored, err := unmarshalTaskState(blob)
	if err != nil {
		t.Fatal(err)
	}
	if call := restored.PausedApprovals["call-send"]; !call.approversOnly {
		t.Error("the restored paused approval lost its approvers-only mark")
	}
}

func TestApproverRequestThatCannotBeSentRefusesTheCallAndForgetsTheSlot(t *testing.T) {
	holder, _, brk, _ := approverPauseReplica(t, session.NewMemoryStore(), "holder")
	brk.mu.Lock()
	brk.publishErr = errStoreBlip
	brk.mu.Unlock()
	sp := &StatusPublisher{}

	refused, refusal := holder.askApproversWithoutWaiting(t.Context(), sp, hilRequest{requestID: "req-unsent"}, approvalTool,
		tool.HILApprovers{Users: []string{approverBob}}, time.Hour)

	if refused == nil || refusal != tool.RefusalPromptFailed {
		t.Fatalf("result = %+v, refusal %q; want the call refused because the request was not sent", refused, refusal)
	}
	if slot := holder.early.forget(sp.TaskID(), "req-unsent"); slot != nil {
		t.Error("the early answer slot of an unsent request was kept")
	}
}

type checkpointTakenStore struct{ session.Store }

func (checkpointTakenStore) SaveCheckpoint(context.Context, *session.TaskCheckpoint) error {
	return session.ErrNotOwner
}

func TestAnApproverPauseWhoseTaskIsLostAtThePauseWithdrawsTheRequest(t *testing.T) {
	holder, mock, brk, runs := approverPauseReplica(t, checkpointTakenStore{Store: session.NewMemoryStore()}, "holder")
	mock.responses = []*llm.ChatResponse{{
		FinishReason: "tool_calls",
		ToolCalls:    []llm.ToolCall{{ID: "call-send", Name: approvalTool, Arguments: approvalToolArgs}},
	}, {Content: "All done."}}

	_, _ = holder.HandleTask(t.Context(), "task-lost", concUserMessage("send the weekly report", "m-task-lost"), approvalUser("task-lost"))

	if !waitUntil(func() bool {
		for _, m := range brk.getPublished() {
			if strings.HasPrefix(m.topic, a2a.NotifyReplyTopic("test-ns", "")) && strings.Contains(string(m.payload), a2a.HILStatusWithdrawn) {
				return true
			}
		}
		return false
	}) {
		t.Fatal("a task lost at its approver pause left the request with the approvers")
	}
	if runs.Load() != 0 {
		t.Errorf("a lost task ran its call %d times", runs.Load())
	}
}
