// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const (
	finalResponseWait           = 10 * time.Second
	definitionChangeStatusTopic = "test-ns/status/definition-change"
)

func redeployedHILNodes() []*NodeConfig {
	nodes := hilInstanceNodes()
	nodes[1] = &NodeConfig{ID: "summarise", Type: "agent", AgentName: "summariser", DependsOn: []string{"approve"}}
	return nodes
}

func redeployedHILNodesWithCleanup() []*NodeConfig {
	return append(redeployedHILNodes(), &NodeConfig{ID: "cleanup", Type: "agent", AgentName: "cleaner"})
}

func statusReportingProps() a2a.UserProperties {
	props := callerProps()
	props.A2AStatusTopic = definitionChangeStatusTopic
	return props
}

func connectedDevBroker(t *testing.T) broker.Broker {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
	return brk
}

func answerDelivery(t *testing.T, w *WorkflowInstance, requestID string, acks, nacks *ackCounter) *broker.Message {
	t.Helper()
	return broker.NewDeliveredMessage("a-"+requestID, a2a.NotifyResponseTopic(w.cfg.Namespace, w.cfg.Name, requestID),
		answerPayload(t, requestID), func() { acks.n.Add(1) }, func() { nacks.n.Add(1) })
}

func approvalAnswerWithStatus(t *testing.T, w *WorkflowInstance, requestID, status string, data map[string]any, acks, nacks *ackCounter) *broker.Message {
	t.Helper()
	payload, err := json.Marshal(a2a.UserInputResponseData{
		Type: string(a2a.SignalUserInputResponse), RequestID: requestID, Status: status, Data: data,
	})
	if err != nil {
		t.Fatalf("marshal answer: %v", err)
	}
	return broker.NewDeliveredMessage("a-"+requestID, a2a.NotifyResponseTopic(w.cfg.Namespace, w.cfg.Name, requestID),
		payload, func() { acks.n.Add(1) }, func() { nacks.n.Add(1) })
}

func approvedData() map[string]any { return map[string]any{"approved": true} }

func approvalParkedUnderDefinitionV1(t *testing.T, taskID string) (a *WorkflowInstance, rec *approvalArgTool, requestID, executionID string) {
	t.Helper()
	a, rec = newHILWorkflow(t, gatedCallNode(), afterNode())
	a.checkpointRepo = wfstore.NewRunRepo(a.pausedDB)
	a.definitionHash = "definition-v1"
	requestID, executionID = parkedTaskFor(t, a, taskID, statusReportingProps())
	return a, rec, requestID, executionID
}

type changedDefinitionPeer struct {
	w       *WorkflowInstance
	rec     *approvalArgTool
	brk     broker.Broker
	audit   *approvalAudit
	replies broker.Queue
	status  broker.Queue
}

func peerUnderDefinitionV2(t *testing.T, a *WorkflowInstance) changedDefinitionPeer {
	t.Helper()
	c, rec, brk := newPeer(t, a)
	c.checkpointRepo = a.checkpointRepo
	c.definitionHash = "definition-v2"
	audit := &approvalAudit{}
	installAudit(t, &DAGExecutor{instance: c}, audit, true)
	return changedDefinitionPeer{
		w: c, rec: rec, brk: brk, audit: audit,
		replies: subscribed(t, brk, requestAckReplyTo),
		status:  subscribed(t, brk, definitionChangeStatusTopic),
	}
}

func deadlineDelivery(w *WorkflowInstance, executionID string, acks, nacks *ackCounter) *broker.Message {
	return broker.NewDeliveredMessage("d-"+executionID, a2a.WorkflowDeadlineTopic(w.cfg.Namespace, w.cfg.Name, executionID),
		[]byte("d1"), func() { acks.n.Add(1) }, func() { nacks.n.Add(1) })
}

func receiveWithin(t *testing.T, brk broker.Broker, q broker.Queue, wait time.Duration) *broker.Message {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), wait)
	defer cancel()
	msg, err := brk.Receive(ctx, q)
	if err != nil {
		return nil
	}
	return msg
}

func requireFinalResponse(t *testing.T, brk broker.Broker, q broker.Queue, wantState a2a.TaskState, wantText string) {
	t.Helper()
	final := receiveWithin(t, brk, q, finalResponseWait)
	if final == nil {
		t.Fatal("the run sent no final response")
	}
	var resp struct {
		Result *a2a.Task `json:"result"`
	}
	if err := json.Unmarshal(final.Payload, &resp); err != nil || resp.Result == nil {
		t.Fatalf("not a final task response: %s", final.Payload)
	}
	if resp.Result.Status.State != wantState || !strings.Contains(string(final.Payload), wantText) {
		t.Errorf("final response = %s, want state %s with %q", final.Payload, wantState, wantText)
	}
}

func requireNothingMoreOn(t *testing.T, brk broker.Broker, q broker.Queue, what string) {
	t.Helper()
	if msg := pendingOn(t, brk, q); msg != nil {
		t.Errorf("%s: %s", what, msg.Payload)
	}
}

