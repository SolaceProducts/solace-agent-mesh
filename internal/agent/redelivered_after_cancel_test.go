// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	"go.opentelemetry.io/otel/codes"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

type storedCancelUnreadable struct{ session.Store }

func (storedCancelUnreadable) TaskCancelled(context.Context, string) (bool, error) {
	return false, errStoreBlip
}

func theStoredCancelCannotBeRead(a *Agent) {
	services := a.svc.(*mockServices)
	services.sessions = storedCancelUnreadable{Store: services.sessions}
}

type survivorOfACancelledTask struct {
	agent *Agent
	llm   *mockLLM
	brk   *mockBroker
	logs  *syncBuffer
}

func survivorWithLogs(t *testing.T, store session.Store, configure ...func(*Agent)) *survivorOfACancelledTask {
	t.Helper()
	s := &survivorOfACancelledTask{logs: &syncBuffer{}}
	logToBuffer := func(a *Agent) {
		a.logger = slog.New(slog.NewTextHandler(s.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	s.agent, s.llm, s.brk = replicaOf(t, store, "survivor", append([]func(*Agent){logToBuffer}, configure...)...)
	return s
}

func (s *survivorOfACancelledTask) handlesTheCancelOf(t *testing.T, taskID string) {
	t.Helper()
	var acks, nacks atomic.Int32
	s.agent.handleCancelFrom(t.Context(), cancelDelivery(t, taskID, &acks, &nacks), cancelRequestFor(taskID), true)
	requireAcknowledgedOnce(t, &acks, &nacks)
}

func (s *survivorOfACancelledTask) getsTheRequestRedelivered(t *testing.T, state *TaskExecutionState) {
	t.Helper()
	payload, err := json.Marshal(a2a.NewRequest(state.TaskID, "message/send", map[string]any{
		"message": a2a.Message{
			Kind: "message", MessageID: "m-" + state.TaskID, Role: a2a.RoleUser,
			Parts: []a2a.Part{a2a.NewTextPart("delegate this")}, ContextID: state.ContextID,
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatal(err)
	}
	var acks, nacks atomic.Int32
	msg := broker.NewDeliveredMessage("redelivery-"+state.TaskID, "test-ns/a2a/v1/agent/request/test-agent", payload,
		func() { acks.Add(1) }, func() { nacks.Add(1) })
	msg.UserProperties = a2a.EncodeUserProperties(&state.UserProps)
	msg.Redelivered = true
	s.agent.processMessage(t.Context(), msg, &req)
	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Errorf("redelivered request acks = %d, nacks = %d, want it acknowledged once", acks.Load(), nacks.Load())
	}
}

func (s *survivorOfACancelledTask) requireNoModelCall(t *testing.T) {
	t.Helper()
	if got := len(s.llm.getCalls()); got != 0 {
		t.Errorf("model calls = %d, want 0: a cancelled task is not run", got)
	}
}

func taskAndContextOf(payload []byte) (taskID, contextID string) {
	var answer struct {
		Result struct {
			ID        string `json:"id"`
			ContextID string `json:"contextId"`
		} `json:"result"`
	}
	if json.Unmarshal(payload, &answer) != nil {
		return "", ""
	}
	return answer.Result.ID, answer.Result.ContextID
}

func warnedThat(logs *syncBuffer, msg string) bool {
	for line := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, msg) {
			return true
		}
	}
	return false
}

func storeACancelOf(t *testing.T, store session.Store, taskID string) {
	t.Helper()
	if err := store.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: taskID, AppName: "test-agent"}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}
}

var storedTurnsOfATask = []session.Message{
	{Role: "user", Content: "delegate this"},
	{Role: "assistant", ToolCalls: []session.ToolCall{{ID: "c1", Name: "memory_search", Arguments: "{}"}}},
	{Role: "tool", Content: "nothing found", ToolCallResult: session.ToolCallResult{ToolCallID: "c1", ToolName: "memory_search"}},
}

func TestRedeliveredRequestOfATaskCancelledWhileNoAWERanItIsAnsweredCancelledAndNotRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rows []session.Message
	}{
		{"it had stored nothing", nil},
		{"it had stored only its question", storedTurnsOfATask[:1]},
		{"it had stored turns", storedTurnsOfATask},
		{"it had failed", []session.Message{
			{Role: "user", Content: "delegate this"},
			{Role: "assistant", Content: failedTaskMarkerContent},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
			storeOwnRows(t, store, state, append([]session.Message(nil), tc.rows...)...)
			survivor := survivorWithLogs(t, store)

			survivor.handlesTheCancelOf(t, state.TaskID)
			if got := len(publishedOn(survivor.brk, resumedReplyTopic)); got != 0 {
				t.Fatalf("answers sent to the caller by the cancel = %d, want 0: no AWE held the task", got)
			}
			survivor.getsTheRequestRedelivered(t, state)

			survivor.requireNoModelCall(t)
			answers := publishedOn(survivor.brk, resumedReplyTopic)
			if len(answers) != 1 || cancelledAnswersOn(survivor.brk, resumedReplyTopic) != 1 {
				t.Fatalf("answers sent to the caller = %d, want only the cancelled one", len(answers))
			}
			if taskID, contextID := taskAndContextOf(answers[0].payload); taskID != state.TaskID || contextID != state.ContextID {
				t.Errorf("cancelled answer names task %q in context %q, want %q in %q", taskID, contextID, state.TaskID, state.ContextID)
			}
		})
	}
}

