// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const pacedLoopDelay = time.Hour

func pacedLoopWorkflow(maxIterations int) *WorkflowConfig {
	return &WorkflowConfig{
		Name:      "pacedLoop",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "repeat", Type: "loop", BodyNode: "body", Condition: "1 == 1", MaxIterations: maxIterations, Delay: pacedLoopDelay},
			{ID: "body", Type: "agent", AgentName: "loopWorker", Timeout: time.Hour},
		},
	}
}

func loopDelayFiresAt(exec *WorkflowExecution, loopNodeID string) (firesAt time.Time, waiting bool) {
	exec.Executor.mu.Lock()
	defer exec.Executor.mu.Unlock()
	for _, timer := range exec.State.Timers {
		if timer.Kind == TimerKindLoopDelay && timer.NodeID == loopNodeID {
			return timer.FiresAt, true
		}
	}
	return time.Time{}, false
}

func iterationsOf(exec *WorkflowExecution, loopNodeID string) []int {
	exec.Executor.mu.Lock()
	defer exec.Executor.mu.Unlock()
	var iterations []int
	for _, branch := range exec.State.ActiveBranches[loopNodeID] {
		iterations = append(iterations, branch.Iteration)
	}
	return iterations
}

func answerWithoutWaitingOutTheDelay(t *testing.T, awe *checkpointAWE, subTaskID, text string) {
	t.Helper()
	handled := make(chan struct{})
	go func() {
		defer close(handled)
		awe.answerSubTask(t, subTaskID, text)
	}()
	select {
	case <-handled:
	case <-time.After(5 * time.Second):
		t.Fatal("the run was still handling an iteration's result after 5s: the loop delay holds the run instead of waiting on a timer")
	}
}

func TestLoopDelay_TheNextIterationWaitsOnAStoredTimerAndStartsWhenItFires(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, pacedLoopWorkflow(3), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1101"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	firstIteration := awe.lastSubTaskTo(t, "loopWorker")

	earliest := time.Now().Add(pacedLoopDelay)
	answerWithoutWaitingOutTheDelay(t, awe, firstIteration, "iteration-0")
	latest := time.Now().Add(pacedLoopDelay)

	if got := awe.sendsTo("loopWorker"); got != 1 {
		t.Fatalf("loop dispatched %d iterations before its delay ended, want only the first", got)
	}
	exec := executionFor(awe.w, taskID)
	firesAt, waiting := loopDelayFiresAt(exec, "repeat")
	if !waiting || firesAt.Before(earliest) || firesAt.After(latest) {
		t.Fatalf("loop delay timer stored = %v firing at %s, want one firing between %s and %s", waiting, firesAt, earliest, latest)
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})
	if got := awe.sendsTo("loopWorker"); got != 2 {
		t.Fatalf("iterations dispatched once the delay ended = %d, want 2", got)
	}
	if _, waiting := loopDelayFiresAt(exec, "repeat"); waiting {
		t.Error("the loop delay timer is still stored after it fired")
	}
	if got := iterationsOf(exec, "repeat"); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("iterations the loop records once its delay ended = %v, want [0 1]", got)
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})
	if got := awe.sendsTo("loopWorker"); got != 2 {
		t.Errorf("iterations dispatched after the same delay fired twice = %d, want 2", got)
	}
}

func TestLoopDelay_ACancelDuringTheDelayEndsTheRunAtOnce(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, pacedLoopWorkflow(3), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1102"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	answerWithoutWaitingOutTheDelay(t, awe, awe.lastSubTaskTo(t, "loopWorker"), "iteration-0")
	exec := executionFor(awe.w, taskID)

	cancelled := make(chan error, 1)
	go func() { cancelled <- exec.Executor.Advance(context.WithoutCancel(t.Context()), &EventCancel{}) }()
	select {
	case err := <-cancelled:
		if err != nil {
			t.Fatalf("cancel during the loop delay: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancel sent during the loop delay was not handled within 5s")
	}
	if !exec.Executor.settled() {
		t.Fatal("the run did not end on a cancel sent during its loop delay")
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})
	if got := awe.sendsTo("loopWorker"); got != 1 {
		t.Errorf("iterations dispatched after the run was cancelled = %d, want only the first", got)
	}
}

