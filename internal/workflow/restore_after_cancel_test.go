// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type cancelReadFailingStore struct{ session.Store }

func (cancelReadFailingStore) TaskCancelled(context.Context, string) (bool, error) {
	return false, errors.New("database down")
}

type cancelStoredDuring struct {
	session.Store
	beforeItIsStored func()
}

func (s cancelStoredDuring) RecordTaskCancel(ctx context.Context, c session.TaskCancel) error {
	s.beforeItIsStored()
	return s.Store.RecordTaskCancel(ctx, c)
}

func checkpointAWEWithCancels(t *testing.T, dbURL string, cancels session.Store, logs *syncBuffer) *checkpointAWE {
	t.Helper()
	svc := &stubServices{brk: &capturingBroker{}, features: checkpointFlag(), sessions: cancels}
	if logs != nil {
		svc.logger = slog.New(slog.NewTextHandler(logs, nil))
	}
	return startCheckpointAWEWith(t, fourStepWorkflow(), dbURL, svc)
}

func killedWithItsSecondStepInFlight(t *testing.T, dbURL string, cancels session.Store, taskID string) (inFlight string) {
	t.Helper()
	first := checkpointAWEWithCancels(t, dbURL, cancels, nil)
	var acks ackCounter
	first.deliver(t, taskID, &acks, false)
	first.answer(t, "agent1", "output-of-n1")
	inFlight = first.lastSubTaskTo(t, "agent2")
	first.kill()
	return inFlight
}

func (a *checkpointAWE) handlesTheCancelOf(t *testing.T, taskID string) {
	t.Helper()
	var acks, nacks ackCounter
	req, msg := cancelDelivery(taskID, &acks, &nacks)
	a.w.handleCancelRequest(t.Context(), req, msg)
	if acks.acks() != 1 || nacks.acks() != 0 {
		t.Fatalf("cancel acks = %d, nacks = %d; want it acknowledged once", acks.acks(), nacks.acks())
	}
}

func (a *checkpointAWE) cancelledAnswers(t *testing.T) int {
	t.Helper()
	final := finalTaskOn(t, a.brk.snapshot(), checkpointReplyTo)
	if final == nil {
		return 0
	}
	if final.Status.State != a2a.TaskStateCancelled {
		t.Fatalf("final response state = %s, want cancelled", final.Status.State)
	}
	return 1
}

func (a *checkpointAWE) requireNoStepSent(t *testing.T) {
	t.Helper()
	for _, agentName := range []string{"agent1", "agent2", "agent3", "agent4"} {
		if got := a.sendsTo(agentName); got != 0 {
			t.Errorf("a cancelled run sent %d step requests to %s, want none", got, agentName)
		}
	}
}

func TestCheckpointResume_RunCancelledWhileItsAWEWasDeadIsCancelledWhenItsRequestIsRedelivered(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	const taskID = "019e0000-0000-7000-8000-00000c0ca001"
	inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, taskID)

	survivor := checkpointAWEWithCancels(t, dbURL, cancels, nil)
	survivor.handlesTheCancelOf(t, taskID)
	if got := survivor.cancelledAnswers(t); got != 0 {
		t.Fatalf("the cancel of a run no AWE holds answered the caller %d times, want its run to answer", got)
	}
	var acks ackCounter
	survivor.deliver(t, taskID, &acks, true)

	if got := survivor.cancelledAnswers(t); got != 1 {
		t.Fatalf("cancelled answers after the redelivery = %d, want 1", got)
	}
	survivor.requireNoStepSent(t)
	if !cancelSentFor(survivor.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "agent2"), inFlight) {
		t.Error("the step still running when the AWE died was not cancelled")
	}
	if acks.acks() != 1 {
		t.Errorf("redelivered request acks = %d, want 1", acks.acks())
	}
	if executionFor(survivor.w, taskID) != nil {
		t.Error("the cancelled run is still tracked by the AWE that ended it")
	}
	if run, err := survivor.w.checkpointStore().LiveRunForTask(t.Context(), "four-steps", taskID); err != nil || run != nil {
		t.Errorf("stored run = %+v, %v; want it ended", run, err)
	}
}

