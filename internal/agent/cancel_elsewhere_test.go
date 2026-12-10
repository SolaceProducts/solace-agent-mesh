// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

type cancelWriteFailingStore struct{ session.Store }

func (cancelWriteFailingStore) RecordTaskCancel(context.Context, session.TaskCancel) error {
	return errStoreBlip
}

func cancelDelivery(t *testing.T, taskID string, acks, nacks *atomic.Int32) *broker.Message {
	t.Helper()
	payload, err := json.Marshal(a2a.NewCancelTaskRequest(taskID))
	if err != nil {
		t.Fatal(err)
	}
	msg := broker.NewDeliveredMessage("delivery-"+taskID, "test-ns/a2a/v1/agent/request/test-agent", payload,
		func() { acks.Add(1) }, func() { nacks.Add(1) })
	msg.UserProperties = a2a.EncodeUserProperties(&a2a.UserProperties{TraceID: "trace-" + taskID, ClientID: "web-1"})
	return msg
}

func routeCancel(t *testing.T, agent *Agent, taskID string, redeliverable bool, acks, nacks *atomic.Int32) {
	t.Helper()
	agent.routeMessageFrom(t.Context(), cancelDelivery(t, taskID, acks, nacks), redeliverable)
	if !waitUntil(func() bool { return acks.Load()+nacks.Load() > 0 }) {
		t.Fatal("the cancel was never acknowledged or returned to the broker")
	}
}

func runningOn(agent *Agent, taskID string) *atomic.Int32 {
	var stopped atomic.Int32
	agent.activeTasksMu.Lock()
	agent.activeTasks[taskID] = &activeTaskEntry{
		cancel:      func() { stopped.Add(1) },
		replyTo:     "test/reply/" + taskID,
		contextID:   "ctx-" + taskID,
		userProps:   a2a.UserProperties{UserID: "u", ClientID: "web-1", TraceID: "trace-" + taskID},
		publishOnce: &sync.Once{},
	}
	agent.activeTasksMu.Unlock()
	return &stopped
}

func cancelledAnswers(brk *mockBroker, taskID string) int {
	n := 0
	for _, m := range publishedOn(brk, "test/reply/"+taskID) {
		if strings.Contains(string(m.payload), "canceled") {
			n++
		}
	}
	return n
}

func TestCancelTakenByTheOtherAWEIsStoredPassedOnAndStopsTheTaskOnItsHolder(t *testing.T) {
	store := session.NewMemoryStore()
	holder, _, holderBrk := replicaOf(t, store, "holder")
	other, _, otherBrk := replicaOf(t, store, "other")
	stopped := runningOn(holder, "task-run")
	var acks, nacks atomic.Int32

	routeCancel(t, other, "task-run", true, &acks, &nacks)

	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want the stored cancel acknowledged once", acks.Load(), nacks.Load())
	}
	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})
	if len(stored) != 1 || stored[0].TaskID != "task-run" || stored[0].AppName != "test-agent" {
		t.Fatalf("stored cancels = %+v, want task-run for test-agent", stored)
	}
	passedOn := publishedOn(otherBrk, other.forwardTopic())
	if len(passedOn) != 1 {
		t.Fatalf("passed-on cancels = %d, want 1", len(passedOn))
	}

	holder.handleForwardedControl(t.Context(), &broker.Message{Topic: holder.forwardTopic(), Payload: passedOn[0].payload, UserProperties: passedOn[0].userProps})

	if stopped.Load() != 1 || cancelledAnswers(holderBrk, "task-run") != 1 {
		t.Fatalf("holder stopped the task %d times and answered %d times, want once each", stopped.Load(), cancelledAnswers(holderBrk, "task-run"))
	}
	if len(publishedOn(holderBrk, holder.forwardTopic())) != 0 {
		t.Error("a passed-on cancel must never be passed on again")
	}
}

func TestStoredCancelStopsTheTaskOnTheHolderSweepWhenThePassOnIsLost(t *testing.T) {
	store := session.NewMemoryStore()
	holder, _, holderBrk := replicaOf(t, store, "holder")
	other, _, _ := replicaOf(t, store, "other")
	stopped := runningOn(holder, "task-run")
	var acks, nacks atomic.Int32
	routeCancel(t, other, "task-run", true, &acks, &nacks)
	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})

	holder.HolderSweep(t.Context(), []string{stored[0].TaskID, "task-elsewhere"})
	holder.HolderSweep(t.Context(), []string{stored[0].TaskID})

	if stopped.Load() != 1 || cancelledAnswers(holderBrk, "task-run") != 1 {
		t.Fatalf("holder stopped the task %d times and answered %d times, want once each across two sweeps", stopped.Load(), cancelledAnswers(holderBrk, "task-run"))
	}
}

