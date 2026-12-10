// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

type cancelWriteFailingStore struct{ session.Store }

func (cancelWriteFailingStore) RecordTaskCancel(context.Context, session.TaskCancel) error {
	return errors.New("database down")
}

func workflowReplica(t *testing.T, name string, store session.Store) (*WorkflowInstance, *capturingBroker) {
	t.Helper()
	brk := &capturingBroker{}
	w := NewWorkflowInstance(&WorkflowConfig{
		Name:      name,
		Namespace: "test-ns",
		Nodes:     []*NodeConfig{{ID: "step", Type: "agent", AgentName: "stepAgent"}},
	})
	if err := w.Init(context.Background(), nil, &stubServices{brk: brk, sessions: store}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := w.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })
	return w, brk
}

func cancelDelivery(taskID string, acks, nacks *ackCounter) (a2a.Request, *broker.Message) {
	req := a2a.NewCancelTaskRequest(taskID)
	payload, _ := json.Marshal(req)
	msg := broker.NewDeliveredMessage("cancel-"+taskID, "", payload, func() { acks.n.Add(1) }, func() { nacks.n.Add(1) })
	msg.UserProperties = a2a.EncodeUserProperties(&a2a.UserProperties{TraceID: "trace-" + taskID})
	return *req, msg
}

func messagesOn(msgs []capturedMessage, topic string) []capturedMessage {
	var out []capturedMessage
	for _, m := range msgs {
		if m.Topic == topic {
			out = append(out, m)
		}
	}
	return out
}

func TestWorkflowCancelTakenByTheOtherAWEIsStoredPassedOnAndEndsTheRunOnItsHolder(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, holderBrk := workflowReplica(t, "wf-cancel", store)
	other, otherBrk := workflowReplica(t, "wf-cancel", store)
	const taskID = "019e0000-0000-7000-8000-0000000c0001"
	var reqAcks ackCounter
	req, msg := deliveredRequest(taskID, &reqAcks, false)
	holder.handleTaskRequest(t.Context(), *req, msg)

	var acks, nacks ackCounter
	cancelReq, cancelMsg := cancelDelivery(taskID, &acks, &nacks)
	other.handleCancelRequest(t.Context(), cancelReq, cancelMsg)

	if acks.acks() != 1 || nacks.acks() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want the stored cancel acknowledged once", acks.acks(), nacks.acks())
	}
	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})
	if len(stored) != 1 || stored[0].TaskID != taskID || stored[0].AppName != "wf-cancel" {
		t.Fatalf("stored cancels = %+v", stored)
	}
	passedOn := messagesOn(otherBrk.snapshot(), other.answerForwardTopic())
	if len(passedOn) != 1 {
		t.Fatalf("passed-on cancels = %d, want 1", len(passedOn))
	}

	holder.handlePassedOnAnswer(t.Context(), &broker.Message{Topic: holder.answerForwardTopic(), Payload: passedOn[0].Payload, UserProperties: passedOn[0].UserProperties})

	final := finalTaskOn(t, holderBrk.snapshot(), requestAckReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateCancelled {
		t.Fatalf("final response = %+v, want cancelled", final)
	}
	if len(messagesOn(holderBrk.snapshot(), holder.answerForwardTopic())) != 0 {
		t.Error("a passed-on cancel must never be passed on again")
	}
}

func TestWorkflowHolderSweepEndsTheRunOnceWhenThePassOnIsLost(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, holderBrk := workflowReplica(t, "wf-sweep", store)
	const taskID = "019e0000-0000-7000-8000-0000000c0002"
	var reqAcks ackCounter
	req, msg := deliveredRequest(taskID, &reqAcks, false)
	holder.handleTaskRequest(t.Context(), *req, msg)

	holder.HolderSweep(t.Context(), []string{taskID, "not-here"})
	afterFirst := cancelRequestsTo(holderBrk.snapshot(), a2a.AgentRequestTopic("test-ns", "stepAgent"))
	holder.HolderSweep(t.Context(), []string{taskID})

	final := finalTaskOn(t, holderBrk.snapshot(), requestAckReplyTo)
	if final == nil || final.Status.State != a2a.TaskStateCancelled {
		t.Fatalf("final response = %+v, want cancelled", final)
	}
	if got := cancelRequestsTo(holderBrk.snapshot(), a2a.AgentRequestTopic("test-ns", "stepAgent")); got != afterFirst {
		t.Errorf("sub-task cancels went from %d to %d on a second sweep, want no more", afterFirst, got)
	}
}

