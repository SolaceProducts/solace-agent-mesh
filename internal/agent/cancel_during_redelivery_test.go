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
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type holdPoint struct {
	taken   atomic.Bool
	heldCtx context.Context
	reached chan struct{}
	release chan struct{}
	letGo   func()
}

func (h *holdPoint) heldRequestIsStopped() bool {
	select {
	case <-h.reached:
		return h.heldCtx.Err() != nil
	default:
		return false
	}
}

func newHoldPoint() *holdPoint {
	h := &holdPoint{reached: make(chan struct{}), release: make(chan struct{})}
	h.letGo = sync.OnceFunc(func() { close(h.release) })
	return h
}

func (h *holdPoint) hold(ctx context.Context) (held bool) {
	if !h.taken.CompareAndSwap(false, true) {
		return false
	}
	h.heldCtx = ctx
	close(h.reached)
	select {
	case <-h.release:
	case <-ctx.Done():
	}
	return true
}

type heldCheckpointRead struct {
	session.Store
	taskID          string
	at              *holdPoint
	heldReadFails   bool
	laterReadsFail  bool
	failuresToTake  atomic.Int32
	failuresToStore atomic.Int32
}

func (s *heldCheckpointRead) GetCheckpoint(ctx context.Context, taskID string) (*session.TaskCheckpoint, error) {
	if taskID != s.taskID {
		return s.Store.GetCheckpoint(ctx, taskID)
	}
	held := s.at.hold(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (held && s.heldReadFails) || (!held && s.laterReadsFail) {
		return nil, errStoreBlip
	}
	return s.Store.GetCheckpoint(ctx, taskID)
}

func (s *heldCheckpointRead) PopCheckpoint(ctx context.Context, taskID string) (*session.TaskCheckpoint, error) {
	if taskID == s.taskID && s.failuresToTake.Add(-1) >= 0 {
		return nil, errStoreBlip
	}
	return s.Store.PopCheckpoint(ctx, taskID)
}

func (s *heldCheckpointRead) RecordTaskCancel(ctx context.Context, cancel session.TaskCancel) error {
	if cancel.TaskID == s.taskID && s.failuresToStore.Add(-1) >= 0 {
		return errStoreBlip
	}
	return s.Store.RecordTaskCancel(ctx, cancel)
}

func heldStoreOf(a *Agent) *heldCheckpointRead {
	return a.checkpoints.store.(*heldCheckpointRead)
}

func theHeldReadFails(a *Agent)                  { heldStoreOf(a).heldReadFails = true }
func theCancelCannotReadTheCheckpoint(a *Agent)  { heldStoreOf(a).laterReadsFail = true }
func theCheckpointCannotBeTakenAtFirst(a *Agent) { heldStoreOf(a).failuresToTake.Store(1) }
func theCancelCannotBeStoredAtFirst(a *Agent)    { heldStoreOf(a).failuresToStore.Store(1) }
func nothingElseFails(*Agent)                    {}

func sessionReadFailsWhileHeld(a *Agent) {
	services := a.svc.(*mockServices)
	at := heldStoreOf(a).at
	failing := &sessionReadFailingStore{Store: services.sessions, duringFailedRead: func() { at.hold(context.Background()) }}
	failing.sessionReadFailures.Store(1)
	services.sessions = failing
}

func waitsWithoutLimit(a *Agent) { a.redeliveryDecisionWait = time.Hour }

func waitsBriefly(a *Agent) { a.redeliveryDecisionWait = 2 * time.Millisecond }

type cancelledAnswerWatch struct {
	broker.Broker
	beforeItGoesOut func()
}

func (w *cancelledAnswerWatch) Publish(ctx context.Context, topic string, msg *broker.Message) error {
	if w.beforeItGoesOut != nil && isCancelledAnswer(msg.Payload) {
		w.beforeItGoesOut()
	}
	return w.Broker.Publish(ctx, topic, msg)
}

func (w *cancelledAnswerWatch) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	return w.Publish(ctx, topic, msg)
}

type redeliveryInFlight struct {
	survivor *Agent
	llm      *mockLLM
	brk      *mockBroker
	answers  *cancelledAnswerWatch
	logs     *syncBuffer
	held     *holdPoint
	taskID   string
	handled  chan struct{}
}

