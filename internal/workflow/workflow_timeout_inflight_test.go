// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
)

const timeoutInflightReplyTo = "test/reply/timeout-inflight"

func cancelRequestsNaming(msgs []capturedMessage, topic, subTaskID string) int {
	n := 0
	for _, m := range msgs {
		if m.Topic == topic && strings.Contains(string(m.Payload), `"tasks/cancel"`) && strings.Contains(string(m.Payload), subTaskID) {
			n++
		}
	}
	return n
}

func TestWorkflowTimeout_CancelsTheAgentStepStillRunning(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "work", Type: "agent", AgentName: "slowWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)

	taskID := "019e0000-0000-7000-8000-00000000440b"
	req, bmsg := authzTaskMessage(taskID, a2a.UserProperties{UserID: "alice", ReplyTo: timeoutInflightReplyTo})
	w.handleTaskRequest(context.Background(), *req, bmsg)

	workerTopic := a2a.AgentRequestTopic("test-ns", "slowWorker")
	subTaskID := requestIDSentTo(t, brk.snapshot(), workerTopic)
	run := w.residentRun(taskID)
	if run == nil {
		t.Fatal("the run is not resident after its first step was dispatched; test setup is wrong")
	}

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	if finalTaskOn(t, msgs, timeoutInflightReplyTo) == nil {
		t.Fatal("no terminal response published to the caller after the workflow timeout")
	}
	if got := cancelRequestsNaming(msgs, workerTopic, subTaskID); got != 1 {
		t.Errorf("tasks/cancel for the running step %s sent %d times after the workflow timeout, want 1", subTaskID, got)
	}
}