func requireRunEndedAndReleased(t *testing.T, w *WorkflowInstance, executionID string) {
	t.Helper()
	waitForCondition(t, 5*time.Second, runStatusIs(w, executionID, "ended"), "the run is not ended")
	if run := runRowOf(t, w, executionID); run.HeldBy != "" {
		t.Errorf("the ended run is still held by %q", run.HeldBy)
	}
}

func requireNotIndexed(t *testing.T, w *WorkflowInstance, executionID, taskID string) {
	t.Helper()
	w.executionsMu.Lock()
	defer w.executionsMu.Unlock()
	if w.executionsByID[executionID] != nil || w.executions[taskID] != nil {
		t.Errorf("the ended run is still indexed on the instance that ended it")
	}
	for subTaskID, owner := range w.subTaskIndex {
		if owner == taskID {
			t.Errorf("sub-task %s of the ended run still routes to it", subTaskID)
		}
	}
}

func toolSignalsQueuedOn(t *testing.T, brk broker.Broker, q broker.Queue) []toolSignal {
	t.Helper()
	var signals []toolSignal
	for msg := pendingOn(t, brk, q); msg != nil; msg = pendingOn(t, brk, q) {
		signals = append(signals, toolSignalsIn(t, msg.Payload)...)
	}
	return signals
}

func TestRun_EventForARunParkedUnderOneDefinitionAndTakenOverUnderAnotherFailsTheRunOrOnACancelCancelsItWithoutDispatchingAStepOfEitherDefinition(t *testing.T) {
	t.Parallel()
	type delivery struct {
		name      string
		deliver   func(t *testing.T, w *WorkflowInstance, acks, nacks *ackCounter)
		wantState a2a.TaskState
		wantText  string
	}
	deliveries := []delivery{
		{"is failed by an answer to its question", func(t *testing.T, w *WorkflowInstance, acks, nacks *ackCounter) {
			w.handleWorkflowHILResponse(t.Context(), answerDelivery(t, w, "req-redeployed", acks, nacks))
		}, a2a.TaskStateFailed, workflowDefinitionChangedMsg},
		{"is failed by its deadline", func(t *testing.T, w *WorkflowInstance, acks, nacks *ackCounter) {
			w.handleDeadline(t.Context(), deadlineDelivery(w, "exec-redeployed", acks, nacks))
		}, a2a.TaskStateFailed, workflowDefinitionChangedMsg},
		{"is still cancelled by a cancel", func(t *testing.T, w *WorkflowInstance, acks, nacks *ackCounter) {
			req, msg := cancelDelivery("task-redeployed", acks, nacks)
			w.handleCancelRequest(t.Context(), req, msg)
		}, a2a.TaskStateCancelled, "was cancelled"},
	}
	for _, direction := range []struct {
		name          string
		parked, taken func() []*NodeConfig
	}{
		{"a run parked before the redeploy", hilInstanceNodes, redeployedHILNodes},
		{"a run parked after the redeploy and taken over by the previous deployment", redeployedHILNodes, hilInstanceNodes},
	} {
		for _, tc := range deliveries {
			t.Run(direction.name+" "+tc.name, func(t *testing.T) {
				t.Parallel()
				brk := connectedDevBroker(t)
				dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")

				parking := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{nodes: direction.parked()})
				pausedRunOn(t, parking, "exec-redeployed", "task-redeployed", "req-redeployed")
				if err := parking.Stop(t.Context()); err != nil {
					t.Fatalf("stop the parking deployment: %v", err)
				}

				audit := &approvalAudit{}
				taking := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{nodes: direction.taken(), audit: audit})
				if taking.definitionHash == parking.definitionHash {
					t.Fatal("the two deployments share a definition hash")
				}
				reply := subscribed(t, brk, requestAckReplyTo)
				next := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "nextAgent"))
				summariser := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "summariser"))

				var acks, nacks ackCounter
				tc.deliver(t, taking, &acks, &nacks)

				requireFinalResponse(t, brk, reply, tc.wantState, tc.wantText)
				requireRunEndedAndReleased(t, taking, "exec-redeployed")
				waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 },
					"the delivered message was not acknowledged once the run ended")
				if nacks.acks() != 0 {
					t.Errorf("the delivered message was returned to the queue %d times", nacks.acks())
				}
				if events := audit.all(); len(events) != 0 {
					t.Errorf("a run paused on a question was audited as a tool approval: %+v", events)
				}
				requireNothingMoreOn(t, brk, reply, "the run answered its caller twice")
				requireNothingMoreOn(t, brk, next, "the previous definition's next step was dispatched")
				requireNothingMoreOn(t, brk, summariser, "the new definition's step was dispatched with the old run's state")
			})
		}
	}
}