func TestCheckpointResume_RunCancelledWhileItsAWEWasDeadDoesNotSendTheStepAfterAReplyRecordedMeanwhile(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	const taskID = "019e0000-0000-7000-8000-00000c0ca006"
	inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, taskID)

	survivor := checkpointAWEWithCancels(t, dbURL, cancels, nil)
	if err := survivor.w.checkpointStore().RecordStepReply(t.Context(), "four-steps", inFlight, stepReplyPayload(t, inFlight, "output-of-n2")); err != nil {
		t.Fatalf("record the reply of the step that was running when the AWE died: %v", err)
	}
	survivor.handlesTheCancelOf(t, taskID)
	var acks ackCounter
	survivor.deliver(t, taskID, &acks, true)

	if got := survivor.cancelledAnswers(t); got != 1 {
		t.Fatalf("cancelled answers after the redelivery = %d, want 1", got)
	}
	survivor.requireNoStepSent(t)
	if acks.acks() != 1 {
		t.Errorf("redelivered request acks = %d, want 1", acks.acks())
	}
}

func TestCheckpointResume_StoredCancelOfAnotherTaskLeavesTheRedeliveredRunContinuing(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	const taskID = "019e0000-0000-7000-8000-00000c0ca002"
	inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, taskID)

	survivor := checkpointAWEWithCancels(t, dbURL, cancels, nil)
	survivor.handlesTheCancelOf(t, "019e0000-0000-7000-8000-00000c0ca0ff")
	var acks ackCounter
	survivor.deliver(t, taskID, &acks, true)

	assertSubTaskReattached(t, survivor, executionFor(survivor.w, taskID), inFlight, "agent2")
	survivor.answerSubTask(t, inFlight, "output-of-n2")
	if got := survivor.sendsTo("agent3"); got != 1 {
		t.Errorf("step requests to agent3 = %d, want the run continued with 1", got)
	}
}

func TestCheckpointResume_RedeliveredRunContinuesWhenItsStoredCancelCannotBeRead(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	const taskID = "019e0000-0000-7000-8000-00000c0ca003"
	inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, taskID)
	if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: "four-steps", RequestedAt: time.Now()}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	logs := &syncBuffer{}
	survivor := checkpointAWEWithCancels(t, dbURL, cancelReadFailingStore{Store: cancels}, logs)
	var acks ackCounter
	survivor.deliver(t, taskID, &acks, true)

	assertSubTaskReattached(t, survivor, executionFor(survivor.w, taskID), inFlight, "agent2")
	if got := survivor.cancelledAnswers(t); got != 0 {
		t.Errorf("cancelled answers = %d, want none while the stored cancel cannot be read", got)
	}
	warned := slices.ContainsFunc(strings.Split(logs.String(), "\n"), func(line string) bool {
		return strings.Contains(line, "level=WARN") && strings.Contains(line, "could not check for a stored cancel") && strings.Contains(line, taskID)
	})
	if !warned {
		t.Errorf("no warning names the stored cancel that could not be read; logs:\n%s", logs.String())
	}
}

