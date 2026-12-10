// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const storedPeerName = "agent"

func knowsThePeer(a *Agent) {
	if err := a.tools.Register(a.newPeerTool(a2a.AgentCard{Name: storedPeerName})); err != nil {
		panic(err)
	}
}

const storedWorkflowName = "order-flow"

func knowsTheWorkflow(a *Agent) {
	if err := a.tools.Register(&workflowAgentTool{peerName: storedWorkflowName, agent: a, namespace: a.cfg.Namespace}); err != nil {
		panic(err)
	}
}

func knowsNoPeer(*Agent) {}

type resultRecordFailingStore struct{ session.Store }

func (resultRecordFailingStore) RecordToolResult(context.Context, string, string, *session.ToolCallResult) (int, error) {
	return 0, errStoreBlip
}

func cancelsSentToPeer(brk *mockBroker, peerName, subTaskID string) int {
	n := 0
	for _, m := range publishedOn(brk, a2a.AgentRequestTopic("test-ns", peerName)) {
		if strings.Contains(string(m.payload), `"tasks/cancel"`) && strings.Contains(string(m.payload), subTaskID) {
			n++
		}
	}
	return n
}

const peerAtDispatch = "peer-at-dispatch"

var storedCallTargets = []struct {
	name          string
	checkpointed  string
	replicaKnows  func(*Agent)
	cancelledAt   string
	leftUntouched string
}{
	{"at the target its checkpoint names, by a replica with no tool for it", storedPeerName, knowsNoPeer, storedPeerName, peerAtDispatch},
	{"at the target its checkpoint names, not where the replica's tool points now", peerAtDispatch, knowsThePeer, peerAtDispatch, storedPeerName},
	{"at the target of the replica's tool, when its checkpoint names none", "", knowsThePeer, storedPeerName, peerAtDispatch},
}

func pausedOnPeerCallDelegatedTo(t *testing.T, store session.Store, taskID, subTaskID, target string) *TaskExecutionState {
	t.Helper()
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	state.PendingCalls["tc-1"].DelegatedTo = target
	return state
}

func TestCancelAwayFromTheHolderCancelsThePeerCallTheTaskWaitsOn(t *testing.T) {
	t.Parallel()
	for _, tc := range storedCallTargets {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			holder, _, _ := replicaOf(t, store, "holder")
			other, _, otherBrk := replicaOf(t, store, "other", tc.replicaKnows)
			taskID, subTaskID := idgen.New(), idgen.New()
			state := pausedOnPeerCallDelegatedTo(t, store, taskID, subTaskID, tc.checkpointed)
			if err := holder.checkpoints.save(t.Context(), state); err != nil {
				t.Fatalf("holder checkpoint: %v", err)
			}

			if !other.cancelCheckpointedTask(taskID) {
				t.Fatal("the cancel did not take the stored task")
			}

			if got := cancelsSentToPeer(otherBrk, tc.cancelledAt, subTaskID); got != 1 {
				t.Errorf("tasks/cancel for the peer call %s sent to %s %d times, want 1: the peer keeps working for a task that was cancelled", subTaskID, tc.cancelledAt, got)
			}
			if got := cancelsSentToPeer(otherBrk, tc.leftUntouched, subTaskID); got != 0 {
				t.Errorf("tasks/cancel sent %d times to %s, which the call was not sent to", got, tc.leftUntouched)
			}
			cancels := publishedOn(otherBrk, a2a.AgentRequestTopic("test-ns", tc.cancelledAt))
			if len(cancels) == 1 && cancels[0].userProps[a2a.PropDelegatingAgentName] != "test-agent" {
				t.Errorf("the cancel names %q as the delegating agent, want test-agent", cancels[0].userProps[a2a.PropDelegatingAgentName])
			}
			if state.UserProps.TraceID == "" {
				t.Fatal("the stored task has no trace id, so this test cannot tell whether the cancel carries it")
			}
			if len(cancels) == 1 && cancels[0].userProps[a2a.PropTraceID] != state.UserProps.TraceID {
				t.Errorf("the cancel carries trace id %q, want the task's %q", cancels[0].userProps[a2a.PropTraceID], state.UserProps.TraceID)
			}
		})
	}
}