func TestRedeliveredRequestOfATaskWhoseStoredTaskACancelEndedIsNotRun(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	state, _ := taskPausedOnAPeerAt(t, store, holder)
	storeOwnRows(t, store, state, append([]session.Message(nil), storedTurnsOfATask[:2]...)...)
	survivor := survivorWithLogs(t, store)

	survivor.handlesTheCancelOf(t, state.TaskID)
	if checkpointStored(t, store, state.TaskID) {
		t.Fatal("the cancel left the stored task in place")
	}
	survivor.getsTheRequestRedelivered(t, state)

	survivor.requireNoModelCall(t)
	answers := publishedOn(survivor.brk, resumedReplyTopic)
	if len(answers) == 0 || cancelledAnswersOn(survivor.brk, resumedReplyTopic) != len(answers) {
		t.Errorf("answers sent to the caller = %d, of them cancelled = %d, want every answer to say cancelled",
			len(answers), cancelledAnswersOn(survivor.brk, resumedReplyTopic))
	}
}

func TestStoredCancelLeavesARedeliveredRequestThatIsAlreadySettledAsItWas(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		rows       []session.Message
		checkpoint bool
		answer     string
	}{
		{"its final answer is stored, so it is published again", []session.Message{
			{Role: "user", Content: "delegate this"},
			{Role: "assistant", Content: "the stored answer", RunFacts: &session.RunFacts{Final: true}},
		}, false, "the stored answer"},
		{"its cancellation is stored, so it is dropped", []session.Message{
			{Role: "user", Content: "delegate this"},
			{Role: "assistant", Content: cancellationMarkerContent},
		}, false, ""},
		{"its checkpoint is still stored, so it is left to the checkpoint", storedTurnsOfATask[:2], true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			holder, _, _ := replicaOf(t, store, "holder")
			state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
			if tc.checkpoint {
				if err := holder.checkpoints.save(t.Context(), state); err != nil {
					t.Fatalf("holder checkpoint: %v", err)
				}
			}
			storeOwnRows(t, store, state, append([]session.Message(nil), tc.rows...)...)
			storeACancelOf(t, store, state.TaskID)
			survivor := survivorWithLogs(t, store)

			survivor.getsTheRequestRedelivered(t, state)

			survivor.requireNoModelCall(t)
			if got := cancelledAnswersOn(survivor.brk, resumedReplyTopic); got != 0 {
				t.Errorf("cancelled answers sent to the caller = %d, want 0", got)
			}
			answers := publishedOn(survivor.brk, resumedReplyTopic)
			if tc.answer == "" && len(answers) != 0 {
				t.Errorf("answers sent to the caller = %d, want 0", len(answers))
			}
			if tc.answer != "" && (len(answers) != 1 || !strings.Contains(string(answers[0].payload), tc.answer)) {
				t.Errorf("answers sent to the caller = %d, want the one saying %q", len(answers), tc.answer)
			}
			if checkpointStored(t, store, state.TaskID) != tc.checkpoint {
				t.Errorf("checkpoint stored = %t, want %t", !tc.checkpoint, tc.checkpoint)
			}
		})
	}
}

const storedCancelUnreadableMsg = "could not check for a stored cancel of a redelivered task"

func TestRedeliveredRequestIsTakenUpWhenItsStoredCancelCannotBeRead(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	storeOwnRows(t, store, state, append([]session.Message(nil), storedTurnsOfATask...)...)
	storeACancelOf(t, store, state.TaskID)
	survivor := survivorWithLogs(t, store, theStoredCancelCannotBeRead)
	survivor.llm.mu.Lock()
	survivor.llm.responses = []*llm.ChatResponse{{Content: "finished after all", FinishReason: "stop"}}
	survivor.llm.mu.Unlock()

	survivor.getsTheRequestRedelivered(t, state)

	if got := len(survivor.llm.getCalls()); got != 1 {
		t.Errorf("model calls = %d, want 1: a store that cannot answer does not end the task", got)
	}
	answers := publishedOn(survivor.brk, resumedReplyTopic)
	if len(answers) != 1 || !strings.Contains(string(answers[0].payload), "finished after all") {
		t.Errorf("answers sent to the caller = %d, want the one the run produced", len(answers))
	}
	if !warnedThat(survivor.logs, storedCancelUnreadableMsg) {
		t.Errorf("no warning that the stored cancel could not be read; logs:\n%s", survivor.logs.String())
	}
}