func TestLoopDelay_ADelayThatEndsAfterTheWorkflowDeadlineStartsNoIteration(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, pacedLoopWorkflow(3), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1106"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	answerWithoutWaitingOutTheDelay(t, awe, awe.lastSubTaskTo(t, "loopWorker"), "iteration-0")
	exec := executionFor(awe.w, taskID)
	if _, waiting := loopDelayFiresAt(exec, "repeat"); !waiting {
		t.Fatal("the loop is not waiting out its delay; test setup is wrong")
	}

	exec.Executor.mu.Lock()
	exec.State.WorkflowDeadline = time.Now().Add(-time.Minute)
	exec.Executor.mu.Unlock()
	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})

	if got := awe.sendsTo("loopWorker"); got != 1 {
		t.Errorf("iterations dispatched by a delay that ended after the workflow deadline = %d, want only the first", got)
	}
	if !exec.Executor.settled() {
		t.Error("the run did not end once its deadline had passed")
	}
}

func TestLoopDelay_ADelayThatEndsDuringTheExitChainOfAFailedRunStartsNoIteration(t *testing.T) {
	t.Parallel()
	cfg := pacedLoopWorkflow(3)
	cfg.Nodes = append(cfg.Nodes,
		&NodeConfig{ID: "other", Type: "agent", AgentName: "otherWorker", Timeout: time.Hour},
		&NodeConfig{ID: "cleanup", Type: "agent", AgentName: "cleanupWorker", Timeout: time.Hour},
	)
	cfg.OnExit = &ExitHandler{Always: "cleanup"}
	cfg.FailFast = true
	awe := startCheckpointAWE(t, cfg, sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1107"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	otherSubTask := awe.lastSubTaskTo(t, "otherWorker")
	answerWithoutWaitingOutTheDelay(t, awe, awe.lastSubTaskTo(t, "loopWorker"), "iteration-0")
	exec := executionFor(awe.w, taskID)

	deliverSubTaskResult(t, awe.w, otherSubTask, a2a.TaskStateFailed)
	if got := awe.sendsTo("cleanupWorker"); got != 1 {
		t.Fatalf("exit handler dispatched %d times after a step failed, want 1 (test setup)", got)
	}
	if _, waiting := loopDelayFiresAt(exec, "repeat"); !waiting {
		t.Fatal("the loop delay timer is gone before it fired; this test no longer reaches the handler")
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})

	if got := awe.sendsTo("loopWorker"); got != 1 {
		t.Errorf("iterations dispatched by a delay that ended during the exit chain = %d, want only the first", got)
	}
}

func twoPacedLoopsWorkflow() *WorkflowConfig {
	return &WorkflowConfig{
		Name:      "twoPacedLoops",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "repeatFirst", Type: "loop", BodyNode: "bodyFirst", Condition: "1 == 1", MaxIterations: 3, Delay: pacedLoopDelay},
			{ID: "bodyFirst", Type: "agent", AgentName: "firstWorker", Timeout: time.Hour},
			{ID: "repeatSecond", Type: "loop", BodyNode: "bodySecond", Condition: "1 == 1", MaxIterations: 3, Delay: pacedLoopDelay},
			{ID: "bodySecond", Type: "agent", AgentName: "secondWorker", Timeout: time.Hour},
		},
	}
}