func TestRun_AnswerToAQuestionDiscardedWithARunWhoseRedeployTurnedTheQuestionStepIntoAToolPublishesNoToolCall(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")

	parking := startedHILInstance(t, brk, dbURL)
	pausedRunFor(t, parking, statusReportingProps(), "exec-question-to-tool", "task-question-to-tool", "req-question-to-tool")
	if err := parking.Stop(t.Context()); err != nil {
		t.Fatalf("stop the parking deployment: %v", err)
	}

	nodes := hilInstanceNodes()
	nodes[0] = &NodeConfig{ID: "approve", Type: "tool", ToolName: "lookup"}
	audit := &approvalAudit{}
	taking := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{nodes: nodes, audit: audit})
	if taking.definitionHash == parking.definitionHash {
		t.Fatal("the two deployments share a definition hash")
	}
	reply := subscribed(t, brk, requestAckReplyTo)
	status := subscribed(t, brk, definitionChangeStatusTopic)

	var acks, nacks ackCounter
	taking.handleWorkflowHILResponse(t.Context(), answerDelivery(t, taking, "req-question-to-tool", &acks, &nacks))

	requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
	requireRunEndedAndReleased(t, taking, "exec-question-to-tool")
	if signals := toolSignalsQueuedOn(t, brk, status); len(signals) != 0 {
		t.Errorf("a pause that recorded no tool call published tool signals for the redeployed tool step: %+v", signals)
	}
	if events := audit.all(); len(events) != 0 {
		t.Errorf("a run paused on a question was audited as a tool approval: %+v", events)
	}
}

func TestRun_AnswerForARunParkedBeforeARedeployThatAddedAnExitHandlerEndsTheRunWithoutRunningTheHandler(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")

	previous := startedHILInstance(t, brk, dbURL)
	pausedRunOn(t, previous, "exec-exit-added", "task-exit-added", "req-exit-added")
	if err := previous.Stop(t.Context()); err != nil {
		t.Fatalf("stop the previous deployment: %v", err)
	}

	redeployed := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{
		nodes: redeployedHILNodesWithCleanup(), onExit: &ExitHandler{Always: "cleanup"},
	})
	if redeployed.definitionHash == previous.definitionHash {
		t.Fatal("the two deployments share a definition hash")
	}
	reply := subscribed(t, brk, requestAckReplyTo)
	cleaner := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "cleaner"))
	summariser := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "summariser"))

	var acks, nacks ackCounter
	redeployed.handleWorkflowHILResponse(t.Context(), answerDelivery(t, redeployed, "req-exit-added", &acks, &nacks))

	requireFinalResponse(t, brk, reply, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
	requireRunEndedAndReleased(t, redeployed, "exec-exit-added")
	requireNotIndexed(t, redeployed, "exec-exit-added", "task-exit-added")
	requireNothingMoreOn(t, brk, cleaner, "the redeployed definition's exit handler ran for the old run")
	requireNothingMoreOn(t, brk, summariser, "the redeployed definition's step was dispatched with the old run's state")
	requireNothingMoreOn(t, brk, reply, "the run answered its caller twice")
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the answer was not acknowledged once the run ended")
}

