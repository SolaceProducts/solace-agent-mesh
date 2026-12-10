// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

var (
	undeployedExecID = idgen.New()
	twiceExecID      = idgen.New()
	unreadableExecID = idgen.New()
)

func storedRun(t *testing.T, dbURL, executionID string) *wfstore.WorkflowRun {
	t.Helper()
	db, err := wfstore.Open(dbURL, slog.Default())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = db.Close() }()
	run, err := wfstore.NewRunRepo(db).Get(context.Background(), executionID)
	if err != nil || run == nil {
		t.Fatalf("read run %s: run=%v err=%v", executionID, run, err)
	}
	return run
}

func storedPauseOpen(t *testing.T, dbURL, requestID string) bool {
	t.Helper()
	db, err := wfstore.Open(dbURL, slog.Default())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = db.Close() }()
	row, err := wfstore.NewPausedRepo(db).Get(context.Background(), requestID)
	if err != nil {
		t.Fatalf("read pause %s: %v", requestID, err)
	}
	return row != nil && (row.Status == "paused" || row.Status == "answered")
}

func requireRunEndedInStore(t *testing.T, dbURL, executionID string) {
	t.Helper()
	waitForCondition(t, 5*time.Second, func() bool {
		return storedRun(t, dbURL, executionID).Status == wfstore.RunEnded
	}, "the run of the undeployed workflow is not ended")
	if run := storedRun(t, dbURL, executionID); run.HeldBy != "" {
		t.Errorf("the ended run is still held by %q", run.HeldBy)
	}
}

func TestStopForUndeploy_EndsAParkedRunOfTheWorkflowAnswersItsCallerAndClosesItsPause(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, brk broker.Broker, dbURL string) *WorkflowInstance
	}{
		{"parked by an AWE that has stopped since", func(t *testing.T, brk broker.Broker, dbURL string) *WorkflowInstance {
			parking := startedHILInstance(t, brk, dbURL)
			pausedRunOn(t, parking, undeployedExecID, "task-undeployed", "req-undeployed")
			if err := parking.Stop(t.Context()); err != nil {
				t.Fatalf("stop the parking AWE: %v", err)
			}
			return startedHILInstance(t, brk, dbURL)
		}},
		{"parked on the AWE that is undeploying", func(t *testing.T, brk broker.Broker, dbURL string) *WorkflowInstance {
			w := startedHILInstance(t, brk, dbURL)
			pausedRunOn(t, w, undeployedExecID, "task-undeployed", "req-undeployed")
			return w
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := connectedDevBroker(t)
			dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
			w := tc.setup(t, brk, dbURL)
			reply := subscribed(t, brk, requestAckReplyTo)
			next := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "nextAgent"))
			if storedRun(t, dbURL, undeployedExecID).Status != wfstore.RunParked {
				t.Fatal("test setup: the run is not parked")
			}

			if err := w.StopForUndeploy(t.Context()); err != nil {
				t.Fatalf("StopForUndeploy: %v", err)
			}

			requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowUndeployedMsg)
			requireRunEndedInStore(t, dbURL, undeployedExecID)
			if storedPauseOpen(t, dbURL, "req-undeployed") {
				t.Error("the pause of the ended run is still open; an answer to it would be accepted")
			}
			requireNothingMoreOn(t, brk, reply, "the run answered its caller twice")
			requireNothingMoreOn(t, brk, next, "the step after the pause was dispatched")
		})
	}
}