func survivorHoldingTheRedeliveredRequestOf(t *testing.T, store session.Store, taskID string, configure ...func(*Agent)) *redeliveryInFlight {
	t.Helper()
	in := &redeliveryInFlight{taskID: taskID, logs: &syncBuffer{}, held: newHoldPoint(), handled: make(chan struct{})}
	t.Cleanup(in.held.letGo)
	holdTheCheckpointRead := func(a *Agent) {
		held := &heldCheckpointRead{Store: a.checkpoints.store, taskID: taskID, at: in.held}
		a.checkpoints.store = held
		services := a.svc.(*mockServices)
		services.sessions = held
		in.answers = &cancelledAnswerWatch{Broker: services.brk}
		services.brk = in.answers
		a.logger = slog.New(slog.NewTextHandler(in.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	in.survivor, in.llm, in.brk = replicaOf(t, store, "survivor", append([]func(*Agent){holdTheCheckpointRead}, configure...)...)
	return in
}

func (in *redeliveryInFlight) redeliver(t *testing.T, contextID string, props a2a.UserProperties) {
	t.Helper()
	payload, err := json.Marshal(a2a.NewRequest(in.taskID, "message/send", map[string]any{
		"message": a2a.Message{
			Kind: "message", MessageID: "m-" + in.taskID, Role: a2a.RoleUser,
			Parts: []a2a.Part{a2a.NewTextPart("delegate this")}, ContextID: contextID,
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(in.handled)
		in.survivor.processMessage(t.Context(), &broker.Message{
			Payload: payload, UserProperties: a2a.EncodeUserProperties(&props), Redelivered: true,
		}, &req)
	}()
	select {
	case <-in.held.reached:
	case <-time.After(5 * time.Second):
		t.Fatal("the redelivered request never reached the point it is held at")
	}
}

func (in *redeliveryInFlight) cancelArrives(t *testing.T, acks, nacks *atomic.Int32) chan struct{} {
	t.Helper()
	cancelled := make(chan struct{})
	go func() {
		defer close(cancelled)
		in.survivor.handleCancelFrom(t.Context(), cancelDelivery(t, in.taskID, acks, nacks), cancelRequestFor(in.taskID), true)
	}()
	arrived := func() bool {
		select {
		case <-cancelled:
			return true
		default:
			return strings.Contains(in.logs.String(), cancelAwaitsRedeliveryMsg)
		}
	}
	if !waitUntil(arrived) {
		t.Fatal("the cancel neither finished nor waited for the redelivered request")
	}
	return cancelled
}

func (in *redeliveryInFlight) cancelIsHandled(t *testing.T, acks, nacks *atomic.Int32) {
	t.Helper()
	select {
	case <-in.cancelArrives(t, acks, nacks):
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel is still waiting for a redelivered request that has not settled")
	}
}

func (in *redeliveryInFlight) requestEnds(t *testing.T) {
	t.Helper()
	in.held.letGo()
	select {
	case <-in.handled:
	case <-time.After(5 * time.Second):
		t.Fatal("the redelivered request was never handled to its end")
	}
}

func (in *redeliveryInFlight) settles(t *testing.T, cancelled chan struct{}) {
	t.Helper()
	in.requestEnds(t)
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel was never handled to its end")
	}
}

func (in *redeliveryInFlight) stopsAfterOneModelCall(cancelled *chan struct{}) {
	in.llm.mu.Lock()
	in.llm.responses = []*llm.ChatResponse{
		{ToolCalls: []llm.ToolCall{{ID: "c-next", Name: "a_tool_nobody_registered", Arguments: "{}"}}, FinishReason: "tool_calls"},
		{Content: "finished anyway", FinishReason: "stop"},
	}
	in.llm.mu.Unlock()
	in.llm.setPreCallHook(func(int) {
		select {
		case <-*cancelled:
		case <-time.After(5 * time.Second):
		}
	})
}

func (in *redeliveryInFlight) cancelsSentToAnAgent() int {
	n := 0
	for _, m := range in.brk.getPublished() {
		if m.topic != in.survivor.forwardTopic() && isCancelRequest(m.payload) {
			n++
		}
	}
	return n
}

func isCancelRequest(payload []byte) bool {
	var req struct {
		Method string `json:"method"`
	}
	return json.Unmarshal(payload, &req) == nil && req.Method == "tasks/cancel"
}

func errorMessageOf(payload []byte) string {
	var answer struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(payload, &answer) != nil {
		return ""
	}
	return answer.Error.Message
}

func isCancelledAnswer(payload []byte) bool {
	var answer struct {
		Error  json.RawMessage `json:"error"`
		Result struct {
			Status struct {
				State a2a.TaskState `json:"state"`
			} `json:"status"`
		} `json:"result"`
	}
	return json.Unmarshal(payload, &answer) == nil && len(answer.Error) == 0 && answer.Result.Status.State == a2a.TaskStateCancelled
}

func cancelledAnswersOn(brk *mockBroker, topic string) int {
	n := 0
	for _, m := range publishedOn(brk, topic) {
		if isCancelledAnswer(m.payload) {
			n++
		}
	}
	return n
}

func storedCancelsOf(t *testing.T, store session.Store, taskID string) int {
	t.Helper()
	stored, err := store.ListTaskCancels(t.Context(), time.Time{})
	if err != nil {
		t.Fatalf("list stored cancels: %v", err)
	}
	n := 0
	for _, c := range stored {
		if c.TaskID == taskID {
			n++
		}
	}
	return n
}

func checkpointStored(t *testing.T, store session.Store, taskID string) bool {
	t.Helper()
	cp, err := store.GetCheckpoint(t.Context(), taskID)
	if err != nil {
		t.Fatalf("read the checkpoint: %v", err)
	}
	return cp != nil
}

func taskPausedOnAPeerAt(t *testing.T, store session.Store, holder *Agent) (state *TaskExecutionState, subTaskID string) {
	t.Helper()
	taskID, subTaskID := idgen.New(), idgen.New()
	state = pausedOnPeerCallDelegatedTo(t, store, taskID, subTaskID, storedPeerName)
	if err := holder.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("holder checkpoint: %v", err)
	}
	return state, subTaskID
}

func requireAcknowledgedOnce(t *testing.T, acks, nacks *atomic.Int32) {
	t.Helper()
	if acks.Load() != 1 || nacks.Load() != 0 {
		t.Errorf("cancel acks = %d, nacks = %d, want it acknowledged once", acks.Load(), nacks.Load())
	}
}

func TestCancelArrivingWhileARedeliveredRequestIsLeftToItsCheckpointEndsTheStoredTask(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	state, subTaskID := taskPausedOnAPeerAt(t, store, holder)
	in := survivorHoldingTheRedeliveredRequestOf(t, store, state.TaskID, waitsWithoutLimit)
	var acks, nacks atomic.Int32

	in.redeliver(t, state.ContextID, state.UserProps)
	cancelled := in.cancelArrives(t, &acks, &nacks)
	in.settles(t, cancelled)

	if checkpointStored(t, store, state.TaskID) {
		t.Error("the stored task is still in place after its cancel was answered: it can be taken over and continued")
	}
	if got := cancelledAnswersOn(in.brk, resumedReplyTopic); got != 1 {
		t.Errorf("cancelled answers sent to the caller = %d, want 1", got)
	}
	if got := cancelsSentToPeer(in.brk, storedPeerName, subTaskID); got != 1 {
		t.Errorf("tasks/cancel for the peer call the task waits on sent %d times, want 1: the peer keeps working for a cancelled task", got)
	}
	if got := storedCancelsOf(t, store, state.TaskID); got != 1 {
		t.Errorf("stored cancels for the task = %d, want 1 so a holder that is still alive applies it", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("the survivor called the model %d times for a task it left to its checkpoint", got)
	}
}

func TestCancelArrivingWhileARedeliveredRequestIsTakenUpHereStopsThatRun(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	taskID := idgen.New()
	in := survivorHoldingTheRedeliveredRequestOf(t, store, taskID, waitsWithoutLimit)
	var acks, nacks atomic.Int32
	var cancelled chan struct{}
	in.stopsAfterOneModelCall(&cancelled)
	const replyTo = "test-ns/reply/taken-up-here"

	in.redeliver(t, "ctx-"+taskID, a2a.UserProperties{UserID: "alice", ReplyTo: replyTo, TraceID: "trace-" + taskID})
	cancelled = in.cancelArrives(t, &acks, &nacks)
	in.settles(t, cancelled)

	if got := len(publishedOn(in.brk, replyTo)); got != 1 || cancelledAnswersOn(in.brk, replyTo) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the cancelled one", got)
	}
	if got := len(in.llm.getCalls()); got > 1 {
		t.Errorf("model calls = %d, want the run stopped before it calls the model a second time", got)
	}
	if got := storedCancelsOf(t, store, taskID); got != 0 {
		t.Errorf("stored cancels for the task = %d, want none: the task runs here and its cancel was settled here", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
}

var storedRowsOfATaskTakenUpAgain = []struct {
	name          string
	rows          []session.Message
	callsTheModel bool
}{
	{"it continues from its stored turns", []session.Message{
		{Role: "user", Content: "delegate this"},
		{Role: "assistant", ToolCalls: []session.ToolCall{{ID: "c1", Name: "memory_search", Arguments: "{}"}}},
		{Role: "tool", Content: "nothing found", ToolCallResult: session.ToolCallResult{ToolCallID: "c1", ToolName: "memory_search"}},
	}, true},
	{"it runs again after a failure", []session.Message{
		{Role: "user", Content: "delegate this"},
		{Role: "assistant", Content: failedTaskMarkerContent},
	}, true},
	{"it publishes its stored final answer again", []session.Message{
		{Role: "user", Content: "delegate this"},
		{Role: "assistant", Content: "the stored answer", RunFacts: &session.RunFacts{Final: true}},
	}, false},
}

func TestCancelArrivingWhileARedeliveredRequestWithStoredTurnsIsTakenUpHereIsSettledHere(t *testing.T) {
	t.Parallel()
	for _, tc := range storedRowsOfATaskTakenUpAgain {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			taskID := idgen.New()
			state := pausedOnPeerCall(t, store, taskID, idgen.New())
			storeOwnRows(t, store, state, tc.rows...)
			in := survivorHoldingTheRedeliveredRequestOf(t, store, taskID, waitsWithoutLimit)
			var acks, nacks atomic.Int32
			var cancelled chan struct{}
			in.stopsAfterOneModelCall(&cancelled)

			in.redeliver(t, state.ContextID, state.UserProps)
			cancelled = in.cancelArrives(t, &acks, &nacks)
			in.settles(t, cancelled)

			if got := len(publishedOn(in.brk, resumedReplyTopic)); got != 1 {
				t.Errorf("answers sent to the caller = %d, want 1", got)
			}
			if tc.callsTheModel {
				if got := cancelledAnswersOn(in.brk, resumedReplyTopic); got != 1 {
					t.Errorf("cancelled answers sent to the caller = %d, want 1 for a run stopped during its model call", got)
				}
				if got := len(in.llm.getCalls()); got > 1 {
					t.Errorf("model calls = %d, want the run stopped before it calls the model a second time", got)
				}
			}
			if got := storedCancelsOf(t, store, taskID); got != 0 {
				t.Errorf("stored cancels for the task = %d, want none: the task runs here and its cancel was settled here", got)
			}
			requireAcknowledgedOnce(t, &acks, &nacks)
		})
	}
}

func TestCancelArrivingWhileARedeliveredRequestEndsWithoutBeingTakenUpIsLeftForTheHolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		endsBefore func(*Agent)
		answer     string
	}{
		{"its checkpoint cannot be read", theHeldReadFails, "checkpoint error"},
		{"its session cannot be read", sessionReadFailsWhileHeld, "session error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			taskID := idgen.New()
			in := survivorHoldingTheRedeliveredRequestOf(t, store, taskID, waitsWithoutLimit, tc.endsBefore)
			var acks, nacks atomic.Int32
			replyTo := "test-ns/reply/" + taskID

			in.redeliver(t, "ctx-"+taskID, a2a.UserProperties{UserID: "alice", ReplyTo: replyTo, TraceID: "trace-" + taskID})
			cancelled := in.cancelArrives(t, &acks, &nacks)
			in.settles(t, cancelled)

			if got := storedCancelsOf(t, store, taskID); got != 1 {
				t.Errorf("stored cancels for the task = %d, want 1 so the AWE that holds it applies the cancel", got)
			}
			if got := cancelledAnswersOn(in.brk, replyTo); got != 0 {
				t.Errorf("cancelled answers sent to the caller = %d, want none from an AWE that did not take the task up", got)
			}
			answers := publishedOn(in.brk, replyTo)
			if len(answers) != 1 || !strings.Contains(errorMessageOf(answers[0].payload), tc.answer) {
				t.Errorf("answers sent to the caller = %d, want the one %q of the request that ended", len(answers), tc.answer)
			}
			requireAcknowledgedOnce(t, &acks, &nacks)
		})
	}
}

func TestCancelThatOutwaitsARedeliveredRequestEndsItsStoredTaskAndStopsTheRequest(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	state, subTaskID := taskPausedOnAPeerAt(t, store, holder)
	in := survivorHoldingTheRedeliveredRequestOf(t, store, state.TaskID, waitsBriefly)
	var acks, nacks atomic.Int32

	in.redeliver(t, state.ContextID, state.UserProps)
	in.cancelIsHandled(t, &acks, &nacks)

	if checkpointStored(t, store, state.TaskID) {
		t.Error("the stored task is still in place after its cancel was answered: it can be taken over and continued")
	}
	if got := cancelsSentToPeer(in.brk, storedPeerName, subTaskID); got != 1 {
		t.Errorf("tasks/cancel for the peer call the task waits on sent %d times, want 1", got)
	}
	if got := storedCancelsOf(t, store, state.TaskID); got != 1 {
		t.Errorf("stored cancels for the task = %d, want 1 so a holder that is still alive applies it", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
	select {
	case <-in.handled:
	case <-time.After(5 * time.Second):
		t.Fatal("the redelivered request was not stopped: it is still held where it stalled")
	}
	if got := len(publishedOn(in.brk, resumedReplyTopic)); got != 1 || cancelledAnswersOn(in.brk, resumedReplyTopic) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the one cancelled answer, also after the stopped request ended", got)
	}
	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("the survivor called the model %d times for a cancelled task", got)
	}
}

func TestCancelThatOutwaitsARedeliveredRequestStopsItAsSoonAsTheStoredTaskIsTaken(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	holder, _, _ := replicaOf(t, store, "holder")
	state, _ := taskPausedOnAPeerAt(t, store, holder)
	in := survivorHoldingTheRedeliveredRequestOf(t, store, state.TaskID, waitsBriefly)
	modelCalled := make(chan struct{})
	reportModelCall := sync.OnceFunc(func() { close(modelCalled) })
	in.llm.setPreCallHook(func(int) { reportModelCall() })
	in.answers.beforeItGoesOut = func() {
		in.held.letGo()
		select {
		case <-in.handled:
		case <-modelCalled:
		case <-time.After(5 * time.Second):
		}
	}
	var acks, nacks atomic.Int32

	in.redeliver(t, state.ContextID, state.UserProps)
	in.cancelIsHandled(t, &acks, &nacks)
	in.requestEnds(t)

	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("model calls = %d, want none: the request went on after the cancel had taken the stored task and found no checkpoint", got)
	}
	if got := len(publishedOn(in.brk, resumedReplyTopic)); got != 1 || cancelledAnswersOn(in.brk, resumedReplyTopic) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the one cancelled answer", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
}