func TestRun_AnswerForARunStoredWithoutADefinitionHashIsContinuedUnderTheRedeployedDefinition(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")

	previous := startedHILInstance(t, brk, dbURL)
	pausedRunOn(t, previous, "exec-unhashed", "task-unhashed", "req-unhashed")
	if err := previous.Stop(t.Context()); err != nil {
		t.Fatalf("stop the previous deployment: %v", err)
	}

	redeployed := startedHILInstanceFrom(t, brk, dbURL, hilInstanceSetup{nodes: redeployedHILNodes()})
	if _, err := redeployed.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_checkpoint SET definition_hash = '' WHERE execution_id = ?`, "exec-unhashed"); err != nil {
		t.Fatalf("clear the stored definition hash: %v", err)
	}
	reply := subscribed(t, brk, requestAckReplyTo)
	summariser := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "summariser"))

	var acks ackCounter
	redeployed.handleWorkflowHILResponse(t.Context(), answerFromQueue(redeployed, "req-unhashed", true, &acks, false))

	if receiveWithin(t, brk, summariser, finalResponseWait) == nil {
		t.Fatal("the redeployed definition's next step was not dispatched for a run stored without a definition hash")
	}
	requireNothingMoreOn(t, brk, reply, "a run stored without a definition hash was ended")
}

func TestRun_ApprovalNotYetAppliedWhenTheAWEHoldingItDiedIsAuditedAndSettledAsRefusedWhenItsRunIsEndedForAChangedDefinition(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		taskID  string
		data    map[string]any
		refusal tool.ApprovalRefusal
	}{
		{"an approval ends with the run", "task-held-redefined", approvedData(), tool.RefusalRunEnded},
		{"a denial stays denied", "task-held-redefined-denied", map[string]any{"approved": false}, tool.RefusalDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			taskID := tc.taskID
			a, _, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)
			if res, err := a.runStore().AcceptAnswer(t.Context(), a.cfg.Name, requestID, "resumed", `{}`); err != nil || res.Outcome != wfstore.AnswerTookOver {
				t.Fatalf("AcceptAnswer = %v, %v; want the run taken over", res.Outcome, err)
			}
			if run := runRowOf(t, a, executionID); !slices.Contains(mustOpenPauses(t, run), requestID) {
				t.Fatalf("open pauses of the held run = %s, want the answer not yet applied", run.OpenPauses)
			}

			c := peerUnderDefinitionV2(t, a)
			afterC := subscribed(t, c.brk, a2a.AgentRequestTopic(c.w.cfg.Namespace, "afterAgent"))
			var acks, nacks ackCounter
			answer := approvalAnswerWithStatus(t, c.w, requestID, "answered", tc.data, &acks, &nacks)
			answer.Redelivered = true
			c.w.handleWorkflowHILResponse(t.Context(), answer)
			c.w.wg.Wait()

			requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
			requireRunEndedAndReleased(t, c.w, executionID)
			requireNotIndexed(t, c.w, executionID, taskID)
			if c.rec.calls() != 0 {
				t.Errorf("the gated tool ran %d times for a run of a changed definition", c.rec.calls())
			}
			ev := c.audit.only(t)
			if ev.ToolName != "gated_call" || ev.Success || ev.ApprovalRefusal != string(tc.refusal) || ev.UserID != "alice" {
				t.Errorf("audit event = %+v, want a refusal %q of tool gated_call for alice", ev, tc.refusal)
			}
			start, result := onePair(t, toolSignalsQueuedOn(t, c.brk, c.status))
			assertToolNodeMetadata(t, start, "call_gated")
			assertHILRefusal(t, result, tool.HILRefusalErrorCode(tc.refusal))
			requireNothingMoreOn(t, c.brk, afterC, "a step was dispatched for a run of a changed definition")
			requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
			waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the redelivered answer was not acknowledged once the run ended")
			if nacks.acks() != 0 {
				t.Errorf("the redelivered answer was returned to the queue %d times", nacks.acks())
			}
		})
	}
}

func TestRun_ApprovalAlreadyAppliedWhenTheAWEHoldingItDiedIsNeitherAuditedNorSettledAgainWhenItsRunIsEndedForAChangedDefinition(t *testing.T) {
	t.Parallel()
	const taskID = "task-applied-redefined"
	a, _, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)

	b, recB, brkB := newPeer(t, a)
	b.checkpointRepo = a.checkpointRepo
	b.definitionHash = "definition-v1"
	afterB := subscribed(t, brkB, a2a.AgentRequestTopic(b.cfg.Namespace, "afterAgent"))
	var bAcks ackCounter
	b.handleWorkflowHILResponse(t.Context(), answerFromQueue(b, requestID, true, &bAcks, false))
	b.wg.Wait()
	afterRequest := receiveWithin(t, brkB, afterB, finalResponseWait)
	if !recB.executed() || afterRequest == nil {
		t.Fatalf("first AWE: tool ran=%v, want the run continued to the step after the approval", recB.executed())
	}
	runningAfter := requestIDOf(t, afterRequest)
	if run := runRowOf(t, b, executionID); run.HeldBy != requestID || slices.Contains(mustOpenPauses(t, run), requestID) {
		t.Fatalf("run after the approved step = held by %q with open pauses %s, want held by the answer and the pause applied", run.HeldBy, run.OpenPauses)
	}

	c := peerUnderDefinitionV2(t, a)
	afterC := subscribed(t, c.brk, a2a.AgentRequestTopic(c.w.cfg.Namespace, "afterAgent"))
	var cAcks ackCounter
	c.w.handleWorkflowHILResponse(t.Context(), answerFromQueue(c.w, requestID, true, &cAcks, true))
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNotIndexed(t, c.w, executionID, taskID)
	if c.rec.executed() {
		t.Error("the approved tool ran again on the AWE that ended the run")
	}
	if events := c.audit.all(); len(events) != 0 {
		t.Errorf("an approval the dead AWE already applied was audited again: %+v", events)
	}
	if signals := toolSignalsQueuedOn(t, c.brk, c.status); len(signals) != 0 {
		t.Errorf("a tool call the dead AWE already ran was settled again: %+v", signals)
	}
	if cancel := receiveWithin(t, c.brk, afterC, finalResponseWait); cancel == nil || !strings.Contains(string(cancel.Payload), "tasks/cancel") || requestIDOf(t, cancel) != runningAfter {
		t.Error("the step still running when the AWE died was not cancelled once its run ended")
	}
	requireNothingMoreOn(t, c.brk, afterC, "a step was dispatched for a run of a changed definition")
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	waitForCondition(t, 5*time.Second, func() bool { return cAcks.acks() == 1 }, "the redelivered answer was not acknowledged once the run ended")
}

func TestRun_EventRetakenWhileItsExitHandlerRanUnderAChangedDefinitionStillEndsThroughItsExitChain(t *testing.T) {
	t.Parallel()
	for _, replyRecorded := range []bool{false, true} {
		name := "the exit handler still running"
		if replyRecorded {
			name = "the exit handler's reply recorded while no AWE tracked it"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cleanup := &NodeConfig{ID: "cleanup", Type: "agent", AgentName: "cleanupAgent"}
			a, _ := newHILWorkflow(t, gatedCallNode(), cleanup)
			a.cfg.OnExit = &ExitHandler{Always: "cleanup"}
			a.dag.InnerNodes["cleanup"] = true
			a.checkpointRepo = wfstore.NewRunRepo(a.pausedDB)
			a.definitionHash = "definition-v1"
			const taskID = "task-exit-redefined"
			_, executionID := parkedTask(t, a, taskID)

			b, _, _ := newPeer(t, a)
			b.checkpointRepo = a.checkpointRepo
			b.definitionHash = "definition-v1"
			var bAcks, bNacks ackCounter
			b.handleDeadline(t.Context(), deadlineDelivery(b, executionID, &bAcks, &bNacks))
			b.wg.Wait()
			exec := b.residentByID(executionID)
			if exec == nil {
				t.Fatal("the deadline did not take the parked run over")
			}
			exec.Executor.mu.Lock()
			inExit := exec.State.InExitHandler
			exec.Executor.mu.Unlock()
			if !inExit {
				t.Fatal("the exit handler is not in flight on the AWE that took the deadline")
			}
			deadHandler := subTaskOf(t, exec, "cleanup")

			c, _, brkC := newPeer(t, a)
			c.checkpointRepo = a.checkpointRepo
			c.definitionHash = "definition-v2"
			replies := subscribed(t, brkC, requestAckReplyTo)
			cleanupRequests := subscribed(t, brkC, a2a.AgentRequestTopic("test-ns", "cleanupAgent"))
			if replyRecorded {
				if err := a.checkpointRepo.RecordStepReply(t.Context(), a.cfg.Name, deadHandler, stepReplyPayload(t, deadHandler, "cleaned")); err != nil {
					t.Fatalf("record the exit handler's reply: %v", err)
				}
			}
			var cAcks, cNacks ackCounter
			redelivered := deadlineDelivery(c, executionID, &cAcks, &cNacks)
			redelivered.Redelivered = true
			c.handleDeadline(t.Context(), redelivered)
			c.wg.Wait()
			if !replyRecorded {
				if c.residentByID(executionID) == nil {
					t.Fatal("the redelivered deadline did not continue the run")
				}
				deliverSubTaskResult(t, c, deadHandler, a2a.TaskStateCompleted)
				c.wg.Wait()
			}

			requireFinalResponse(t, brkC, replies, a2a.TaskStateCancelled,
				`"termination_reason":"`+string(a2a.TerminationWorkflowTimeout)+`"`)
			requireNothingMoreOn(t, brkC, replies, "the run answered its caller twice")
			waitForCondition(t, 5*time.Second, func() bool { return cAcks.acks() == 1 },
				"the redelivered deadline was not acknowledged once the run ended")
			requireRunEndedAndReleased(t, c, executionID)
			requireNothingMoreOn(t, brkC, cleanupRequests, "the restored run dispatched the exit handler again")
		})
	}
}

func TestRun_ApprovalAnswerDiscardedWithARunOfAChangedDefinitionIsAuditedAndItsToolCallSettledAsRefusedWithTheAnswersOutcome(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		status  string
		data    map[string]any
		refusal tool.ApprovalRefusal
	}{
		{"an approval", "answered", approvedData(), tool.RefusalRunEnded},
		{"a denial", "answered", map[string]any{"approved": false}, tool.RefusalDenied},
		{"a cancel of the approval", "cancelled", nil, tool.RefusalCancelled},
		{"a timeout of the approval", pauseTimedOut, approvedData(), tool.RefusalTimedOut},
		{"an answer without a readable approved flag", "answered", map[string]any{"approved": "yes"}, tool.RefusalUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const taskID = "task-approval-redefined"
			a, rec, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)
			c := peerUnderDefinitionV2(t, a)

			var acks, nacks ackCounter
			c.w.handleWorkflowHILResponse(t.Context(), approvalAnswerWithStatus(t, c.w, requestID, tc.status, tc.data, &acks, &nacks))
			c.w.wg.Wait()

			requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
			requireRunEndedAndReleased(t, c.w, executionID)
			requireNotIndexed(t, c.w, executionID, taskID)
			if rec.executed() || c.rec.executed() {
				t.Error("the approved tool ran although its run was ended for a changed definition")
			}
			ev := c.audit.only(t)
			if ev.ToolName != "gated_call" || ev.Success || ev.ApprovalRefusal != string(tc.refusal) || ev.UserID != "alice" {
				t.Errorf("audit event = %+v, want a refusal %q of tool gated_call for alice", ev, tc.refusal)
			}
			start, result := onePair(t, toolSignalsQueuedOn(t, c.brk, c.status))
			assertToolNodeMetadata(t, start, "call_gated")
			assertHILRefusal(t, result, tool.HILRefusalErrorCode(tc.refusal))
			waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the answer was not acknowledged once the run ended")
			if nacks.acks() != 0 {
				t.Errorf("the answer was returned to the queue %d times", nacks.acks())
			}
		})
	}
}

func TestRun_ApprovalWhosePauseRoutingCannotBeReadIsNeitherAuditedNorSettledWhenItsRunIsEndedForAChangedDefinition(t *testing.T) {
	t.Parallel()
	const taskID = "task-approval-unreadable-routing"
	a, rec, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)
	if _, err := a.pausedDB.ExecContext(t.Context(),
		`UPDATE workflow_paused SET routing = '{"kind":"approval","tool_node_id":"call_gated","tool_name":"gated_call","item_index":"x"}' WHERE request_id = ?`, requestID); err != nil {
		t.Fatalf("corrupt the pause routing: %v", err)
	}
	c := peerUnderDefinitionV2(t, a)

	var acks, nacks ackCounter
	c.w.handleWorkflowHILResponse(t.Context(), approvalAnswerWithStatus(t, c.w, requestID, "answered", approvedData(), &acks, &nacks))
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNotIndexed(t, c.w, executionID, taskID)
	if rec.executed() || c.rec.executed() {
		t.Error("the approved tool ran although its run was ended for a changed definition")
	}
	if events := c.audit.all(); len(events) != 0 {
		t.Errorf("audit events = %+v, want none for a pause whose routing cannot be read", events)
	}
	if signals := toolSignalsQueuedOn(t, c.brk, c.status); len(signals) != 0 {
		t.Errorf("tool signals = %+v, want none for a pause whose routing cannot be read", signals)
	}
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the answer was not acknowledged once the run ended")
}

func TestRun_ApprovalWhosePauseRowIsGoneWhenItsRunIsEndedForAChangedDefinitionIsNeitherAuditedNorSettledAndTheRunStillFails(t *testing.T) {
	t.Parallel()
	const taskID = "task-approval-pause-gone"
	a, rec, requestID, executionID := approvalParkedUnderDefinitionV1(t, taskID)
	c := peerUnderDefinitionV2(t, a)
	c.w.resumeClaimHook = func() {
		if _, err := a.pausedDB.ExecContext(context.Background(), `DELETE FROM workflow_paused WHERE request_id = ?`, requestID); err != nil {
			t.Errorf("delete the pause row: %v", err)
		}
	}

	var acks, nacks ackCounter
	c.w.handleWorkflowHILResponse(t.Context(), approvalAnswerWithStatus(t, c.w, requestID, "answered", approvedData(), &acks, &nacks))
	c.w.wg.Wait()

	requireFinalResponse(t, c.brk, c.replies, a2a.TaskStateFailed, workflowDefinitionChangedMsg)
	requireNothingMoreOn(t, c.brk, c.replies, "the run answered its caller twice")
	requireRunEndedAndReleased(t, c.w, executionID)
	requireNotIndexed(t, c.w, executionID, taskID)
	if rec.executed() || c.rec.executed() {
		t.Error("the approved tool ran although its run was ended for a changed definition")
	}
	if events := c.audit.all(); len(events) != 0 {
		t.Errorf("audit events = %+v, want none for a pause whose row is gone", events)
	}
	if signals := toolSignalsQueuedOn(t, c.brk, c.status); len(signals) != 0 {
		t.Errorf("tool signals = %+v, want none for a pause whose row is gone", signals)
	}
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the answer was not acknowledged once the run ended")
	if acks.acks() != 1 || nacks.acks() != 0 {
		t.Errorf("the answer was acknowledged %d times and returned to the queue %d times, want one acknowledgement", acks.acks(), nacks.acks())
	}
}

func TestRefusalOfDiscardedAnswer_UsesThePersonsAnswerForAnApprovalAndTheClaimOtherwise(t *testing.T) {
	t.Parallel()
	approval := persistedRouting{Kind: PauseKindApproval, ToolNodeID: "call_gated", ToolName: "gated_call"}
	answer := func(status string, data map[string]any) *a2a.UserInputResponseData {
		return &a2a.UserInputResponseData{Type: string(a2a.SignalUserInputResponse), RequestID: "req-1", Status: status, Data: data}
	}
	for _, tc := range []struct {
		name    string
		routing persistedRouting
		claim   string
		answer  *a2a.UserInputResponseData
		want    tool.ApprovalRefusal
	}{
		{"an approved approval ends with the run", approval, pauseResumed, answer("answered", approvedData()), tool.RefusalRunEnded},
		{"a denied approval stays denied", approval, pauseResumed, answer("answered", map[string]any{"approved": false}), tool.RefusalDenied},
		{"a cancelled approval stays cancelled", approval, pauseResumed, answer("cancelled", nil), tool.RefusalCancelled},
		{"a cancelled approval that carries an approved flag stays cancelled", approval, pauseResumed, answer("cancelled", approvedData()), tool.RefusalCancelled},
		{"a timed out approval stays timed out", approval, pauseTimedOut, answer(pauseTimedOut, approvedData()), tool.RefusalTimedOut},
		{"an approval answered with a flag that is not a bool is unreadable", approval, pauseResumed, answer("answered", map[string]any{"approved": "yes"}), tool.RefusalUnreadable},
		{"an approval answered without a flag is unreadable", approval, pauseResumed, answer("answered", nil), tool.RefusalUnreadable},
		{"an answered question ends with the run", persistedRouting{NodeID: "ask"}, pauseResumed, answer("answered", map[string]any{"approved": false}), tool.RefusalRunEnded},
		{"a signal ends with the run", persistedRouting{Kind: PauseKindSignal}, pauseResumed, answer("answered", map[string]any{"approved": false}), tool.RefusalRunEnded},
		{"a timed out question keeps its claim", persistedRouting{NodeID: "ask"}, pauseTimedOut, answer("answered", map[string]any{"approved": false}), tool.RefusalTimedOut},
		{"an approval without an answer and a timed out claim is timed out", approval, pauseTimedOut, nil, tool.RefusalTimedOut},
		{"an approval without an answer and a resumed claim ends with the run", approval, pauseResumed, nil, tool.RefusalRunEnded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := refusalOfDiscardedAnswer(tc.routing, tc.claim, tc.answer); got != tc.want {
				t.Errorf("refusalOfDiscardedAnswer = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDurableWait_AWakeForARunOfATimerDefinitionThatChangedAroundTheTimerFailsTheRun(t *testing.T) {
	t.Parallel()
	dbURL := sharedStoreURL(t)
	const taskID = "task-timer-redeployed"
	executionID := parkedDueTimerRun(t, dbURL, taskID)
	redeployed := timerDefinition()
	redeployed.Nodes = append(redeployed.Nodes, &NodeConfig{
		ID: "after-cool", Type: "agent", AgentName: "afterCoolAgent", DependsOn: []string{timerNode().ID},
	})
	b := startCheckpointAWEWith(t, redeployed, dbURL, durableWaitServices(features.KeyWorkflowDurableWaits, hilPauseResumeFlag))
	if b.w.definitionHash == runRowOf(t, b.w, executionID).DefinitionHash {
		t.Fatal("the redeployed workflow kept the stored definition hash")
	}
	if _, ok := b.w.dag.Nodes[timerNode().ID]; !ok {
		t.Fatal("the redeployed workflow dropped the timer node")
	}

	var acks ackCounter
	deliverWakeThroughTheQueue(b.w, executionID, &acks)

	waitFor(t, "the run to end", func() bool { return runRowOf(t, b.w, executionID).Status == wfstore.RunEnded })
	final := finalTaskOn(t, b.brk.snapshot(), checkpointReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateFailed {
		t.Fatalf("final response = %+v, want a failed task", final)
	}
	if payload, _ := json.Marshal(final); !strings.Contains(string(payload), workflowDefinitionChangedMsg) {
		t.Errorf("final response = %s, want it to say %q", payload, workflowDefinitionChangedMsg)
	}
	if dispatched := messagesOn(b.brk.snapshot(), a2a.AgentRequestTopic("test-ns", "afterCoolAgent")); len(dispatched) != 0 {
		t.Errorf("the redeployed definition's step after the timer was dispatched %d times", len(dispatched))
	}
	if run := runRowOf(t, b.w, executionID); run.HeldBy != "" {
		t.Errorf("the ended run is still held by %q", run.HeldBy)
	}
	waitForCondition(t, 5*time.Second, func() bool { return acks.acks() == 1 }, "the wake was not acknowledged once the run ended")
	waitFor(t, "the wake handler to return", func() bool { return b.w.requestsInProcess.Load() == 0 })
	if acks.acks() != 1 {
		t.Errorf("wake acknowledged %d times, want 1", acks.acks())
	}
	requireNotIndexed(t, b.w, executionID, taskID)
}

func TestRun_AnswerForARunParkedUnderTheSameDefinitionStillContinuesIt(t *testing.T) {
	t.Parallel()
	brk := connectedDevBroker(t)
	dbURL := "sqlite:///" + filepath.Join(t.TempDir(), "wf.db")

	previous := startedHILInstance(t, brk, dbURL)
	pausedRunOn(t, previous, "exec-same", "task-same", "req-same")
	if err := previous.Stop(t.Context()); err != nil {
		t.Fatalf("stop the previous deployment: %v", err)
	}
	restarted := startedHILInstance(t, brk, dbURL)
	if restarted.definitionHash == "" || restarted.definitionHash != previous.definitionHash {
		t.Fatalf("definition hashes = %q and %q, want the same non-empty hash for the same definition", previous.definitionHash, restarted.definitionHash)
	}
	next := subscribed(t, brk, a2a.AgentRequestTopic("test-ns", "nextAgent"))

	var acks ackCounter
	restarted.handleWorkflowHILResponse(t.Context(), answerFromQueue(restarted, "req-same", true, &acks, false))

	if receiveWithin(t, brk, next, finalResponseWait) == nil {
		t.Error("an answer after a restart with the same definition did not continue the run")
	}
}

const (
	definitionChangeReplyTo = "test/reply/definition-change"
	definitionChangeSubTask = "sub-step"
)

func definitionChangeExecutor(t *testing.T, seed func(*WorkflowExecutionState)) (*DAGExecutor, *capturingBroker, *atomic.Int32) {
	t.Helper()
	nodes := []*NodeConfig{{ID: "step", Type: "agent", AgentName: "stepAgent"}}
	dag, err := BuildDependencyGraph(nodes)
	if err != nil {
		t.Fatalf("dag: %v", err)
	}
	cfg := &WorkflowConfig{Name: "wf", Namespace: "test-ns", Nodes: nodes}
	state := NewExecutionState("wf", "exec-definition-changed")
	state.AddPending("step")
	state.TrackSubTask(definitionChangeSubTask, "step")
	state.SetSubTaskTarget(definitionChangeSubTask, "stepAgent")
	state.AddTimer(Timer{Kind: TimerKindNodeTimeout, NodeID: "step", SubTaskID: definitionChangeSubTask, FiresAt: time.Now().Add(time.Hour)})
	state.AddTimer(Timer{Kind: TimerKindWake, NodeID: "cool", FiresAt: time.Now().Add(time.Hour)})
	seed(state)
	e, brk := newCapturingExecutor(t, cfg, dag, state)
	e.execCtx.UserProps.ReplyTo = definitionChangeReplyTo
	var toolCancels atomic.Int32
	e.execCtx.ToolCancel = func() { toolCancels.Add(1) }
	return e, brk, &toolCancels
}

func armedStepTimers(e *DAGExecutor) int {
	e.mu.Lock()
	defer e.mu.Unlock()
	n := 0
	for _, timer := range e.state.Timers {
		if timer.Kind == TimerKindNodeTimeout || timer.Kind == TimerKindWake {
			n++
		}
	}
	return n
}

func TestDAGExecutor_DefinitionChangedLeavesARunThatIsFinishedCancelledInItsExitChainOrHasAnOutcomeUntouched(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		seed func(*WorkflowExecutionState)
	}{
		{"finished", func(s *WorkflowExecutionState) { s.Finalized = true }},
		{"cancelled", func(s *WorkflowExecutionState) { s.Cancelled = true }},
		{"in its exit chain", func(s *WorkflowExecutionState) { s.InExitHandler = true }},
		{"with its outcome decided", func(s *WorkflowExecutionState) { s.PendingOutcome = "success" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e, brk, toolCancels := definitionChangeExecutor(t, tc.seed)
			type flags struct {
				outcome, errMsg                 string
				finalized, cancelled, inExitRun bool
			}
			snapshot := func() flags {
				return flags{e.state.PendingOutcome, e.state.PendingErrorMsg, e.state.Finalized, e.state.Cancelled, e.state.InExitHandler}
			}
			before := snapshot()

			e.mu.Lock()
			e.applyEvent(t.Context(), &EventDefinitionChanged{})
			e.mu.Unlock()

			if msgs := brk.snapshot(); len(msgs) != 0 {
				t.Errorf("the event published %d messages for a run it must leave alone, first on %s", len(msgs), msgs[0].Topic)
			}
			if toolCancels.Load() != 0 {
				t.Error("the event cancelled the run's in-flight tool call")
			}
			if n := armedStepTimers(e); n != 2 {
				t.Errorf("%d step timers armed after the event, want the 2 seeded", n)
			}
			if after := snapshot(); after != before {
				t.Errorf("state after the event = %+v, want it unchanged from %+v", after, before)
			}
		})
	}
}

func TestDAGExecutor_DefinitionChangedCancelsTheRunsToolCallSubTaskAndStepTimersAndPublishesOneFailure(t *testing.T) {
	t.Parallel()
	e, brk, toolCancels := definitionChangeExecutor(t, func(*WorkflowExecutionState) {})

	if err := e.Advance(t.Context(), &EventDefinitionChanged{}); err != nil {
		t.Fatalf("Advance: %v", err)
	}

	if toolCancels.Load() == 0 {
		t.Error("the run's in-flight tool call was not cancelled")
	}
	cancels := messagesOn(brk.snapshot(), a2a.AgentRequestTopic("test-ns", "stepAgent"))
	if len(cancels) != 1 || !strings.Contains(string(cancels[0].Payload), "tasks/cancel") || !strings.Contains(string(cancels[0].Payload), definitionChangeSubTask) {
		t.Errorf("messages to the running step's agent = %d, want one cancel of sub-task %s", len(cancels), definitionChangeSubTask)
	}
	if n := armedStepTimers(e); n != 0 {
		t.Errorf("%d step timers still armed after the run ended, want 0", n)
	}
	final := finalTaskOn(t, brk.snapshot(), definitionChangeReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateFailed {
		t.Fatalf("final response = %+v, want one failed task", final)
	}
	if payload, _ := json.Marshal(final); !strings.Contains(string(payload), workflowDefinitionChangedMsg) {
		t.Errorf("final response = %s, want it to say %q", payload, workflowDefinitionChangedMsg)
	}
}