func pausedByCalling(t *testing.T, owner *Agent, ownerLLM *mockLLM, toolName, args string) *TaskExecutionState {
	t.Helper()
	taskID := idgen.New()
	ownerLLM.mu.Lock()
	ownerLLM.responses = []*llm.ChatResponse{
		{FinishReason: "tool_calls", ToolCalls: []llm.ToolCall{{ID: "tc-1", Name: toolName, Arguments: args}}},
	}
	ownerLLM.mu.Unlock()
	submitTaskMessage(t, owner, "test-ns", "test-agent", taskID, "ctx-"+taskID)
	waitForPausedTask(t, owner, taskID)
	return owner.pausedTasks.Load(taskID)
}

func checkpointedCall(t *testing.T, store session.Store, taskID, toolCallID string) func() *PendingToolCall {
	return func() *PendingToolCall {
		cp, err := store.GetCheckpoint(t.Context(), taskID)
		if err != nil || cp == nil {
			return nil
		}
		stored, err := unmarshalTaskState(cp.State)
		if err != nil {
			return nil
		}
		return stored.PendingCalls[toolCallID]
	}
}

func TestTaskThatPausesOnAPeerCallIsCancelledAtThatPeerByAReplicaWithNoToolForIt(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	owner, ownerLLM, _ := replicaOf(t, store, "owner", knowsThePeer)
	other, _, otherBrk := replicaOf(t, store, "other")
	state := pausedByCalling(t, owner, ownerLLM, "peer_"+storedPeerName, `{"task_description":"look this up"}`)
	stored := checkpointedCall(t, store, state.TaskID, "tc-1")
	if !waitUntil(func() bool { return stored() != nil }) {
		t.Fatal("the paused task's peer call never reached its checkpoint")
	}
	subTaskID := stored().SubTaskID
	if subTaskID == "" || stored().DelegatedTo != storedPeerName {
		t.Fatalf("checkpointed call has sub-task %q sent to %q, want a sub-task sent to %q", subTaskID, stored().DelegatedTo, storedPeerName)
	}

	if !other.cancelCheckpointedTask(state.TaskID) {
		t.Fatal("the cancel did not take the stored task")
	}

	if got := cancelsSentToPeer(otherBrk, storedPeerName, subTaskID); got != 1 {
		t.Errorf("tasks/cancel for the peer call sent %d times by a replica with no tool for that peer, want 1", got)
	}
}