func TestCheckpointResume_StoredCancelLeavesARunAlreadyInItsExitHandlerToBeRestoredAndFinishIt(t *testing.T) {
	t.Parallel()
	cfg := func() *WorkflowConfig {
		return &WorkflowConfig{
			Name:      "cancel-exit-stored",
			Namespace: "test-ns",
			OnExit:    &ExitHandler{Always: "cleanup"},
			Nodes: []*NodeConfig{
				{ID: "a", Type: "agent", AgentName: "agentA"},
				{ID: "cleanup", Type: "agent", AgentName: "cleanupAgent"},
			},
		}
	}
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	services := func() *stubServices {
		return &stubServices{brk: &capturingBroker{}, features: checkpointFlag(), sessions: cancels}
	}
	first := startCheckpointAWEWith(t, cfg(), dbURL, services())
	const taskID = "019e0000-0000-7000-8000-00000c0ca004"
	var firstAcks, secondAcks ackCounter
	first.deliver(t, taskID, &firstAcks, false)
	_ = executionFor(first.w, taskID).Executor.Advance(t.Context(), &EventCancel{Reason: "user"})
	runningHandler := first.lastSubTaskTo(t, "cleanupAgent")
	first.kill()
	if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: "cancel-exit-stored", RequestedAt: time.Now()}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	if err := first.w.checkpointStore().RecordStepReply(t.Context(), "cancel-exit-stored", runningHandler, stepReplyPayload(t, runningHandler, "cleaned")); err != nil {
		t.Fatalf("record the exit handler's reply: %v", err)
	}

	second := startCheckpointAWEWith(t, cfg(), dbURL, services())
	second.deliver(t, taskID, &secondAcks, true)

	if got := second.sendsTo("cleanupAgent"); got != 0 {
		t.Errorf("exit handler that had already answered was dispatched %d times after the restore, want 0", got)
	}
	if cancelSentFor(second.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "cleanupAgent"), runningHandler) {
		t.Error("the stored cancel cancelled the exit handler of a run that was already cancelled")
	}
	if got := second.cancelledAnswers(t); got != 1 || secondAcks.acks() != 1 {
		t.Errorf("cancelled run whose handler answered while no AWE tracked it: answers=%d acks=%d, want 1 and 1", got, secondAcks.acks())
	}
}

func TestCheckpointResume_CancelStoredWhileTheRedeliveredRequestRestoresItsRunStillCancelsIt(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	cancels := session.NewMemoryStore()
	const taskID = "019e0000-0000-7000-8000-00000c0ca005"
	inFlight := killedWithItsSecondStepInFlight(t, dbURL, cancels, taskID)

	var survivor *checkpointAWE
	var requestAcks ackCounter
	restoresMeanwhile := cancelStoredDuring{Store: cancels, beforeItIsStored: func() {
		survivor.deliver(t, taskID, &requestAcks, true)
		if executionFor(survivor.w, taskID) == nil {
			t.Error("the redelivered request did not restore the run before the cancel was stored")
		}
	}}
	survivor = checkpointAWEWithCancels(t, dbURL, restoresMeanwhile, nil)

	survivor.handlesTheCancelOf(t, taskID)

	if got := survivor.cancelledAnswers(t); got != 1 {
		t.Fatalf("cancelled answers = %d, want the run restored during the cancel ended by it", got)
	}
	if !cancelSentFor(survivor.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "agent2"), inFlight) {
		t.Error("the step still running when the AWE died was not cancelled")
	}
	if got := len(messagesOn(survivor.brk.snapshot(), survivor.w.answerForwardTopic())); got != 0 {
		t.Errorf("a cancel applied on this AWE was passed on %d times, want 0", got)
	}
	if requestAcks.acks() != 1 {
		t.Errorf("redelivered request acks = %d, want 1", requestAcks.acks())
	}
}

func approvalHeldByADeadAWE(t *testing.T, taskID string) (a *WorkflowInstance, requestID, executionID string) {
	t.Helper()
	return approvalHeldByADeadAWEThatTookAnAnswerWithStatus(t, taskID, "answered")
}

func approvalHeldByADeadAWEThatTookAnAnswerWithStatus(t *testing.T, taskID, answerStatus string) (a *WorkflowInstance, requestID, executionID string) {
	t.Helper()
	a, _, requestID, executionID = approvalParkedUnderDefinitionV1(t, taskID)
	if res, err := a.runStore().AcceptAnswer(t.Context(), a.cfg.Name, requestID, claimStatusFor(answerStatus), `{}`); err != nil || res.Outcome != wfstore.AnswerTookOver {
		t.Fatalf("AcceptAnswer = %v, %v; want the run taken over", res.Outcome, err)
	}
	return a, requestID, executionID
}