func TestStop_LeavesAParkedRunForTheNextDeploymentWhenTheWorkflowIsNotUndeployed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		stop func(w *WorkflowInstance, ctx context.Context) error
	}{
		{"a stop", (*WorkflowInstance).Stop},
		{"a stop for a replace", (*WorkflowInstance).StopForReplace},
		{"a stop for a process exit", (*WorkflowInstance).StopForProcessExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := connectedDevBroker(t)
			dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
			w := startedHILInstance(t, brk, dbURL)
			pausedRunOn(t, w, "exec-kept", "task-kept", "req-kept")
			reply := subscribed(t, brk, requestAckReplyTo)

			if err := tc.stop(w, t.Context()); err != nil {
				t.Fatalf("stop: %v", err)
			}

			if got := storedRun(t, dbURL, "exec-kept").Status; got != wfstore.RunParked {
				t.Errorf("run status = %s, want it left parked for the next copy of the workflow", got)
			}
			if !storedPauseOpen(t, dbURL, "req-kept") {
				t.Error("the pause was closed although the workflow stays deployed")
			}
			requireNothingMoreOn(t, brk, reply, "the caller was answered although the run can still continue")
		})
	}
}

func TestStopForUndeploy_LeavesTheParkedRunsOfAnotherWorkflowAlone(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	other := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{name: "other-wf", nodes: hilInstanceNodes()})
	pausedRunOn(t, other, "exec-other", "task-other", "req-other")
	undeployed := startedHILInstance(t, brk, dbURL)
	reply := subscribed(t, brk, requestAckReplyTo)

	if err := undeployed.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	if got := storedRun(t, dbURL, "exec-other").Status; got != wfstore.RunParked {
		t.Errorf("the other workflow's run status = %s, want it left parked", got)
	}
	if !storedPauseOpen(t, dbURL, "req-other") {
		t.Error("the other workflow's pause was closed")
	}
	requireNothingMoreOn(t, brk, reply, "the other workflow's caller was answered")
}

func TestStopForUndeploy_TwoAWEsUndeployingTheWorkflowTogetherAnswerTheCallerOnce(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	first := startedHILInstance(t, brk, dbURL)
	pausedRunOn(t, first, twiceExecID, "task-twice", "req-twice")
	second := startedHILInstance(t, brk, dbURL)
	reply := subscribed(t, brk, requestAckReplyTo)

	var wg sync.WaitGroup
	for _, w := range []*WorkflowInstance{first, second} {
		wg.Go(func() {
			if err := w.StopForUndeploy(context.Background()); err != nil {
				t.Errorf("StopForUndeploy: %v", err)
			}
		})
	}
	wg.Wait()

	requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowUndeployedMsg)
	requireRunEndedInStore(t, dbURL, twiceExecID)
	requireNothingMoreOn(t, brk, reply, "the run answered its caller twice")
}