func TestWorkflowCancelThatCannotBeStoredIsPassedOnAndDeliveredAgain(t *testing.T) {
	t.Parallel()
	other, otherBrk := workflowReplica(t, "wf-fail", cancelWriteFailingStore{Store: session.NewMemoryStore()})
	var acks, nacks ackCounter
	cancelReq, cancelMsg := cancelDelivery("019e0000-0000-7000-8000-0000000c0003", &acks, &nacks)

	other.handleCancelRequest(t.Context(), cancelReq, cancelMsg)

	if acks.acks() != 0 || nacks.acks() != 1 {
		t.Fatalf("acks = %d, nacks = %d; want the broker asked to deliver it again", acks.acks(), nacks.acks())
	}
	if len(messagesOn(otherBrk.snapshot(), other.answerForwardTopic())) != 1 {
		t.Error("a cancel that could not be stored must still be passed on")
	}
}

type cancelStoreOverride struct {
	runtime.Services
	store session.Store
}

func (s cancelStoreOverride) Sessions() session.Store { return s.store }

func liveRunOf(t *testing.T, w *WorkflowInstance, taskID string) *wfstore.WorkflowRun {
	t.Helper()
	run, err := w.runStore().LiveRunForTask(t.Context(), w.cfg.Name, taskID)
	if err != nil {
		t.Fatalf("live run: %v", err)
	}
	return run
}

func TestWorkflowParkedRunIsCancelledWhenTheCancelCannotBeStored(t *testing.T) {
	t.Parallel()
	w, _ := newDurableWaitWorkflow(t, nil, timerNode())
	const taskID = "019e0000-0000-7000-8000-0000000c0004"
	startParked(t, w, taskID)
	w.svc = cancelStoreOverride{Services: w.svc, store: cancelWriteFailingStore{Store: session.NewMemoryStore()}}
	var acks, nacks ackCounter
	req, msg := cancelDelivery(taskID, &acks, &nacks)

	w.handleCancelRequest(t.Context(), req, msg)
	w.wg.Wait()

	if nacks.acks() != 0 {
		t.Fatalf("nacks = %d, want the parked run cancelled without a redelivery", nacks.acks())
	}
	if run := liveRunOf(t, w, taskID); run != nil {
		t.Fatalf("run = %s, want it cancelled", run.Status)
	}
}

func TestWorkflowHolderSweepResendsAStoredCancelForARunThatParked(t *testing.T) {
	t.Parallel()
	w, brk := newDurableWaitWorkflow(t, nil, timerNode())
	const taskID = "019e0000-0000-7000-8000-0000000c0005"
	startParked(t, w, taskID)
	requests := subscribed(t, brk, a2a.AgentRequestTopic(w.cfg.Namespace, w.cfg.Name))

	w.HolderSweep(t.Context(), []string{taskID, "019e0000-0000-7000-8000-0000000c00ff"})

	resent := receiveOn(t, brk, requests)
	if resent == nil {
		t.Fatal("the sweep did not send the stored cancel for the parked run")
	}
	var req a2a.Request
	if err := json.Unmarshal(resent.Payload, &req); err != nil || req.Method != "tasks/cancel" {
		t.Fatalf("sent %s, want a tasks/cancel", resent.Payload)
	}
	var acks, nacks ackCounter
	w.handleCancelRequest(t.Context(), req, broker.NewDeliveredMessage("resent", resent.Topic, resent.Payload, func() { acks.n.Add(1) }, func() { nacks.n.Add(1) }))
	w.wg.Wait()
	if run := liveRunOf(t, w, taskID); run != nil {
		t.Fatalf("run = %s, want it cancelled", run.Status)
	}

	w.HolderSweep(t.Context(), []string{taskID})
	if again := receiveShortly(brk, requests); again != nil {
		t.Fatalf("the sweep sent another cancel after the run ended: %s", again.Payload)
	}
}

func receiveShortly(brk broker.Broker, q broker.Queue) *broker.Message {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	msg, _ := brk.Receive(ctx, q)
	return msg
}