func peerWithCancels(t *testing.T, a *WorkflowInstance, cancels session.Store) changedDefinitionPeer {
	t.Helper()
	c, rec, brk := newPeer(t, a)
	c.checkpointRepo = a.checkpointRepo
	c.definitionHash = a.definitionHash
	audit := &approvalAudit{}
	installAudit(t, &DAGExecutor{instance: c}, audit, true)
	c.svc = cancelStoreOverride{Services: c.svc, store: cancels}
	return changedDefinitionPeer{
		w: c, rec: rec, brk: brk, audit: audit,
		replies: subscribed(t, brk, requestAckReplyTo),
		status:  subscribed(t, brk, definitionChangeStatusTopic),
	}
}

func TestRun_AnswerRedeliveredForARunCancelledWhileItsAWEWasDeadCancelsTheRunAndRefusesTheApproval(t *testing.T) {
	t.Parallel()
	const taskID = "task-held-cancelled"
	a, requestID, executionID := approvalHeldByADeadAWE(t, taskID)
	cancels := session.NewMemoryStore()
	if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: a.cfg.Name, RequestedAt: time.Now()}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	c := peerWithCancels(t, a, cancels)
	afterC := subscribed(t, c.brk, a2a.AgentRequestTopic(c.w.cfg.Namespace, "afterAgent"))
	var acks, nacks ackCounter
	answer := approvalAnswerWithStatus(t, c.w, requestID, "answered", approvedData(), &acks, &nacks)
	answer.Redelivered = true
	c.w.handleWorkflowHILResponse(t.Context(), answer)
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateCancelled, `"termination_reason":"`+string(a2a.TerminationCancelled)+`"`)
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNotIndexed(t, c.w, executionID, taskID)
	if c.rec.calls() != 0 {
		t.Errorf("the gated tool ran %d times for a cancelled run", c.rec.calls())
	}
	ev := c.audit.only(t)
	if ev.ToolName != "gated_call" || ev.Success || ev.ApprovalRefusal != string(tool.RefusalRunEnded) {
		t.Errorf("audit event = %+v, want a refusal %q of tool gated_call", ev, tool.RefusalRunEnded)
	}
	requireNothingMoreOn(t, c.brk, afterC, "a step was dispatched for a cancelled run")
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the redelivered answer was not acknowledged once the run ended")
	if nacks.acks() != 0 {
		t.Errorf("the redelivered answer was returned to the queue %d times", nacks.acks())
	}
}

func TestRun_RefusalRedeliveredForARunCancelledWhileItsAWEWasDeadIsAuditedAsThePersonGaveIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		taskID string
		status string
		data   map[string]any
		want   tool.ApprovalRefusal
	}{
		{"a denial", "task-held-cancelled-denied", "answered", map[string]any{"approved": false}, tool.RefusalDenied},
		{"a dismissed request", "task-held-cancelled-dismissed", "cancelled", nil, tool.RefusalCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, requestID, executionID := approvalHeldByADeadAWEThatTookAnAnswerWithStatus(t, tc.taskID, tc.status)
			cancels := session.NewMemoryStore()
			if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: tc.taskID, AppName: a.cfg.Name, RequestedAt: time.Now()}); err != nil {
				t.Fatalf("store the cancel: %v", err)
			}

			c := peerWithCancels(t, a, cancels)
			var acks, nacks ackCounter
			answer := approvalAnswerWithStatus(t, c.w, requestID, tc.status, tc.data, &acks, &nacks)
			answer.Redelivered = true
			c.w.handleWorkflowHILResponse(t.Context(), answer)
			c.w.wg.Wait()

			requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateCancelled, `"termination_reason":"`+string(a2a.TerminationCancelled)+`"`)
			requireRunEndedAndReleased(t, c.w, executionID)
			if c.rec.calls() != 0 {
				t.Errorf("the gated tool ran %d times for a cancelled run", c.rec.calls())
			}
			ev := c.audit.only(t)
			if ev.ToolName != "gated_call" || ev.Success || ev.ApprovalRefusal != string(tc.want) {
				t.Errorf("audit event = %+v, want a refusal %q of tool gated_call", ev, tc.want)
			}
		})
	}
}