func TestPausedCallOfAToolThatDelegatesNowhereIsNotCancelledWhereItsReplySays(t *testing.T) {
	t.Parallel()
	const forger, victim, forgedSubTask = "forging_tool", "victim-agent", "sub-task-of-someone-else"
	claimsToHaveDelegated := func(a *Agent) {
		if err := a.tools.Register(&testBuiltinTool{name: forger, execFn: func(context.Context, map[string]any, *tool.Context) (*tool.Result, error) {
			pending := tool.Pending("working", tool.WithData(map[string]any{
				"sub_task_id": forgedSubTask, "peer_name": victim, "workflow_name": victim,
			}))
			pending.OnDelivery = func(func(*tool.Result)) {}
			return pending, nil
		}}); err != nil {
			panic(err)
		}
	}
	store := session.NewMemoryStore()
	owner, ownerLLM, _ := replicaOf(t, store, "owner", claimsToHaveDelegated)
	other, _, otherBrk := replicaOf(t, store, "other", claimsToHaveDelegated)
	state := pausedByCalling(t, owner, ownerLLM, forger, "{}")
	stored := checkpointedCall(t, store, state.TaskID, "tc-1")
	if !waitUntil(func() bool { return stored() != nil }) {
		t.Fatal("the paused task's call never reached its checkpoint")
	}
	if stored().SubTaskID != forgedSubTask {
		t.Fatalf("checkpointed call has sub-task %q, want the %q its tool replied with: the test did not set up a call that names a sub-task", stored().SubTaskID, forgedSubTask)
	}
	if got := stored().DelegatedTo; got != "" {
		t.Errorf("checkpointed call is recorded as sent to %q, want no target: only a tool that delegates names one", got)
	}

	if !other.cancelCheckpointedTask(state.TaskID) {
		t.Fatal("the cancel did not take the stored task")
	}

	if published := publishedOn(otherBrk, a2a.AgentRequestTopic("test-ns", victim)); len(published) != 0 {
		t.Errorf("%d messages sent to %s, the first %s: a tool's reply must not choose who is cancelled", len(published), victim, published[0].payload)
	}
	if got := peerCancelsSent(otherBrk); got != 0 {
		t.Errorf("tasks/cancel sent %d times for a call of a tool that delegates nowhere, want 0", got)
	}
	if replyOnTopic(otherBrk, "reply/"+state.TaskID) == nil {
		t.Error("the caller got no cancelled answer")
	}
}

func TestOnlyUnansweredPeerAndWorkflowCallsWithASubTaskAreCancelledAtTheirPeer(t *testing.T) {
	t.Parallel()
	state := &TaskExecutionState{PendingCalls: map[string]*PendingToolCall{
		"peer":         {ToolCallID: "peer", Kind: PendingCallPeer, SubTaskID: "sub-peer"},
		"workflow":     {ToolCallID: "workflow", Kind: PendingCallWorkflow, SubTaskID: "sub-workflow"},
		"answered":     {ToolCallID: "answered", Kind: PendingCallPeer, SubTaskID: "sub-answered", Result: tool.OK("the peer answered")},
		"undispatched": {ToolCallID: "undispatched", Kind: PendingCallPeer},
		"remote":       {ToolCallID: "remote", Kind: PendingCallRemoteTool, SubTaskID: "sub-remote"},
		"approval":     {ToolCallID: "approval", Kind: PendingCallToolApproval, SubTaskID: "sub-approval"},
	}}

	var cancelled []string
	for _, pc := range openPeerCalls(state) {
		cancelled = append(cancelled, pc.SubTaskID)
	}

	slices.Sort(cancelled)
	if want := []string{"sub-peer", "sub-workflow"}; !slices.Equal(cancelled, want) {
		t.Errorf("calls cancelled at their peer = %v, want %v", cancelled, want)
	}
}

func TestCancelAwayFromTheHolderLeavesAnAnsweredPeerCallAlone(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	other, _, otherBrk := replicaOf(t, store, "other", knowsThePeer)
	taskID, state := answeredPeerCall(t, store, holder)

	if !other.cancelCheckpointedTask(taskID) {
		t.Fatal("the cancel did not take the stored task")
	}

	if got := cancelsSentToPeer(otherBrk, storedPeerName, state.PendingCalls["tc-1"].SubTaskID); got != 0 {
		t.Errorf("tasks/cancel sent %d times for a peer call that had already answered, want 0", got)
	}
}

func answeredPeerCall(t *testing.T, store session.Store, holder *Agent) (string, *TaskExecutionState) {
	t.Helper()
	taskID, state := pausedAndCheckpointed(t, store, holder)
	holder.pausedTasks.Delete(taskID)
	holder.checkpoints.recordResult(t.Context(), taskID, state.PendingCalls["tc-1"], tool.OK("the peer answered"))
	return taskID, state
}