func TestCancelArrivingWhileARedeliveredRequestFindsItsStoredCancelIsPassedOn(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	storeOwnRows(t, store, state, append([]session.Message(nil), storedTurnsOfATask...)...)
	storeACancelOf(t, store, state.TaskID)
	in := survivorHoldingTheRedeliveredRequestOf(t, store, state.TaskID, waitsWithoutLimit)
	var acks, nacks atomic.Int32

	in.redeliver(t, state.ContextID, state.UserProps)
	cancelled := in.cancelArrives(t, &acks, &nacks)
	in.settles(t, cancelled)

	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("model calls = %d, want 0: a cancelled task is not run", got)
	}
	if got := len(publishedOn(in.brk, resumedReplyTopic)); got != 1 || cancelledAnswersOn(in.brk, resumedReplyTopic) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the cancelled one", got)
	}
	if got := len(publishedOn(in.brk, in.survivor.forwardTopic())); got != 1 {
		t.Errorf("cancels passed on = %d, want 1: this AWE did not take the task up", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
}

func TestRedeliveredTaskWithDurableResumeOffRunsDespiteAStoredCancel(t *testing.T) {
	t.Parallel()
	agent, mock, store := newTestAgent(&llm.ChatResponse{Content: "answer", FinishReason: "stop"})
	seedTaskRows(t, agent, store, session.Message{Role: "user", Content: "make me a report"})
	if err := store.RecordTaskCancel(t.Context(), session.TaskCancel{TaskID: continuedTaskID, AppName: agent.cfg.Name}); err != nil {
		t.Fatalf("store the cancel: %v", err)
	}

	runRedelivered(t, agent)

	if len(mock.calls) != 1 {
		t.Fatalf("model calls = %d, want 1: with the flag off a redelivery reruns as before", len(mock.calls))
	}
}

func TestARedeliveryAnsweredCancelledDeletesOnlyAPerTaskSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		kind     string
		wantLeft int
	}{
		{"run-based", 0},
		{"structured", 0},
		{"eval trial", 0},
		{"chat", 1},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			t.Parallel()
			agent, mock, store := newContinuingAgent(t)
			taskID := idgen.New()
			storeACancelOf(t, agent.svc.Sessions(), taskID)

			brk := redeliverATaskOfKind(t, agent, taskID, tc.kind, "alice")

			if got := len(mock.getCalls()); got != 0 {
				t.Fatalf("model calls = %d, want 0: a cancelled task is not run", got)
			}
			if got := cancelledAnswersOn(brk, restartTestReplyTo); got != 1 {
				t.Errorf("cancelled answers sent to the caller = %d, want 1", got)
			}
			if left := sessionsLeftIn(store); left != tc.wantLeft {
				t.Errorf("sessions left = %d, want %d: only a run-based, structured or evaluation task's own session is deleted", left, tc.wantLeft)
			}
		})
	}
}

func TestARedeliveredRequestAnsweredCancelledEndsItsTurnAsCancelled(t *testing.T) {
	exp := installTurnTestTracing(t)
	store := session.NewMemoryStore()
	state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	storeOwnRows(t, store, state, append([]session.Message(nil), storedTurnsOfATask...)...)
	storeACancelOf(t, store, state.TaskID)
	survivor := survivorWithLogs(t, store)

	survivor.getsTheRequestRedelivered(t, state)

	turn := requireOneTurnSpan(t, exp, state.TaskID)
	if !hasTrueAttr(turn, tracing.AttrSAMTurnCancelled) || hasTrueAttr(turn, tracing.AttrSAMTurnDroppedRedelivery) || turn.Status.Code == codes.Error {
		t.Errorf("cancelled=%v dropped_redelivery=%v status=%v, want the turn ended as cancelled, without an error: it answered the caller as cancelled",
			hasTrueAttr(turn, tracing.AttrSAMTurnCancelled), hasTrueAttr(turn, tracing.AttrSAMTurnDroppedRedelivery), turn.Status.Code)
	}
	if out, _ := turnAttr(turn, tracing.AttrOutputValue); out.AsString() != "Task was cancelled." {
		t.Errorf("turn output = %q, want the cancelled answer the caller got", out.AsString())
	}
}