func TestWorkflowTimeout_CancelsEveryMapItemStillRunning(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-map",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "fanout", Type: "map", ItemsExpression: []any{"a", "b", "c"}, TemplateNode: "item"},
			{ID: "item", Type: "agent", AgentName: "itemWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)

	taskID := "019e0000-0000-7000-8000-00000000440c"
	req, bmsg := authzTaskMessage(taskID, a2a.UserProperties{UserID: "alice", ReplyTo: timeoutInflightReplyTo + "/map"})
	w.handleTaskRequest(context.Background(), *req, bmsg)

	workerTopic := a2a.AgentRequestTopic("test-ns", "itemWorker")
	dispatched := messageSendsTo(brk.snapshot(), workerTopic)
	if dispatched != 3 {
		t.Fatalf("map dispatched %d items before the timeout, want 3", dispatched)
	}
	run := w.residentRun(taskID)
	if run == nil {
		t.Fatal("the run is not resident after its map items were dispatched; test setup is wrong")
	}

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	if got := cancelRequestsTo(brk.snapshot(), workerTopic); got != dispatched {
		t.Errorf("tasks/cancel sent to %d of the %d running map items after the workflow timeout", got, dispatched)
	}
}

func startedRun(t *testing.T, w *WorkflowInstance, taskID, replyTo string) *WorkflowExecution {
	t.Helper()
	req, bmsg := authzTaskMessage(taskID, a2a.UserProperties{UserID: "alice", ReplyTo: replyTo})
	w.handleTaskRequest(context.Background(), *req, bmsg)
	run := w.residentRun(taskID)
	if run == nil {
		t.Fatal("the run is not resident after its first steps were dispatched; test setup is wrong")
	}
	return run
}

func TestWorkflowTimeout_SendsNoCancelToAStepThatAlreadyAnswered(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-answered",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "first", Type: "agent", AgentName: "firstWorker"},
			{ID: "second", Type: "agent", AgentName: "secondWorker", DependsOn: []string{"first"}},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	run := startedRun(t, w, "019e0000-0000-7000-8000-00000000440d", timeoutInflightReplyTo+"/answered")

	firstTopic := a2a.AgentRequestTopic("test-ns", "firstWorker")
	secondTopic := a2a.AgentRequestTopic("test-ns", "secondWorker")
	deliverSubTaskResult(t, w, requestIDSentTo(t, brk.snapshot(), firstTopic), a2a.TaskStateCompleted)
	secondSubTask := requestIDSentTo(t, brk.snapshot(), secondTopic)

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	if got := cancelRequestsTo(msgs, firstTopic); got != 0 {
		t.Errorf("tasks/cancel sent %d times to the step that had already answered, want 0", got)
	}
	if got := cancelRequestsNaming(msgs, secondTopic, secondSubTask); got != 1 {
		t.Errorf("tasks/cancel for the running step %s sent %d times after the workflow timeout, want 1", secondSubTask, got)
	}
}

func TestWorkflowTimeout_CancelsOnlyTheMapItemsStillRunning(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-map-partial",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "fanout", Type: "map", ItemsExpression: []any{"a", "b", "c"}, TemplateNode: "item"},
			{ID: "item", Type: "agent", AgentName: "itemWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	run := startedRun(t, w, "019e0000-0000-7000-8000-00000000440e", timeoutInflightReplyTo+"/map-partial")

	workerTopic := a2a.AgentRequestTopic("test-ns", "itemWorker")
	items := requestIDsSentTo(t, brk.snapshot(), workerTopic)
	if len(items) != 3 {
		t.Fatalf("map dispatched %d items before the timeout, want 3", len(items))
	}
	answered, running := items[0], items[1:]
	deliverSubTaskResult(t, w, answered, a2a.TaskStateCompleted)

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	if got := cancelRequestsNaming(msgs, workerTopic, answered); got != 0 {
		t.Errorf("tasks/cancel sent %d times to the map item that had already answered, want 0", got)
	}
	for _, subTaskID := range running {
		if got := cancelRequestsNaming(msgs, workerTopic, subTaskID); got != 1 {
			t.Errorf("tasks/cancel for the running map item %s sent %d times after the workflow timeout, want 1", subTaskID, got)
		}
	}
}

func TestWorkflowTimeout_CancelsOnlyTheLoopIterationStillRunning(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-loop",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "repeat", Type: "loop", BodyNode: "body", MaxIterations: 3},
			{ID: "body", Type: "agent", AgentName: "loopWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	run := startedRun(t, w, "019e0000-0000-7000-8000-00000000440f", timeoutInflightReplyTo+"/loop")

	workerTopic := a2a.AgentRequestTopic("test-ns", "loopWorker")
	firstIteration := requestIDSentTo(t, brk.snapshot(), workerTopic)
	deliverSubTaskResult(t, w, firstIteration, a2a.TaskStateCompleted)
	iterations := requestIDsSentTo(t, brk.snapshot(), workerTopic)
	if len(iterations) != 2 {
		t.Fatalf("loop dispatched %d iterations before the timeout, want 2", len(iterations))
	}

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	if got := cancelRequestsNaming(msgs, workerTopic, firstIteration); got != 0 {
		t.Errorf("tasks/cancel sent %d times to the loop iteration that had already answered, want 0", got)
	}
	if got := cancelRequestsNaming(msgs, workerTopic, iterations[1]); got != 1 {
		t.Errorf("tasks/cancel for the running loop iteration %s sent %d times after the workflow timeout, want 1", iterations[1], got)
	}
}

func TestWorkflowDeadlinePassed_AStepAnsweringLateStillCancelsTheStepStillRunning(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "deadline-passed-late-answer",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "quick", Type: "agent", AgentName: "quickWorker"},
			{ID: "slow", Type: "agent", AgentName: "slowWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	replyTo := timeoutInflightReplyTo + "/late-answer"
	run := startedRun(t, w, "019e0000-0000-7000-8000-000000004410", replyTo)

	quickTopic := a2a.AgentRequestTopic("test-ns", "quickWorker")
	slowTopic := a2a.AgentRequestTopic("test-ns", "slowWorker")
	quickSubTask := requestIDSentTo(t, brk.snapshot(), quickTopic)
	slowSubTask := requestIDSentTo(t, brk.snapshot(), slowTopic)

	run.Executor.mu.Lock()
	run.State.WorkflowDeadline = time.Now().Add(-time.Minute)
	run.Executor.mu.Unlock()
	deliverSubTaskResult(t, w, quickSubTask, a2a.TaskStateCompleted)

	msgs := brk.snapshot()
	final := finalTaskOn(t, msgs, replyTo)
	if final == nil {
		t.Fatal("no terminal response published to the caller once the deadline had passed")
	}
	if got := final.Metadata["termination_reason"]; got != a2a.TerminationWorkflowTimeout {
		t.Errorf("termination_reason = %v, want %q", got, a2a.TerminationWorkflowTimeout)
	}
	if got := cancelRequestsNaming(msgs, slowTopic, slowSubTask); got != 1 {
		t.Errorf("tasks/cancel for the running step %s sent %d times after the deadline passed, want 1", slowSubTask, got)
	}
}

func TestWorkflowTimeout_DuringTheExitChainLeavesTheExitHandlerRunning(t *testing.T) {
	t.Parallel()
	w, brk := startedWorkflowInstance(t, onExitWorkflowConfig("timeout-during-exit-chain"))
	replyTo := timeoutInflightReplyTo + "/exit-chain"
	run := startedRun(t, w, "019e0000-0000-7000-8000-000000004411", replyTo)

	deliverSubTaskResult(t, w, requestIDSentTo(t, brk.snapshot(), a2a.AgentRequestTopic("test-ns", "mainAgent")), a2a.TaskStateCompleted)
	cleanupTopic := a2a.AgentRequestTopic("test-ns", "cleanupAgent")
	cleanupSubTask := requestIDSentTo(t, brk.snapshot(), cleanupTopic)

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	if got := cancelRequestsTo(brk.snapshot(), cleanupTopic); got != 0 {
		t.Errorf("tasks/cancel sent %d times to the exit handler when the timeout fired during the exit chain, want 0", got)
	}
	deliverSubTaskResult(t, w, cleanupSubTask, a2a.TaskStateCompleted)
	final := finalTaskOn(t, brk.snapshot(), replyTo)
	if final == nil {
		t.Fatal("no terminal response published after the exit handler finished")
	}
	if final.Status.State != a2a.TaskStateCompleted {
		t.Errorf("terminal state = %q, want %q: the outcome reached before the exit chain", final.Status.State, a2a.TaskStateCompleted)
	}
}

func TestWorkflowTimeout_StillCancelsAMapItemThatTimedOutOnItsOwn(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-map-item-timeout",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "fanout", Type: "map", ItemsExpression: []any{"a", "b"}, TemplateNode: "item"},
			{ID: "item", Type: "agent", AgentName: "itemWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	run := startedRun(t, w, "019e0000-0000-7000-8000-000000004412", timeoutInflightReplyTo+"/map-item-timeout")

	workerTopic := a2a.AgentRequestTopic("test-ns", "itemWorker")
	items := requestIDsSentTo(t, brk.snapshot(), workerTopic)
	if len(items) != 2 {
		t.Fatalf("map dispatched %d items before the timeout, want 2", len(items))
	}
	timedOut := items[0]
	w.fireTimerEvent(run.State.ExecutionID, &EventNodeTimeout{
		NodeID: "item", SubTaskID: timedOut, MapNodeID: "fanout", ItemIndex: run.Executor.mapBranchIndex("fanout", timedOut),
	})
	if got := cancelRequestsTo(brk.snapshot(), workerTopic); got != 0 {
		t.Fatalf("tasks/cancel sent %d times before the workflow timeout; test setup is wrong", got)
	}

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	for _, subTaskID := range items {
		if got := cancelRequestsNaming(msgs, workerTopic, subTaskID); got != 1 {
			t.Errorf("tasks/cancel for the map item %s sent %d times after the workflow timeout, want 1", subTaskID, got)
		}
	}
}

func TestCheckpointResume_RunPastItsDeadlineCancelsTheStepItLeftRunning(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, fourStepWorkflow(), sharedStoreURL(t), checkpointFlag())
	const (
		taskID      = "019e0000-0000-7000-8000-00000c0e0c07"
		leftRunning = "019e0000-0000-7000-8000-00000c0e0c08"
	)
	state := NewExecutionState("four-steps", otherExecution)
	state.WorkflowDeadline = time.Now().Add(-time.Minute)
	state.PendingNodes["n1"] = true
	state.TrackSubTask(leftRunning, "n1")
	state.SetSubTaskTarget(leftRunning, "agent1")
	snapshot, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	insertCheckpoint(t, awe, testCheckpoint{
		TaskID: taskID, ExecutionID: otherExecution, WorkflowName: "four-steps", DefinitionHash: awe.w.definitionHash,
		StateSnapshot: string(snapshot), ExecContext: encodedExecContext(t, taskID),
	})

	var acks ackCounter
	awe.deliver(t, taskID, &acks, true)

	msgs := awe.brk.snapshot()
	final := finalTaskOn(t, msgs, checkpointReplyTo)
	if final == nil {
		t.Fatal("no terminal response published for a run restored past its deadline")
	}
	if got := final.Metadata["termination_reason"]; got != a2a.TerminationWorkflowTimeout {
		t.Errorf("termination_reason = %v, want %q", got, a2a.TerminationWorkflowTimeout)
	}
	if got := awe.sendsTo("agent1"); got != 0 {
		t.Errorf("a run restored past its deadline dispatched n1 %d times, want 0", got)
	}
	if got := cancelRequestsNaming(msgs, a2a.AgentRequestTopic("test-ns", "agent1"), leftRunning); got != 1 {
		t.Errorf("tasks/cancel for the step left running %s sent %d times on restore past the deadline, want 1", leftRunning, got)
	}
}

func twoParallelStepsRun(t *testing.T, name, taskID, replyTo string) (*WorkflowInstance, *capturingBroker, *WorkflowExecution) {
	t.Helper()
	cfg := &WorkflowConfig{
		Name:      name,
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "quick", Type: "agent", AgentName: "quickWorker"},
			{ID: "slow", Type: "agent", AgentName: "slowWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	return w, brk, startedRun(t, w, taskID, replyTo)
}

func TestWorkflowDeadlinePassed_AStepAnsweringLateStopsTheToolStillRunning(t *testing.T) {
	t.Parallel()
	w, brk, run := twoParallelStepsRun(t, "deadline-passed-tool", "019e0000-0000-7000-8000-000000004413", timeoutInflightReplyTo+"/late-answer-tool")
	quickSubTask := requestIDSentTo(t, brk.snapshot(), a2a.AgentRequestTopic("test-ns", "quickWorker"))

	var toolCancels atomic.Int32
	run.Executor.mu.Lock()
	run.Executor.execCtx.ToolCancel = func() { toolCancels.Add(1) }
	run.State.WorkflowDeadline = time.Now().Add(-time.Minute)
	run.Executor.mu.Unlock()
	deliverSubTaskResult(t, w, quickSubTask, a2a.TaskStateCompleted)

	if got := toolCancels.Load(); got != 1 {
		t.Errorf("in-flight tool nodes were cancelled %d times once the deadline had passed, want 1", got)
	}
}

func TestWorkflowDeadlinePassed_ACancelArrivingLateCancelsTheRunningStepOnce(t *testing.T) {
	t.Parallel()
	_, brk, run := twoParallelStepsRun(t, "deadline-passed-cancel", "019e0000-0000-7000-8000-000000004414", timeoutInflightReplyTo+"/late-cancel")
	slowTopic := a2a.AgentRequestTopic("test-ns", "slowWorker")
	slowSubTask := requestIDSentTo(t, brk.snapshot(), slowTopic)

	run.Executor.mu.Lock()
	run.State.WorkflowDeadline = time.Now().Add(-time.Minute)
	run.Executor.mu.Unlock()
	if err := run.Executor.Advance(t.Context(), &EventCancel{}); err != nil {
		t.Fatalf("Advance(EventCancel): %v", err)
	}

	if got := cancelRequestsNaming(brk.snapshot(), slowTopic, slowSubTask); got != 1 {
		t.Errorf("tasks/cancel for the running step %s sent %d times when a cancel arrived after the deadline, want 1", slowSubTask, got)
	}
}

func TestWorkflowTimeout_SendsNoCancelToALoopThatAlreadyFinished(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{
		Name:      "timeout-inflight-loop-finished",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "repeat", Type: "loop", BodyNode: "body", MaxIterations: 1},
			{ID: "body", Type: "agent", AgentName: "loopWorker"},
			{ID: "slow", Type: "agent", AgentName: "slowWorker"},
		},
	}
	w, brk := startedWorkflowInstance(t, cfg)
	run := startedRun(t, w, "019e0000-0000-7000-8000-000000004415", timeoutInflightReplyTo+"/loop-finished")

	loopTopic := a2a.AgentRequestTopic("test-ns", "loopWorker")
	slowTopic := a2a.AgentRequestTopic("test-ns", "slowWorker")
	slowSubTask := requestIDSentTo(t, brk.snapshot(), slowTopic)
	deliverSubTaskResult(t, w, requestIDSentTo(t, brk.snapshot(), loopTopic), a2a.TaskStateCompleted)
	if got := messageSendsTo(brk.snapshot(), loopTopic); got != 1 {
		t.Fatalf("loop dispatched %d iterations, want 1: it should have finished at its limit", got)
	}

	w.fireTimerEvent(run.State.ExecutionID, &EventWorkflowTimeout{})

	msgs := brk.snapshot()
	if got := cancelRequestsTo(msgs, loopTopic); got != 0 {
		t.Errorf("tasks/cancel sent %d times to a loop that had already finished, want 0", got)
	}
	if got := cancelRequestsNaming(msgs, slowTopic, slowSubTask); got != 1 {
		t.Errorf("tasks/cancel for the running step %s sent %d times after the workflow timeout, want 1", slowSubTask, got)
	}
}

func TestIsMapItemFailure_OnlyTheRecordedFailureShapeCounts(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		result any
		want   bool
	}{
		{"the value recorded for a failed item", mapItemFailure(errors.New("item timed out")), true},
		{"the same value after a checkpoint round trip", map[string]any{"error": "item timed out"}, true},
		{"an output that carries an error field among others", map[string]any{"error": "none", "status": "ok"}, false},
		{"an ordinary output", map[string]any{"status": "ok"}, false},
		{"a text output", "error", false},
		{"no output", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isMapItemFailure(tc.result); got != tc.want {
				t.Errorf("isMapItemFailure(%v) = %v, want %v", tc.result, got, tc.want)
			}
		})
	}
}