func TestStopForUndeploy_EndsARunWhoseStoredStateCannotBeReadWithoutAnsweringItsCaller(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	w := startedHILInstance(t, brk, dbURL)
	pausedRunOn(t, w, unreadableExecID, "task-unreadable", "req-unreadable")
	if _, err := w.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_checkpoint SET state_snapshot = '{' WHERE execution_id = ?`, unreadableExecID); err != nil {
		t.Fatalf("corrupt the stored state: %v", err)
	}
	reply := subscribed(t, brk, requestAckReplyTo)

	if err := w.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	requireRunEndedInStore(t, dbURL, unreadableExecID)
	if storedPauseOpen(t, dbURL, "req-unreadable") {
		t.Error("the pause of the ended run is still open")
	}
	requireNothingMoreOn(t, brk, reply, "a run whose state could not be read answered its caller")
}

func TestStopForUndeploy_FailsARunPausedAndStillHeldHere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(t *testing.T, f *hilStopFixture) *WorkflowExecution
	}{
		{"paused on this AWE and not parked yet", func(t *testing.T, f *hilStopFixture) *WorkflowExecution {
			return f.exec
		}},
		{"taken over from the store with its pause still open", func(t *testing.T, f *hilStopFixture) *WorkflowExecution {
			f.park(t)
			run, took, err := f.w.runStore().TakeOverParked(t.Context(), "wf", "exec-paused", "wake:exec-paused")
			if err != nil || !took {
				t.Fatalf("take over the parked run: took=%v err=%v", took, err)
			}
			rebuilt, err := f.w.rebuildFromRun(run, nil, "wake:exec-paused")
			if err != nil {
				t.Fatalf("rebuildFromRun: %v", err)
			}
			t.Cleanup(rebuilt.Context.Cancel)
			f.w.registerExecution(rebuilt.State.ExecutionID, rebuilt)
			return rebuilt
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newHILStopFixture(t, false)
			exec := tc.prepare(t, f)

			if err := f.w.StopForUndeploy(context.Background()); err != nil {
				t.Fatalf("StopForUndeploy: %v", err)
			}

			if !finalized(exec) {
				t.Fatal("a run still held on the undeploying AWE was left unfinalized")
			}
			task := f.requireOneTerminal(t, a2a.TaskStateFailed)
			if got, _ := task.Metadata["error"].(string); !strings.Contains(got, workflowUndeployedMsg) {
				t.Errorf("terminal error = %q, want the undeployed message", got)
			}
			if got := f.rowStatusAfterStop(t); got == "paused" || got == "answered" {
				t.Errorf("paused row status after the undeploy = %q, want it closed", got)
			}
		})
	}
}

func TestStopForUndeploy_EndsARunParkedOnATimer(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	const taskID = "task-timer-undeployed"
	a := startCheckpointAWEWith(t, timerDefinition(), dbURL, durableWaitServices(features.KeyWorkflowDurableWaits, hilPauseResumeFlag))
	var acks ackCounter
	a.deliver(t, taskID, &acks, false)
	executionID := awaitParkedRun(t, a.w, taskID)
	if storedRun(t, dbURL, executionID).WakeAt == nil {
		t.Fatal("test setup: the parked timer run has no wake time")
	}

	if err := a.w.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	requireRunEndedInStore(t, dbURL, executionID)
	final := finalTaskOn(t, a.brk.snapshot(), checkpointReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateFailed {
		t.Fatalf("final response = %+v, want a failed task", final)
	}
	if payload, _ := json.Marshal(final); !strings.Contains(string(payload), workflowUndeployedMsg) {
		t.Errorf("final response = %s, want it to say %q", payload, workflowUndeployedMsg)
	}
}

func TestDAGExecutor_UndeployedFailsAnUnfinishedRunAndKeepsTheOutcomeOfARunInItsExitChain(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		seed      func(*WorkflowExecutionState)
		wantState a2a.TaskState
		wantText  string
	}{
		{"a waiting run", func(*WorkflowExecutionState) {}, a2a.TaskStateFailed, workflowUndeployedMsg},
		{"a run whose failure is decided but whose exit chain has not started", func(s *WorkflowExecutionState) {
			s.PendingOutcome, s.PendingErrorMsg = "failure", "step failed"
		}, a2a.TaskStateFailed, workflowUndeployedMsg},
		{"a run in its exit chain", func(s *WorkflowExecutionState) {
			s.PendingOutcome, s.PendingErrorMsg, s.InExitHandler = "failure", "step failed", true
		}, a2a.TaskStateFailed, "step failed"},
		{"a successful run in its exit chain", func(s *WorkflowExecutionState) {
			s.PendingOutcome, s.InExitHandler = "success", true
		}, a2a.TaskStateCompleted, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, brk, toolCancels := definitionChangeExecutor(t, tc.seed)

			if err := e.Advance(t.Context(), &EventUndeployed{}); err != nil {
				t.Fatalf("Advance: %v", err)
			}

			if toolCancels.Load() == 0 {
				t.Error("the run's in-flight tool call was not cancelled")
			}
			if got := cancelRequestsTo(brk.snapshot(), a2a.AgentRequestTopic("test-ns", "stepAgent")); got != 1 {
				t.Errorf("cancels sent to the running step's agent = %d, want 1", got)
			}
			if n := armedStepTimers(e); n != 0 {
				t.Errorf("%d step timers still armed after the run ended, want 0", n)
			}
			final := finalTaskOn(t, brk.snapshot(), definitionChangeReplyTo)
			if final == nil || final.Status.State != tc.wantState {
				t.Fatalf("final response = %+v, want state %s", final, tc.wantState)
			}
			if payload, _ := json.Marshal(final); !strings.Contains(string(payload), tc.wantText) {
				t.Errorf("final response = %s, want it to say %q", payload, tc.wantText)
			}
		})
	}
}

func TestWorkflowUndeployedMsg_NamesTheUndeployAndDiffersFromTheOtherStopMessages(t *testing.T) {
	t.Parallel()
	if !strings.Contains(workflowUndeployedMsg, "undeployed") {
		t.Errorf("undeployed message %q does not say the workflow was undeployed", workflowUndeployedMsg)
	}
	for _, other := range []string{workflowInstanceStoppedMsg, workflowDefinitionChangedMsg} {
		if workflowUndeployedMsg == other {
			t.Errorf("undeployed message equals %q; a caller could not tell the two apart", other)
		}
	}
}

func TestDAGExecutor_UndeployedLeavesAFinishedRunUntouched(t *testing.T) {
	t.Parallel()
	e, brk, toolCancels := definitionChangeExecutor(t, func(s *WorkflowExecutionState) { s.Finalized = true })

	e.mu.Lock()
	e.applyEvent(t.Context(), &EventUndeployed{})
	e.mu.Unlock()

	if msgs := brk.snapshot(); len(msgs) != 0 {
		t.Errorf("the event published %d messages for a finished run, first on %s", len(msgs), msgs[0].Topic)
	}
	if toolCancels.Load() != 0 {
		t.Error("the event cancelled the finished run's tool call")
	}
}

func parkedByAStoppedAWE(t *testing.T, brk broker.Broker, dbURL string, executionIDs ...string) *WorkflowInstance {
	t.Helper()
	parking := startedHILInstance(t, brk, dbURL)
	for _, id := range executionIDs {
		pausedRunOn(t, parking, id, "task-"+id, "req-"+id)
	}
	if err := parking.Stop(t.Context()); err != nil {
		t.Fatalf("stop the parking AWE: %v", err)
	}
	return startedHILInstance(t, brk, dbURL)
}

func TestRemove_EndsAParkedRunOfTheRemovedWorkflowAndAnswersItsCaller(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	executionID := idgen.New()
	w := parkedByAStoppedAWE(t, brk, dbURL, executionID)
	reply := subscribed(t, brk, requestAckReplyTo)

	if err := w.Remove(t.Context()); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowUndeployedMsg)
	requireRunEndedInStore(t, dbURL, executionID)
}

func TestStopForUndeploy_EndsTheParkedRunsWhenTheCallersContextIsAlreadyCancelled(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	executionID := idgen.New()
	w := parkedByAStoppedAWE(t, brk, dbURL, executionID)
	reply := subscribed(t, brk, requestAckReplyTo)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := w.StopForUndeploy(ctx); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowUndeployedMsg)
	requireRunEndedInStore(t, dbURL, executionID)
}

func TestStopForUndeploy_EndsParkedRunsBeyondTheFirstPage(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	ids := []string{idgen.New(), idgen.New(), idgen.New()}
	w := parkedByAStoppedAWE(t, brk, dbURL, ids...)
	w.undeployBatch = 1

	if err := w.StopForUndeploy(t.Context()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	for _, id := range ids {
		requireRunEndedInStore(t, dbURL, id)
	}
}

func TestStopForUndeploy_StopsARunThatIsStillExecutingTheWayAnyStopDoes(t *testing.T) {
	t.Parallel()
	w, brk := startedWorkflowInstance(t, onExitWorkflowConfig("undeploy-executing"))
	req, bmsg := authzTaskMessage("019e0000-0000-7000-8000-0000000044a1", a2a.UserProperties{UserID: "alice", ReplyTo: stopInflightReplyTo})
	w.handleTaskRequest(context.Background(), *req, bmsg)

	if err := w.StopForUndeploy(context.Background()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	final := finalTaskOn(t, brk.snapshot(), stopInflightReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateFailed {
		t.Fatalf("final response = %+v, want a failed task", final)
	}
	if got, _ := final.Metadata["error"].(string); got != workflowInstanceStoppedMsg {
		t.Errorf("terminal error = %q, want the instance-stopped message %q", got, workflowInstanceStoppedMsg)
	}
}

func undeployOnClaim(w *WorkflowInstance) func() {
	return func() {
		w.undeploying.Store(true)
		stopOnClaim(w)()
	}
}

func TestRun_ApprovalAnswerClaimedAsTheWorkflowIsUndeployedEndsTheRunAuditsTheApprovalAndAcksTheAnswer(t *testing.T) {
	t.Parallel()
	const taskID = "task-approval-undeployed"
	a, rec, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)
	c := peerUnderDefinitionV2(t, a)
	c.w.definitionHash = "definition-v1"
	c.w.resumeClaimHook = undeployOnClaim(c.w)

	var acks, nacks ackCounter
	c.w.handleWorkflowHILResponse(t.Context(), approvalAnswerWithStatus(t, c.w, requestID, "answered", approvedData(), &acks, &nacks))
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowUndeployedMsg)
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	requireRunEndedAndReleased(t, c.w, executionID)
	if rec.executed() || c.rec.executed() {
		t.Error("the approved tool ran although its workflow was being undeployed")
	}
	ev := c.audit.only(t)
	if ev.ToolName != "gated_call" || ev.Success || ev.ApprovalRefusal != string(tool.RefusalRunEnded) || ev.UserID != "alice" {
		t.Errorf("audit event = %+v, want a refusal %q of tool gated_call for alice", ev, tool.RefusalRunEnded)
	}
	_, result := onePair(t, toolSignalsQueuedOn(t, c.brk, c.status))
	assertHILRefusal(t, result, tool.HILRefusalErrorCode(tool.RefusalRunEnded))
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the answer was not acknowledged once the run ended")
	if nacks.acks() != 0 {
		t.Errorf("the answer was returned to the queue %d times", nacks.acks())
	}
}

func TestRun_DeadlineClaimedWhileStopForUndeployRunsEndsTheRunAsUndeployedAndAcksTheDeadline(t *testing.T) {
	t.Parallel()
	a, _ := newHILWorkflow(t, gatedCallNode(), afterNode())
	a.checkpointRepo = wfstore.NewRunRepo(a.pausedDB)
	_, executionID := parkedTask(t, a, "task-deadline-undeployed")
	b, _, brk := newPeer(t, a)
	b.pausedDB = ownHandleOnTheSameStore(t, a)
	b.pausedRepo, b.checkpointRepo = wfstore.NewPausedRepo(b.pausedDB), wfstore.NewRunRepo(b.pausedDB)
	replies := subscribed(t, brk, requestAckReplyTo)
	stopped := make(chan error, 1)
	b.resumeClaimHook = func() {
		go func() { stopped <- b.StopForUndeploy(context.Background()) }()
		waitForCondition(t, 5*time.Second, b.controlStopping, "StopForUndeploy did not start")
	}

	var acks, nacks ackCounter
	b.handleDeadline(t.Context(), deadlineDelivery(b, executionID, &acks, &nacks))

	requireFinalResponse(t, brk, replies, a2a.TaskStateFailed, workflowUndeployedMsg)
	requireNothingMoreOn(t, brk, replies, "the run answered its caller twice")
	requireRunEndedAndReleased(t, a, executionID)
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the deadline was not acknowledged once the run ended")
	if nacks.acks() != 0 {
		t.Errorf("the deadline was returned to the queue %d times", nacks.acks())
	}
	if err := <-stopped; err != nil {
		t.Errorf("StopForUndeploy: %v", err)
	}
}

func ownHandleOnTheSameStore(t *testing.T, w *WorkflowInstance) *wfstore.DB {
	t.Helper()
	var seq int
	var name, file string
	if err := w.pausedDB.RawDB().QueryRowContext(t.Context(), "PRAGMA database_list").Scan(&seq, &name, &file); err != nil {
		t.Fatalf("locate the store file: %v", err)
	}
	db, err := wfstore.Open("sqlite:///"+file, slog.Default())
	if err != nil {
		t.Fatalf("open a second handle on the store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func requireRunParkedInStore(t *testing.T, dbURL, executionID string) {
	t.Helper()
	if run := storedRun(t, dbURL, executionID); run.Status != wfstore.RunParked || run.EndedAt != nil {
		t.Errorf("run %s status = %q ended_at = %v, want it left parked", executionID, run.Status, run.EndedAt)
	}
}

func TestStopForUndeploy_RetriesAFailedListingOfTheParkedRuns(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		failures int
		ended    bool
	}{
		{name: "one failure is retried", failures: 1, ended: true},
		{name: "a listing that keeps failing leaves the runs parked", failures: undeployListAttempts, ended: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := connectedDevBroker(t)
			dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
			ids := []string{idgen.New(), idgen.New()}
			w := parkedByAStoppedAWE(t, brk, dbURL, ids...)
			var listings int
			w.parkedListFault = func() error {
				listings++
				if listings <= tc.failures {
					return errors.New("database unreachable")
				}
				return nil
			}

			if err := w.StopForUndeploy(t.Context()); err != nil {
				t.Fatalf("StopForUndeploy: %v", err)
			}

			for _, id := range ids {
				if tc.ended {
					requireRunEndedInStore(t, dbURL, id)
				} else {
					requireRunParkedInStore(t, dbURL, id)
				}
			}
		})
	}
}

func TestEndParkedRunsBefore_LeavesARunStartedAfterTheSweepBeganParked(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")
	earlier := idgen.New()
	before := idgen.New()
	later := idgen.New()
	w := parkedByAStoppedAWE(t, brk, dbURL, earlier, later)

	w.endParkedRunsBefore(t.Context(), w.runStore(), before)

	requireRunEndedInStore(t, dbURL, earlier)
	requireRunParkedInStore(t, dbURL, later)
}

func requireUndeployedError(t *testing.T, task a2a.Task) {
	t.Helper()
	if got, _ := task.Metadata["error"].(string); got != workflowUndeployedMsg {
		t.Errorf("terminal error = %q, want the undeployed message %q", got, workflowUndeployedMsg)
	}
}

func TestStopForUndeploy_FailsAResumedRebuiltRunAsInstanceStopped(t *testing.T) {
	t.Parallel()
	f := newHILStopFixture(t, false)
	f.park(t)
	f.w.answer(t.Context(), hilStopRequestID, "resumed", "approved", nil)

	if err := f.w.StopForUndeploy(context.Background()); err != nil {
		t.Fatalf("StopForUndeploy: %v", err)
	}

	requireStoppedError(t, f.requireOneTerminal(t, a2a.TaskStateFailed))
}

func TestFailInFlightExecutions_OnUndeployEndsARebuiltRunThatStillWaitsAsUndeployed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		closeStore bool
	}{
		{name: "its paused row is open", closeStore: false},
		{name: "its paused rows cannot be read", closeStore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newHILStopFixture(t, false)
			f.park(t)
			const holder = "wake:exec-paused"
			run, took, err := f.w.runStore().TakeOverParked(t.Context(), f.w.cfg.Name, "exec-paused", holder)
			if err != nil || !took {
				t.Fatalf("hold the parked run: took=%v err=%v", took, err)
			}
			rebuilt, err := f.w.rebuildFromRun(run, nil, holder)
			if err != nil {
				t.Fatalf("rebuildFromRun: %v", err)
			}
			t.Cleanup(rebuilt.Context.Cancel)
			f.w.registerExecution(rebuilt.State.ExecutionID, rebuilt)
			if tc.closeStore {
				if err = f.w.pausedDB.Close(); err != nil {
					t.Fatalf("close store: %v", err)
				}
			}

			f.w.failInFlightExecutions(true)

			if !finalized(rebuilt) {
				t.Fatal("a rebuilt run that may still wait was not ended on undeploy")
			}
			requireUndeployedError(t, f.requireOneTerminal(t, a2a.TaskStateFailed))
		})
	}
}