func TestARequestStoppedWithoutAnsweringHasItsAnswerClaimedBeforeItIsStopped(t *testing.T) {
	t.Parallel()
	stopped, couldStillAnswer := false, false
	entry := &activeTaskEntry{publishOnce: &sync.Once{}}
	entry.cancel = func() {
		stopped = true
		entry.publishOnce.Do(func() { couldStillAnswer = true })
	}

	entry.stopWithoutAnswering(slog.New(slog.DiscardHandler))

	if !stopped {
		t.Error("the request was not stopped")
	}
	if couldStillAnswer {
		t.Error("the request was stopped while it could still send its own answer")
	}
}

func TestCancelThatOutwaitsARedeliveredRequestWithNoStoredTaskAnswersAndStopsTheRequest(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	taskID := idgen.New()
	in := survivorHoldingTheRedeliveredRequestOf(t, store, taskID, waitsBriefly)
	var acks, nacks atomic.Int32
	const replyTo = "test-ns/reply/never-settles"

	in.redeliver(t, "ctx-"+taskID, a2a.UserProperties{UserID: "alice", ReplyTo: replyTo, TraceID: "trace-" + taskID})
	in.cancelIsHandled(t, &acks, &nacks)

	if got := storedCancelsOf(t, store, taskID); got != 1 {
		t.Errorf("stored cancels for the task = %d, want 1: this AWE cannot rule out that the task runs on another one", got)
	}
	requireAcknowledgedOnce(t, &acks, &nacks)
	select {
	case <-in.handled:
	case <-time.After(5 * time.Second):
		t.Fatal("the redelivered request was not stopped: it is still held where it stalled")
	}
	if got := len(publishedOn(in.brk, replyTo)); got != 1 || cancelledAnswersOn(in.brk, replyTo) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the one cancelled answer, also after the stopped request ended", got)
	}
	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("the survivor called the model %d times for a task that was cancelled before it started", got)
	}
}