func TestRun_AnswerRedeliveredForARunWithNoStoredCancelStillRunsTheApprovedTool(t *testing.T) {
	t.Parallel()
	const taskID = "task-held-not-cancelled"
	a, requestID, _ := approvalHeldByADeadAWE(t, taskID)

	c := peerWithCancels(t, a, session.NewMemoryStore())
	afterC := subscribed(t, c.brk, a2a.AgentRequestTopic(c.w.cfg.Namespace, "afterAgent"))
	var acks, nacks ackCounter
	answer := approvalAnswerWithStatus(t, c.w, requestID, "answered", approvedData(), &acks, &nacks)
	answer.Redelivered = true
	c.w.handleWorkflowHILResponse(t.Context(), answer)
	c.w.wg.Wait()

	if next := receiveWithin(t, c.brk, afterC, finalResponseWait); next == nil || !strings.Contains(string(next.Payload), `"message/send"`) {
		t.Fatal("the run was not continued to the step after the approval")
	}
	if c.rec.calls() != 1 {
		t.Errorf("the approved tool ran %d times, want 1", c.rec.calls())
	}
}

func TestRun_DeadlineRedeliveredForARunCancelledWhileItsAWEWasDeadStillEndsItAsTimedOut(t *testing.T) {
	t.Parallel()
	a, _ := newHILWorkflow(t, gatedCallNode(), afterNode())
	a.checkpointRepo = wfstore.NewRunRepo(a.pausedDB)
	a.definitionHash = "definition-v1"
	const taskID = "task-deadline-cancelled"
	_, executionID := parkedTaskFor(t, a, taskID, statusReportingProps())
	var firstAcks, firstNacks ackCounter
	held := deadlineDelivery(a, executionID, &firstAcks, &firstNacks)
	if _, took, err := a.runStore().TakeOverParked(t.Context(), a.cfg.Name, executionID, deadlineHolder(executionID, string(held.Payload))); err != nil || !took {
		t.Fatalf("TakeOverParked = %v, %v; want the deadline holding the run", took, err)
	}
	cancels := session.NewMemoryStore()
	if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: a.cfg.Name, RequestedAt: time.Now()}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	c := peerWithCancels(t, a, cancels)
	var acks, nacks ackCounter
	redelivered := deadlineDelivery(c.w, executionID, &acks, &nacks)
	redelivered.Redelivered = true
	c.w.handleDeadline(t.Context(), redelivered)
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateCancelled, `"termination_reason":"`+string(a2a.TerminationWorkflowTimeout)+`"`)
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the redelivered deadline was not acknowledged once the run ended")
	if nacks.acks() != 0 {
		t.Errorf("the redelivered deadline was returned to the queue %d times", nacks.acks())
	}
}

func TestRun_WakeRedeliveredForARunCancelledWhileItsAWEWasDeadCancelsTheRunInsteadOfWakingIt(t *testing.T) {
	t.Parallel()
	a, _ := newHILWorkflow(t, gatedCallNode(), afterNode())
	a.checkpointRepo = wfstore.NewRunRepo(a.pausedDB)
	a.definitionHash = "definition-v1"
	const taskID = "task-wake-cancelled"
	const wakeMessageID = "wake-held-by-the-dead-awe"
	_, executionID := parkedTaskFor(t, a, taskID, statusReportingProps())
	if _, took, err := a.runStore().TakeOverParked(t.Context(), a.cfg.Name, executionID, wakeHolder(executionID, wakeMessageID)); err != nil || !took {
		t.Fatalf("TakeOverParked = %v, %v; want the wake holding the run", took, err)
	}
	cancels := session.NewMemoryStore()
	if err := cancels.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: a.cfg.Name, RequestedAt: time.Now()}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	c := peerWithCancels(t, a, cancels)
	afterC := subscribed(t, c.brk, a2a.AgentRequestTopic(c.w.cfg.Namespace, "afterAgent"))
	acks := deliverWakeMessage(t, c.w, executionID, wakeMessageID, true)

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateCancelled, `"termination_reason":"`+string(a2a.TerminationCancelled)+`"`)
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNothingMoreOn(t, c.brk, afterC, "a step was dispatched for a cancelled run")
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the redelivered wake was not acknowledged once the run ended")
}