func TestCancelThatCannotBeStoredIsPassedOnAndDeliveredAgain(t *testing.T) {
	store := cancelWriteFailingStore{Store: session.NewMemoryStore()}
	other, _, otherBrk := replicaOf(t, store, "other")
	var acks, nacks atomic.Int32

	routeCancel(t, other, "task-run", true, &acks, &nacks)

	if acks.Load() != 0 || nacks.Load() != 1 {
		t.Fatalf("acks = %d, nacks = %d; want the broker asked to deliver it again", acks.Load(), nacks.Load())
	}
	if len(publishedOn(otherBrk, other.forwardTopic())) != 1 {
		t.Error("a cancel that could not be stored must still be passed on")
	}
}

func TestCancelThatCannotBeStoredOrRedeliveredIsAcknowledged(t *testing.T) {
	store := cancelWriteFailingStore{Store: session.NewMemoryStore()}
	other, _, _ := replicaOf(t, store, "other")
	var acks, nacks atomic.Int32

	routeCancel(t, other, "task-run", false, &acks, &nacks)

	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want one ack", acks.Load(), nacks.Load())
	}
}

func TestCancelForATaskRunningHereIsNotStored(t *testing.T) {
	store := session.NewMemoryStore()
	holder, _, holderBrk := replicaOf(t, store, "holder")
	stopped := runningOn(holder, "task-run")
	var acks, nacks atomic.Int32

	routeCancel(t, holder, "task-run", true, &acks, &nacks)

	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})
	if acks.Load() != 1 || stopped.Load() != 1 || len(stored) != 0 || len(publishedOn(holderBrk, holder.forwardTopic())) != 0 {
		t.Fatalf("acks = %d, stopped = %d, stored = %d, passed on = %d; want the task stopped here and nothing stored or passed on",
			acks.Load(), stopped.Load(), len(stored), len(publishedOn(holderBrk, holder.forwardTopic())))
	}
}

func TestPassedOnCancelWithoutATaskIDIsIgnored(t *testing.T) {
	holder, _, holderBrk := replicaOf(t, session.NewMemoryStore(), "holder")
	payload, _ := json.Marshal(a2a.Request{JSONRPC: "2.0", ID: "r", Method: "tasks/cancel", Params: map[string]any{}})

	holder.handleForwardedControl(t.Context(), &broker.Message{Topic: holder.forwardTopic(), Payload: payload})

	for _, m := range holderBrk.getPublished() {
		if strings.Contains(string(m.payload), "canceled") || m.topic == holder.forwardTopic() {
			t.Errorf("a passed-on cancel with no task id published %s on %s", m.payload, m.topic)
		}
	}
}

func TestStoredCancelStopsATaskThatStartsAfterAnEarlierSweep(t *testing.T) {
	holder, _, holderBrk := replicaOf(t, session.NewMemoryStore(), "holder")

	holder.HolderSweep(t.Context(), []string{"task-late"})
	stopped := runningOn(holder, "task-late")
	holder.HolderSweep(t.Context(), []string{"task-late"})

	if stopped.Load() != 1 || cancelledAnswers(holderBrk, "task-late") != 1 {
		t.Fatalf("holder stopped the task %d times and answered %d times, want once each", stopped.Load(), cancelledAnswers(holderBrk, "task-late"))
	}
}

func TestCancelThatTakesACheckpointIsAlsoStoredAndPassedOn(t *testing.T) {
	store := session.NewMemoryStore()
	holder, holderLLM, _, _ := approvalReplica(t, store, "holder", time.Hour)
	other, _, otherBrk, _ := approvalReplica(t, store, "other", time.Hour)
	startGatedTask(t, holder, holderLLM, "task-checkpointed")
	var acks, nacks atomic.Int32

	routeCancel(t, other, "task-checkpointed", true, &acks, &nacks)

	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Fatalf("acks = %d, nacks = %d; want one ack", acks.Load(), nacks.Load())
	}
	if cp, _ := store.GetCheckpoint(t.Context(), "task-checkpointed"); cp != nil {
		t.Fatal("the cancel did not take the checkpoint")
	}
	stored, _ := store.ListTaskCancels(t.Context(), time.Time{})
	if len(stored) != 1 || stored[0].TaskID != "task-checkpointed" {
		t.Fatalf("stored cancels = %+v, want the cancel stored for a turn the holder may be running", stored)
	}
	if len(publishedOn(otherBrk, other.forwardTopic())) != 1 {
		t.Error("the cancel was not passed on to the holder")
	}
}