func TestCancelThatOutwaitsARedeliveredRequestOfATaskPausedHereCancelsThePausedTaskAndStopsTheRequest(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	taskID, subTaskID := idgen.New(), idgen.New()
	in := survivorHoldingTheRedeliveredRequestOf(t, store, taskID, waitsBriefly)
	state := pausedOnPeerCall(t, store, taskID, subTaskID)
	if err := in.survivor.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save: %v", err)
	}
	in.survivor.pausedTasks.Store(state)
	in.survivor.peerRouter.Register(subTaskID, "status", taskID, in.survivor.cfg.Name, "peer", "tc-1", "", "", "", time.Hour)
	in.survivor.seqGen.Next(taskID)
	var acks, nacks atomic.Int32

	in.redeliver(t, state.ContextID, state.UserProps)
	in.cancelIsHandled(t, &acks, &nacks)

	requireAcknowledgedOnce(t, &acks, &nacks)
	if in.survivor.pausedTasks.Load(taskID) != nil {
		t.Error("the task is still paused here after its cancel was handled")
	}
	if got := storedCancelsOf(t, store, taskID); got != 0 {
		t.Errorf("stored cancels for the task = %d, want none: the task was paused here and its cancel was settled here", got)
	}
	select {
	case <-in.handled:
	case <-time.After(5 * time.Second):
		t.Fatal("the redelivered request was not stopped: once it goes on it finds no checkpoint and runs the cancelled task")
	}
	if got := len(publishedOn(in.brk, resumedReplyTopic)); got != 1 || cancelledAnswersOn(in.brk, resumedReplyTopic) != 1 {
		t.Errorf("answers sent to the caller = %d, want only the one cancelled answer, also after the stopped request ended", got)
	}
	if checkpointStored(t, store, taskID) {
		t.Error("the cancelled task's checkpoint is still stored")
	}
	if got := len(in.llm.getCalls()); got != 0 {
		t.Errorf("the survivor called the model %d times for a cancelled task", got)
	}
}