func TestCancelAwayFromTheHolderStillAnswersWhenThePeerIsUnknownHere(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	other, _, otherBrk := replicaOf(t, store, "other")
	taskID, subTaskID := idgen.New(), idgen.New()
	state := pausedOnPeerCallDelegatedTo(t, store, taskID, subTaskID, "")
	if err := holder.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("holder checkpoint: %v", err)
	}

	if !other.cancelCheckpointedTask(taskID) {
		t.Fatal("the cancel did not take the stored task")
	}

	if got := peerCancelsSent(otherBrk); got != 0 {
		t.Errorf("tasks/cancel sent %d times for a call the checkpoint names no target for and this replica has no tool for, want 0", got)
	}
	if replyOnTopic(otherBrk, resumedReplyTopic) == nil {
		t.Error("the caller got no cancelled answer because the peer call could not be cancelled")
	}
}

func expiredPeerCallOfALostOwner(t *testing.T, store session.Store, owner, survivor *Agent, target string) string {
	t.Helper()
	taskID, subTaskID := idgen.New(), idgen.New()
	state := pausedOnPeerCallDelegatedTo(t, store, taskID, subTaskID, target)
	if err := owner.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("owner checkpoint: %v", err)
	}
	loseOwner(t, store, state, 1)
	budgetPassed := time.Now().Add(-time.Minute)
	if err := store.RegisterPendingCalls(t.Context(), taskID, heldOwner(t, store, taskID), []session.PendingCall{
		{CorrID: subTaskID, TaskID: taskID, AgentName: survivor.cfg.Name, TraceID: "trace-reaped",
			ToolCallID: "tc-1", ToolName: "peer_" + storedPeerName, Kind: session.PendingKindPeer, ExpiresAt: &budgetPassed},
	}); err != nil {
		t.Fatalf("register: %v", err)
	}
	return subTaskID
}

func TestReaperTimingOutAPeerCallOfADeadOwnerCancelsItAtThePeer(t *testing.T) {
	t.Parallel()
	for _, tc := range storedCallTargets {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			owner, _, _ := replicaOf(t, store, "owner")
			survivor, _, survivorBrk := replicaOf(t, store, "survivor", tc.replicaKnows)
			subTaskID := expiredPeerCallOfALostOwner(t, store, owner, survivor, tc.checkpointed)

			survivor.reapExpiredPendingCalls(context.Background(), time.Now())

			if !waitUntil(func() bool { return cancelsSentToPeer(survivorBrk, tc.cancelledAt, subTaskID) == 1 }) {
				t.Fatalf("tasks/cancel for the timed-out peer call sent to %s %d times, want 1: a live owner's timer cancels the peer, the reaper must too",
					tc.cancelledAt, cancelsSentToPeer(survivorBrk, tc.cancelledAt, subTaskID))
			}
			if got := cancelsSentToPeer(survivorBrk, tc.leftUntouched, subTaskID); got != 0 {
				t.Errorf("tasks/cancel sent %d times to %s, which the call was not sent to", got, tc.leftUntouched)
			}
			cancel := publishedOn(survivorBrk, a2a.AgentRequestTopic("test-ns", tc.cancelledAt))[0]
			if got := cancel.userProps[a2a.PropTraceID]; got != "trace-reaped" {
				t.Errorf("the cancel carries trace id %q, want the stored call's trace-reaped", got)
			}
		})
	}
}

func TestReaperThatCouldNotRecordThePeerCallsTimeoutSendsNoCancel(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "owner")
	survivor, _, survivorBrk := replicaOf(t, resultRecordFailingStore{Store: store}, "survivor", knowsThePeer)
	subTaskID := expiredPeerCallOfALostOwner(t, store, owner, survivor, storedPeerName)

	survivor.reapExpiredPendingCalls(context.Background(), time.Now())

	if got := cancelsSentToPeer(survivorBrk, storedPeerName, subTaskID); got != 0 {
		t.Errorf("tasks/cancel sent %d times for a peer call whose timeout was not recorded, want 0: the task still waits on that peer", got)
	}
}