func TestLoopDelay_ALoopWaitingOutItsDelayLeavesAnotherLoopsResultAlone(t *testing.T) {
	t.Parallel()
	awe := startCheckpointAWE(t, twoPacedLoopsWorkflow(), sharedStoreURL(t), checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1108"
	var acks ackCounter
	awe.deliver(t, taskID, &acks, false)
	firstLoopIteration := awe.lastSubTaskTo(t, "firstWorker")
	secondLoopIteration := awe.lastSubTaskTo(t, "secondWorker")

	answerWithoutWaitingOutTheDelay(t, awe, firstLoopIteration, "first-0")
	answerWithoutWaitingOutTheDelay(t, awe, secondLoopIteration, "second-0")

	exec := executionFor(awe.w, taskID)
	if _, waiting := loopDelayFiresAt(exec, "repeatFirst"); !waiting {
		t.Fatal("the first loop stored no delay timer after its iteration finished")
	}
	if _, waiting := loopDelayFiresAt(exec, "repeatSecond"); !waiting {
		t.Fatal("the second loop stored no delay timer: its iteration result was dropped while the first loop waited out its delay")
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeatSecond"})

	if got := awe.sendsTo("secondWorker"); got != 2 {
		t.Errorf("second loop iterations dispatched once its delay ended = %d, want 2", got)
	}
	if got := awe.sendsTo("firstWorker"); got != 1 {
		t.Errorf("first loop iterations dispatched when the second loop's delay ended = %d, want only the first", got)
	}
	if _, waiting := loopDelayFiresAt(exec, "repeatFirst"); !waiting {
		t.Error("the first loop's delay timer is gone after the second loop's delay ended")
	}
	if _, waiting := loopDelayFiresAt(exec, "repeatSecond"); waiting {
		t.Error("the second loop's delay timer is still stored after it fired")
	}

	awe.w.fireTimerEvent(exec.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeatFirst"})

	if first, second := awe.sendsTo("firstWorker"), awe.sendsTo("secondWorker"); first != 2 || second != 2 {
		t.Errorf("iterations dispatched once the first loop's delay ended too: first loop %d, second loop %d, want 2 and 2", first, second)
	}
	if _, waiting := loopDelayFiresAt(exec, "repeatFirst"); waiting {
		t.Error("the first loop's delay timer is still stored after it fired")
	}
}

func TestLoopDelay_ADelayedLoopWhoseConditionTurnsFalseEndsWithoutWaiting(t *testing.T) {
	t.Parallel()
	cfg := &WorkflowConfig{Nodes: []*NodeConfig{
		{ID: "repeat", Type: "loop", BodyNode: "body", Condition: `"{{body.output.status}}" == "continue"`, MaxIterations: 10, Delay: pacedLoopDelay},
		{ID: "body", Type: "agent", AgentName: "loopWorker"},
	}}
	state := NewExecutionState("wf", "e1")
	state.AddPending("repeat")
	e := newExecutorFor(t, cfg, state)

	e.handleLoopIterationComplete(e.execCtx.Ctx, "repeat", NodeCompletion{NodeID: "body", Output: map[string]any{"status": "done"}})

	if !state.IsNodeCompleted("repeat") {
		t.Fatal("a delayed loop whose condition turned false did not end")
	}
	if state.waitingOutLoopDelay("repeat") {
		t.Error("a delayed loop whose condition turned false stored a delay timer for an iteration that will not run")
	}
}

func TestCheckpointResume_ALoopWaitingOutItsDelayDoesNotHoldBackTheStoredReplyOfAStepBesideIt(t *testing.T) {
	t.Parallel()
	besideTheLoop := func() *WorkflowConfig {
		cfg := pacedLoopWorkflow(2)
		cfg.Nodes = append(cfg.Nodes, &NodeConfig{ID: "other", Type: "agent", AgentName: "otherWorker", Timeout: time.Hour})
		return cfg
	}
	dbURL := sharedStoreURL(t)
	first := startCheckpointAWE(t, besideTheLoop(), dbURL, checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1109"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	otherSubTask := first.lastSubTaskTo(t, "otherWorker")
	answerWithoutWaitingOutTheDelay(t, first, first.lastSubTaskTo(t, "loopWorker"), "iteration-0")
	if _, waiting := loopDelayFiresAt(executionFor(first.w, taskID), "repeat"); !waiting {
		t.Fatal("the loop stored no delay timer before the AWE died")
	}
	first.kill()

	second := startCheckpointAWE(t, besideTheLoop(), dbURL, checkpointFlag())
	if err := second.w.checkpointRepo.RecordStepReply(t.Context(), second.w.cfg.Name, otherSubTask, stepReplyPayload(t, otherSubTask, "other-done")); err != nil {
		t.Fatalf("record the reply of the step beside the loop: %v", err)
	}
	second.deliver(t, taskID, &secondAcks, true)
	restored := executionFor(second.w, taskID)
	if restored == nil {
		t.Fatal("the run was not restored from its checkpoint")
	}
	if got := second.sendsTo("loopWorker"); got != 0 {
		t.Fatalf("loop waiting out its delay dispatched %d iterations at the restore, want 0", got)
	}

	restored.Executor.mu.Lock()
	otherFinished := restored.State.IsNodeCompleted("other")
	restored.Executor.mu.Unlock()
	if !otherFinished {
		t.Error("the step beside the delayed loop did not finish from its stored reply at the restore: the restore left it behind with the loop")
	}
	if got := second.sendsTo("otherWorker"); got != 0 {
		t.Errorf("the step running beside the delayed loop was sent %d more times at the restore, want 0 (its sub-task was still in flight)", got)
	}
	if _, waiting := loopDelayFiresAt(restored, "repeat"); !waiting {
		t.Error("the restored loop's delay timer is gone after the step beside it finished")
	}
}

func TestCheckpointResume_LoopWaitingOutItsDelayKeepsItsTimerAndRepeatsNoIteration(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	first := startCheckpointAWE(t, pacedLoopWorkflow(2), dbURL, checkpointFlag())
	const taskID = "019e0000-0000-7000-8000-00000c0e1103"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	finishedIteration := first.lastSubTaskTo(t, "loopWorker")
	answerWithoutWaitingOutTheDelay(t, first, finishedIteration, "iteration-0")
	wantFiresAt, waiting := loopDelayFiresAt(executionFor(first.w, taskID), "repeat")
	if !waiting {
		t.Fatal("the loop stored no delay timer before the AWE died")
	}
	first.kill()

	second := startCheckpointAWE(t, pacedLoopWorkflow(2), dbURL, checkpointFlag())
	second.deliver(t, taskID, &secondAcks, true)
	restored := executionFor(second.w, taskID)
	if restored == nil {
		t.Fatal("the run was not restored from its checkpoint")
	}
	if got := second.sendsTo("loopWorker"); got != 0 {
		t.Fatalf("loop waiting out its delay dispatched %d iterations at the restore, want 0 until the timer fires", got)
	}
	if got, waiting := loopDelayFiresAt(restored, "repeat"); !waiting || !got.Equal(wantFiresAt) {
		t.Fatalf("restored loop delay timer stored = %v firing at %s, want its original %s", waiting, got, wantFiresAt)
	}

	second.answerSubTask(t, finishedIteration, "iteration-0")
	if got := iterationsOf(restored, "repeat"); len(got) != 1 || second.sendsTo("loopWorker") != 0 {
		t.Fatalf("a second copy of the finished iteration's reply moved the restored loop on: iterations %v, dispatches %d, want [0] and 0", got, second.sendsTo("loopWorker"))
	}
	if _, waiting := loopDelayFiresAt(restored, "repeat"); !waiting || restored.Executor.settled() {
		t.Fatal("a second copy of the finished iteration's reply ended the restored loop's delay or the run")
	}

	second.w.fireTimerEvent(restored.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})
	if got := second.sendsTo("loopWorker"); got != 1 {
		t.Fatalf("iterations dispatched by the restored run once the delay ended = %d, want 1", got)
	}
	if got := iterationsOf(restored, "repeat"); len(got) != 2 || got[0] != 0 || got[1] != 1 {
		t.Errorf("iterations the restored loop records = %v, want [0 1]: the finished one, then the next", got)
	}
	second.answer(t, "loopWorker", "iteration-1")
	if finalTaskOn(t, second.brk.snapshot(), checkpointReplyTo) == nil {
		t.Fatal("restored loop run did not answer its caller")
	}
	if _, waiting := loopDelayFiresAt(restored, "repeat"); waiting {
		t.Error("the loop stored a delay timer after its last iteration")
	}
}

func TestInProcessTimerManager_FiresAnOverdueLoopDelayForItsLoopNode(t *testing.T) {
	t.Parallel()
	fired := make(chan Event, 1)
	m := NewInProcessTimerManager(nil, func(_ string, event Event) { fired <- event })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go m.Start(ctx)

	m.Schedule("exec-paced", []Timer{{Kind: TimerKindLoopDelay, NodeID: "repeat", FiresAt: time.Now().Add(-time.Minute)}})

	select {
	case event := <-fired:
		elapsed, ok := event.(*EventLoopDelayElapsed)
		if !ok || elapsed.NodeID != "repeat" {
			t.Fatalf("overdue loop delay fired %#v, want an EventLoopDelayElapsed for node repeat", event)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("an overdue loop delay timer did not fire within 5s")
	}
}

func ungatedToolWorkflow(t *testing.T, nodes ...*NodeConfig) (*WorkflowInstance, *approvalArgTool) {
	t.Helper()
	w, rec := newHILWorkflow(t, nodes...)
	w.hilToolConfigs = map[string]tool.HILToolConfig{}
	w.tools.SetHILConfigs(w.hilToolConfigs)
	return w, rec
}

func TestCheckpointResume_LoopWaitingOutItsDelayDoesNotRunItsFinishedToolIterationAgain(t *testing.T) {
	t.Parallel()
	nodes := func() []*NodeConfig {
		return []*NodeConfig{
			{ID: "repeat", Type: "loop", BodyNode: "call_gated", Condition: "1 == 1", MaxIterations: 2, Delay: pacedLoopDelay},
			gatedCallNode(),
		}
	}
	first, firstTool := ungatedToolWorkflow(t, nodes()...)
	first.checkpointRepo = wfstore.NewRunRepo(first.pausedDB)
	firstCtx, killFirst := context.WithCancel(t.Context())
	first.ctx = firstCtx
	const taskID = "task-checkpoint-paced-tool-loop"
	var firstAcks, secondAcks ackCounter
	req, msg := deliveredRequest(taskID, &firstAcks, false)
	first.handleTaskRequest(t.Context(), *req, msg)
	waitFor(t, "the loop to start waiting out its delay", func() bool {
		exec := executionFor(first, taskID)
		if exec == nil {
			return false
		}
		_, waiting := loopDelayFiresAt(exec, "repeat")
		return waiting
	})
	if got := firstTool.calls(); got != 1 {
		t.Fatalf("tool runs before the AWE died = %d, want the first iteration only", got)
	}
	first.processStopping.Store(true)
	killFirst()

	second, secondTool := ungatedToolWorkflow(t, nodes()...)
	second.pausedDB, second.pausedRepo = first.pausedDB, first.pausedRepo
	second.checkpointRepo = first.checkpointRepo
	req, msg = deliveredRequest(taskID, &secondAcks, true)
	second.handleTaskRequest(t.Context(), *req, msg)
	second.wg.Wait()
	restored := executionFor(second, taskID)
	if restored == nil {
		t.Fatal("the run was not restored from its checkpoint")
	}
	if secondTool.executed() {
		t.Fatal("the restore ran the finished iteration's tool again instead of waiting out the loop delay")
	}

	second.fireTimerEvent(restored.State.ExecutionID, &EventLoopDelayElapsed{NodeID: "repeat"})
	waitFor(t, "the next iteration's tool to run once the delay ended", func() bool { return secondTool.calls() == 1 })
}