func TestCancelThatOutwaitsARedeliveredRequestLeavesAStoredTaskItCannotEndToTheStoredCancel(t *testing.T) {
	t.Parallel()
	answeringElsewhere := func(t *testing.T, store session.Store, holder *Agent) *TaskExecutionState {
		return markAnsweringAndDie(t, holder, store)
	}
	pausedElsewhere := func(t *testing.T, store session.Store, holder *Agent) *TaskExecutionState {
		state, _ := taskPausedOnAPeerAt(t, store, holder)
		return state
	}
	unreadableElsewhere := func(t *testing.T, store session.Store, holder *Agent) *TaskExecutionState {
		state := pausedElsewhere(t, store, holder)
		if err := store.SaveCheckpoint(t.Context(), &session.TaskCheckpoint{
			TaskID: state.TaskID, AppName: "test-agent", AgentName: "test-agent", UserID: state.UserProps.UserID,
			SessionID: state.EffectiveSessionID, PendingCount: 1, State: []byte("not a checkpoint this build can read"),
			OwnerID: heldOwner(t, store, state.TaskID),
		}); err != nil {
			t.Fatalf("overwrite the checkpoint: %v", err)
		}
		return state
	}
	for _, tc := range []struct {
		name   string
		stored func(*testing.T, session.Store, *Agent) *TaskExecutionState
		fails  func(*Agent)
	}{
		{"the task is already being answered", answeringElsewhere, nothingElseFails},
		{"the checkpoint is one this build cannot read", unreadableElsewhere, nothingElseFails},
		{"the cancel cannot read the checkpoint", pausedElsewhere, theCancelCannotReadTheCheckpoint},
		{"the cancel cannot be stored at first", pausedElsewhere, theCancelCannotBeStoredAtFirst},
		{"the checkpoint cannot be taken at first", pausedElsewhere, theCheckpointCannotBeTakenAtFirst},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			holder, _, holderBrk := replicaOf(t, store, "holder")
			state := tc.stored(t, store, holder)
			in := survivorHoldingTheRedeliveredRequestOf(t, store, state.TaskID, waitsBriefly, tc.fails)
			var acks, nacks atomic.Int32

			in.redeliver(t, state.ContextID, state.UserProps)
			in.cancelIsHandled(t, &acks, &nacks)

			if got := storedCancelsOf(t, store, state.TaskID); got != 1 {
				t.Errorf("stored cancels for the task = %d, want 1 so the AWE that holds it applies the cancel", got)
			}
			requireAcknowledgedOnce(t, &acks, &nacks)
			if in.held.heldRequestIsStopped() {
				t.Error("the redelivered request was stopped although the cancel did not end the stored task")
			}
			in.requestEnds(t)
			if !checkpointStored(t, store, state.TaskID) {
				t.Error("the stored task is gone although the cancel could not end it")
			}
			if got := len(publishedOn(in.brk, resumedReplyTopic)) + len(publishedOn(holderBrk, resumedReplyTopic)); got != 0 {
				t.Errorf("answers sent to the caller = %d, want none from this AWE: the task's holder answers", got)
			}
			if got := in.cancelsSentToAnAgent(); got != 0 {
				t.Errorf("tasks/cancel sent to an agent %d times for a stored task the cancel did not end", got)
			}
			if !strings.Contains(in.logs.String(), "leaving it to the checkpoint") {
				t.Error("the redelivered request was stopped; want it left running to find its checkpoint")
			}
		})
	}
}