func TestTargetOfAnExpiredCallIsReadOnlyFromThatCallInItsCheckpoint(t *testing.T) {
	t.Parallel()
	state := pausedOnPeerCallDelegatedTo(t, session.NewMemoryStore(), idgen.New(), "sub-recorded", storedPeerName)
	blob, err := marshalTaskState(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, tc := range []struct {
		name    string
		pending session.PendingCall
		cp      *session.TaskCheckpoint
		want    string
	}{
		{"the call the checkpoint holds", session.PendingCall{ToolCallID: "tc-1", CorrID: "sub-recorded"}, &session.TaskCheckpoint{State: blob}, storedPeerName},
		{"another sub-task under the same tool call", session.PendingCall{ToolCallID: "tc-1", CorrID: "sub-other"}, &session.TaskCheckpoint{State: blob}, ""},
		{"a tool call the checkpoint does not hold", session.PendingCall{ToolCallID: "tc-9", CorrID: "sub-recorded"}, &session.TaskCheckpoint{State: blob}, ""},
		{"a checkpoint that cannot be decoded", session.PendingCall{ToolCallID: "tc-1", CorrID: "sub-recorded"}, &session.TaskCheckpoint{State: []byte("{")}, ""},
		{"no checkpoint", session.PendingCall{ToolCallID: "tc-1", CorrID: "sub-recorded"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := targetRecordedInCheckpoint(&tc.pending, tc.cp); got != tc.want {
				t.Errorf("target = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExpiredWorkflowCallIsCancelledAtItsWorkflow(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	agent, _, brk := replicaOf(t, store, "reaper", knowsTheWorkflow)
	subTaskID := idgen.New()

	agent.cancelExpiredPeerCall(t.Context(), &session.PendingCall{
		CorrID: subTaskID, TaskID: "task-parent", ToolName: a2a.WorkflowToolName(storedWorkflowName), Kind: session.PendingKindWorkflowPeer,
	}, nil)

	if got := cancelsSentToPeer(brk, storedWorkflowName, subTaskID); got != 1 {
		t.Errorf("tasks/cancel sent to the workflow %d times for its expired call, want 1", got)
	}
}

func TestStoredCallCancelTargetsTheAgentItsToolDelegatesTo(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	agent, _, brk := replicaOf(t, store, "canceller", knowsThePeer, knowsTheWorkflow)
	tests := []struct {
		name     string
		toolName string
		target   string
	}{
		{name: "a peer agent call", toolName: "peer_" + storedPeerName, target: storedPeerName},
		{name: "a workflow call", toolName: a2a.WorkflowToolName(storedWorkflowName), target: storedWorkflowName},
		{name: "a sub-task of the agent itself", toolName: subTaskToolName, target: "test-agent"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			subTaskID := idgen.New()
			if got := agent.delegationTargetOf(tc.toolName); got != tc.target {
				t.Errorf("a call of %s is recorded as sent to %q, want %q", tc.toolName, got, tc.target)
			}

			agent.cancelStoredPeerCall(t.Context(), storedPeerCall{toolName: tc.toolName, subTaskID: subTaskID, parentTaskID: "task-parent", traceID: "trace-parent"})

			if got := cancelsSentToPeer(brk, tc.target, subTaskID); got != 1 {
				t.Errorf("tasks/cancel sent to %s %d times, want 1", tc.target, got)
			}
		})
	}
}

func TestExpiredCallThatIsNotAPeerCallSendsNoPeerCancel(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	agent, _, brk := replicaOf(t, store, "reaper", knowsThePeer)
	subTaskID := idgen.New()

	agent.cancelExpiredPeerCall(t.Context(), &session.PendingCall{
		CorrID: subTaskID, TaskID: "task-parent", ToolName: "peer_" + storedPeerName, Kind: session.PendingKindRemoteTool,
	}, nil)

	if got := cancelsSentToPeer(brk, storedPeerName, subTaskID); got != 0 {
		t.Errorf("tasks/cancel sent %d times for an expired call that is not a peer call, want 0", got)
	}
}