func TestRedeliveryDecisionTellsACancelWhetherTheTaskRunsHere(t *testing.T) {
	t.Parallel()
	settledAs := func(outcomes ...bool) func() *redeliveryDecision {
		return func() *redeliveryDecision {
			d := newRedeliveryDecision()
			for _, runsHere := range outcomes {
				d.settle(runsHere)
			}
			return d
		}
	}
	for _, tc := range []struct {
		name     string
		decision func() *redeliveryDecision
		patience time.Duration
		want     redeliveryOutcome
	}{
		{"a request that was not redelivered", func() *redeliveryDecision { return nil }, time.Hour, takenUpHere},
		{"a redelivered request taken up here", settledAs(true), time.Hour, takenUpHere},
		{"a redelivered request left to its checkpoint", settledAs(false), time.Hour, notTakenUpHere},
		{"a redelivered request that ended after it was left to its checkpoint", settledAs(false, true), time.Hour, notTakenUpHere},
		{"a redelivered request that ended after it was taken up here", settledAs(true, false), time.Hour, takenUpHere},
		{"a redelivered request that settled just as the wait ran out", settledAs(false), 0, notTakenUpHere},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.decision().within(tc.patience); got != tc.want {
				t.Errorf("outcome = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCancelWaitsFiveSecondsByDefaultForARedeliveredRequestToSettle(t *testing.T) {
	t.Parallel()
	patience := (&Agent{}).redeliveryDecisionPatience()
	if patience != 5*time.Second {
		t.Fatalf("default wait = %s, want 5s", patience)
	}
	if told := (&Agent{redeliveryDecisionWait: time.Minute}).redeliveryDecisionPatience(); told != time.Minute {
		t.Errorf("wait of an agent told to wait a minute = %s, want 1m", told)
	}
	t.Run("and gives up when it has not settled", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			got := newRedeliveryDecision().within(patience)
			if got != undecidedInTime || time.Since(started) != patience {
				t.Errorf("outcome = %v after %s, want undecided after %s", got, time.Since(started), patience)
			}
		})
	})
	t.Run("and stops waiting the moment it settles", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			started := time.Now()
			d := newRedeliveryDecision()
			time.AfterFunc(3*time.Second, func() { d.settle(false) })
			got := d.within(patience)
			if got != notTakenUpHere || time.Since(started) != 3*time.Second {
				t.Errorf("outcome = %v after %s, want not taken up here after 3s", got, time.Since(started))
			}
		})
	})
}
