// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/structured"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	artmem "github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const restartTestReplyTo = "test-ns/a2a/v1/gateway/response/gw-1/task-loop"

func lastReplyOn(t *testing.T, brk *mockBroker, topic string) *a2a.Response {
	t.Helper()
	var last *a2a.Response
	for _, m := range brk.getPublished() {
		if m.topic != topic {
			continue
		}
		var resp a2a.Response
		if err := json.Unmarshal(m.payload, &resp); err != nil {
			t.Fatalf("unmarshal reply: %v", err)
		}
		last = &resp
	}
	return last
}

func deliverTask(t *testing.T, agent *Agent, taskID string, redelivered bool) {
	t.Helper()
	req, payload := turnRequest(t, taskID, "run it")
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "alice", ClientID: "gw-1", ReplyTo: restartTestReplyTo, TraceID: idgen.New()})
	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props, Redelivered: redelivered}, req)
}

func TestRedeliveredTaskFailsOnTheDeliveryThatReachesTheRestartLimit(t *testing.T) {
	answer := &llm.ChatResponse{Content: "done", FinishReason: "stop"}
	agent, mock, _ := newTestAgent(answer, answer, answer, answer)
	brk := newMockBroker()
	agent.svc.(*mockServices).brk = brk
	agent.restarts = newRestartCounter(agent.svc.Sessions(), agent.cfg.Name, 3)

	deliverTask(t, agent, "task-loop", false)
	deliverTask(t, agent, "task-loop", true)
	deliverTask(t, agent, "task-loop", true)
	if got := len(mock.getCalls()); got != 3 {
		t.Fatalf("LLM calls after the first delivery and two redeliveries = %d, want 3", got)
	}
	if resp := lastReplyOn(t, brk, restartTestReplyTo); resp == nil || resp.Error != nil {
		t.Fatalf("reply before the limit = %+v, want a normal answer", resp)
	}

	deliverTask(t, agent, "task-loop", true)

	if got := len(mock.getCalls()); got != 3 {
		t.Errorf("LLM calls = %d, want 3: the delivery at the limit must not run the task", got)
	}
	resp := lastReplyOn(t, brk, restartTestReplyTo)
	if resp == nil || resp.Error == nil || resp.Error.Message != restartLimitMessage {
		t.Fatalf("reply at the limit = %+v, want an error saying the task was not run again", resp)
	}
}

func TestAFirstDeliveryIsNotCountedAsARestart(t *testing.T) {
	answer := &llm.ChatResponse{Content: "done", FinishReason: "stop"}
	agent, mock, _ := newTestAgent(answer, answer, answer)
	agent.svc.(*mockServices).brk = newMockBroker()
	agent.restarts = newRestartCounter(agent.svc.Sessions(), agent.cfg.Name, 1)

	deliverTask(t, agent, "task-a", false)
	deliverTask(t, agent, "task-b", false)

	if got := len(mock.getCalls()); got != 2 {
		t.Errorf("LLM calls = %d, want both first deliveries to run under a limit of 1", got)
	}
}

func TestAnAdoptionThatReachesTheRestartLimitFailsTheTaskAndRemovesItsCheckpoint(t *testing.T) {
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "old")
	taker, takerLLM, takerBrk := replicaOf(t, store, "new", restartLimit(adoptionTestLimit))
	withinOwnTakeoverWindow(taker.checkpoints)

	taskID := resolvedCheckpoint(t, store, owner)
	ownerDies(t, store, taskID)
	seedRestarts(t, store, taskID, adoptionTestLimit-1)

	taker.resumeAbandonedCheckpoints(t.Context(), time.Now())

	if !waitUntil(func() bool { return replyOnTopic(takerBrk, resumedReplyTopic) != nil }) {
		t.Fatal("the caller got no reply for a task failed at the restart limit")
	}
	if resp := replyOnTopic(takerBrk, resumedReplyTopic); resp.Error == nil || resp.Error.Message != restartLimitMessage {
		t.Errorf("reply = %+v, want an error saying the task was not run again", resp)
	}
	if got := len(takerLLM.getCalls()); got != 0 {
		t.Errorf("LLM calls = %d, want the task left unrun", got)
	}
	if _, exists, err := store.CheckpointOwner(t.Context(), taskID); err != nil || exists {
		t.Errorf("checkpoint exists = %v (err %v), want it removed so no replica adopts it again", exists, err)
	}
	if taker.pausedTasks.Load(taskID) != nil {
		t.Error("a task failed at the restart limit is still parked")
	}
}

const adoptionTestLimit = 3

func restartLimit(limit int) func(*Agent) {
	return func(a *Agent) {
		a.restarts = newRestartCounter(a.svc.Sessions(), a.cfg.Name, limit)
		a.checkpoints.restarts = a.restarts
	}
}

func seedRestarts(t *testing.T, store session.Store, taskID string, n int) {
	t.Helper()
	for range n {
		if _, err := store.RecordTaskRestart(t.Context(), taskID, "test-agent", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnAdoptionAtTheLimitWhoseAnswerCannotBePublishedKeepsItsCheckpoint(t *testing.T) {
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "old")
	taker, _, takerBrk := replicaOf(t, store, "new", restartLimit(adoptionTestLimit))
	withinOwnTakeoverWindow(taker.checkpoints)
	taskID := resolvedCheckpoint(t, store, owner)
	ownerDies(t, store, taskID)
	seedRestarts(t, store, taskID, adoptionTestLimit-1)
	takerBrk.mu.Lock()
	takerBrk.publishErr = errors.New("broker unavailable")
	takerBrk.mu.Unlock()

	taker.resumeAbandonedCheckpoints(t.Context(), time.Now())

	if _, exists, err := store.CheckpointOwner(t.Context(), taskID); err != nil || !exists {
		t.Fatalf("checkpoint exists = %v (err %v), want it kept so a later attempt can still answer the caller", exists, err)
	}
	takerBrk.mu.Lock()
	takerBrk.publishErr = nil
	takerBrk.mu.Unlock()

	taker.resumeAbandonedCheckpoints(t.Context(), time.Now())

	if resp := replyOnTopic(takerBrk, resumedReplyTopic); resp == nil || resp.Error == nil || resp.Error.Message != restartLimitMessage {
		t.Fatalf("reply after the broker recovered = %+v, want the restart-limit error", resp)
	}
	if _, exists, _ := store.CheckpointOwner(t.Context(), taskID); exists {
		t.Error("checkpoint kept after its answer was published")
	}
}

func TestAnAdoptionAtTheLimitWithNoReplyTopicIsRemoved(t *testing.T) {
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "old")
	taker, takerLLM, takerBrk := replicaOf(t, store, "new", restartLimit(adoptionTestLimit))
	withinOwnTakeoverWindow(taker.checkpoints)
	taskID := idgen.New()
	state := pausedOnPeerCall(t, store, taskID, idgen.New())
	state.UserProps.ReplyTo = ""
	state.ReplyTo = ""
	if err := owner.checkpoints.save(t.Context(), state); err != nil {
		t.Fatalf("save: %v", err)
	}
	owner.checkpoints.recordResult(t.Context(), taskID, state.PendingCalls["tc-1"], tool.OK("the peer answered"))
	ownerDies(t, store, taskID)
	seedRestarts(t, store, taskID, adoptionTestLimit-1)

	taker.resumeAbandonedCheckpoints(t.Context(), time.Now())

	if _, exists, err := store.CheckpointOwner(t.Context(), taskID); err != nil || exists {
		t.Errorf("checkpoint exists = %v (err %v), want it removed", exists, err)
	}
	if got := len(takerLLM.getCalls()); got != 0 {
		t.Errorf("LLM calls = %d, want the task left unrun", got)
	}
	for _, m := range takerBrk.getPublished() {
		if strings.Contains(string(m.payload), taskID) {
			t.Errorf("published on %s for a task with no reply topic", m.topic)
		}
	}
}

func TestARedeliveryFailedAtTheLimitDeletesOnlyAPerTaskSession(t *testing.T) {
	for _, tc := range []struct {
		name     string
		kind     string
		userID   string
		wantLeft int
	}{
		{"run-based", "run-based", "alice", 0},
		{"structured", "structured", "alice", 0},
		{"eval trial", "eval trial", "alice", 0},
		{"chat", "chat", "alice", 1},
		{"run-based anonymous", "run-based", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			left := redeliverAtTheLimit(t, tc.kind, tc.userID)
			if left != tc.wantLeft {
				t.Errorf("sessions left = %d, want %d: only a run-based, structured or evaluation task's own session is deleted", left, tc.wantLeft)
			}
		})
	}
}

func redeliverAtTheLimit(t *testing.T, kind, userID string) int {
	t.Helper()
	agent, mock, store := newTestAgent()
	agent.restarts = newRestartCounter(agent.svc.Sessions(), agent.cfg.Name, 1)

	redeliverATaskOfKind(t, agent, "task-at-limit", kind, userID)

	if got := len(mock.getCalls()); got != 0 {
		t.Fatalf("LLM calls = %d, want the task failed at a limit of 1", got)
	}
	return sessionsLeftIn(store)
}

func sessionsLeftIn(store *memSessionStore) int {
	store.mu.Lock()
	defer store.mu.Unlock()
	return len(store.sessions)
}

func redeliverATaskOfKind(t *testing.T, agent *Agent, taskID, kind, userID string) *mockBroker {
	t.Helper()
	brk := newMockBroker()
	agent.svc.(*mockServices).brk = brk
	if agent.structuredHandler == nil {
		h, err := structured.NewHandler(structured.HandlerConfig{Logger: agent.logger})
		if err != nil {
			t.Fatal(err)
		}
		agent.structuredHandler = h
	}
	msg := newUserMessage("run it")
	clientID := "gw-1"
	switch kind {
	case "run-based":
		msg.Metadata = map[string]any{"sessionBehavior": "RUN_BASED"}
	case "structured":
		msg.Parts = append(msg.Parts, a2a.NewDataPart(map[string]any{"type": "structured_invocation_request", "workflow_name": "wf", "node_id": "step_1"}))
	case "eval trial":
		clientID = a2a.EvalGatewayID
	}
	payload, err := json.Marshal(a2a.NewRequest(taskID, "message/send", map[string]any{"message": msg}))
	if err != nil {
		t.Fatal(err)
	}
	var req a2a.Request
	if err := json.Unmarshal(payload, &req); err != nil {
		t.Fatal(err)
	}
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: userID, ClientID: clientID, ReplyTo: restartTestReplyTo})

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props, Redelivered: true}, &req)
	return brk
}

func TestARestartIsCountedBeforeTheRequestsAttachmentsAreRead(t *testing.T) {
	for _, tc := range []struct {
		name        string
		redelivered bool
		wantSaved   bool
	}{{"first delivery", false, true}, {"redelivery at the limit", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			agent, _, _ := newTestAgent()
			agent.svc.(*mockServices).brk = newMockBroker()
			arts := &artifact.ScopedService{Inner: artmem.New()}
			agent.svc.(*mockServices).arts = arts
			agent.restarts = newRestartCounter(agent.svc.Sessions(), agent.cfg.Name, 1)
			msg := newUserMessage("read the notes")
			msg.ContextID = "ctx-attach"
			msg.Parts = append(msg.Parts, a2a.Part{Kind: "file", File: &a2a.FileContent{
				Name: "notes.txt", MIMEType: "text/plain", Bytes: base64.StdEncoding.EncodeToString([]byte("the notes")),
			}})
			payload, err := json.Marshal(a2a.NewRequest("task-attach", "message/send", map[string]any{"message": msg}))
			if err != nil {
				t.Fatal(err)
			}
			var req a2a.Request
			if err = json.Unmarshal(payload, &req); err != nil {
				t.Fatal(err)
			}
			props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "alice", ClientID: "gw-1", ReplyTo: restartTestReplyTo})

			agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props, Redelivered: tc.redelivered}, &req)

			versions, err := arts.Inner.ListVersions(t.Context(), arts.Resolve("test-agent", "alice", "ctx-attach", "notes.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if saved := len(versions) > 0; saved != tc.wantSaved {
				t.Errorf("attachment saved = %v, want %v: a task failed at its restart limit must not read its attachments first", saved, tc.wantSaved)
			}
		})
	}
}

func TestAnAdoptionFailedAtTheLimitDeletesOnlyAPerTaskSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		runBased   bool
		structured bool
		evalTrial  bool
		wantKept   bool
	}{
		{"run-based", true, false, false, false},
		{"structured", false, true, false, false},
		{"eval trial", false, false, true, false},
		{"chat", false, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := session.NewMemoryStore()
			owner, _, _ := replicaOf(t, store, "old")
			taker, _, _ := replicaOf(t, store, "new", restartLimit(adoptionTestLimit))
			withinOwnTakeoverWindow(taker.checkpoints)
			taskID := idgen.New()
			state := pausedOnPeerCall(t, store, taskID, idgen.New())
			state.IsRunBased = tc.runBased
			if tc.structured {
				state.StructuredCtx = &structured.Context{Request: &a2a.StructuredInvocationRequest{WorkflowName: "wf", NodeID: "step_1"}}
			}
			if tc.evalTrial {
				state.UserProps.ClientID = a2a.EvalGatewayID
			}
			if err := owner.checkpoints.save(t.Context(), state); err != nil {
				t.Fatalf("save: %v", err)
			}
			owner.checkpoints.recordResult(t.Context(), taskID, state.PendingCalls["tc-1"], tool.OK("the peer answered"))
			ownerDies(t, store, taskID)
			seedRestarts(t, store, taskID, adoptionTestLimit-1)

			taker.resumeAbandonedCheckpoints(t.Context(), time.Now())

			if _, exists, _ := store.CheckpointOwner(t.Context(), taskID); exists {
				t.Fatal("checkpoint kept, want the task failed at its restart limit")
			}
			sess, err := store.Get(t.Context(), "test-agent", state.UserProps.UserID, state.EffectiveSessionID)
			if err != nil {
				t.Fatal(err)
			}
			if kept := sess != nil; kept != tc.wantKept {
				t.Errorf("session kept = %v, want %v: only a run-based, structured or evaluation task's own session is deleted", kept, tc.wantKept)
			}
		})
	}
}

func TestARedeliveredTaskWithAStoredAnswerRepublishesItWithoutCountingARestart(t *testing.T) {
	agent, mock, store := newContinuingAgent(t)
	brk := newMockBroker()
	agent.svc.(*mockServices).brk = brk
	agent.restarts = newRestartCounter(agent.svc.Sessions(), agent.cfg.Name, 2)
	seedTaskRows(t, agent, store,
		session.Message{Role: "user", Content: "make me a report"},
		session.Message{Role: "assistant", Content: "the stored report", RunFacts: &session.RunFacts{Final: true, Answer: "the stored report"}},
	)
	seedRestarts(t, agent.svc.Sessions(), continuedTaskID, 1)
	req, payload := turnRequest(t, continuedTaskID, "make me a report")
	props := a2a.EncodeUserProperties(&a2a.UserProperties{Timestamp: 1, UserID: "user-1", ClientID: "user-1", ReplyTo: restartTestReplyTo})

	agent.processMessage(t.Context(), &broker.Message{Payload: payload, UserProperties: props, Redelivered: true}, req)

	if got := len(mock.getCalls()); got != 0 {
		t.Errorf("LLM calls = %d, want the stored answer republished", got)
	}
	if resp := lastReplyOn(t, brk, restartTestReplyTo); resp == nil || resp.Error != nil {
		t.Errorf("reply = %+v, want the stored answer, not the restart-limit error", resp)
	}
	if got, _ := agent.svc.Sessions().RecordTaskRestart(t.Context(), continuedTaskID, "test-agent", time.Now()); got != 2 {
		t.Errorf("next restart = %d, want 2: republishing a stored answer is not a restart", got)
	}
}

func TestInitTakesTheRestartLimitFromTheAgentConfig(t *testing.T) {
	for _, tc := range []struct {
		configured int
		wantLimit  int
	}{{2, 2}, {7, 7}, {0, 0}, {-1, 0}} {
		agent := New(AgentConfig{Name: "test-agent", Model: "test-model", Namespace: "test-ns", MaxMessageRedelivery: tc.configured})
		svc := newMockServices(newMockLLM(), session.NewMemoryStore())
		svc.featureRegistry = durableResumeRegistry(true)
		agent.svc = svc
		if err := agent.Init(t.Context(), nil, svc); err != nil {
			t.Fatal(err)
		}
		if agent.checkpoints == nil {
			t.Fatal("expected durable resume to be enabled")
		}
		if agent.checkpoints.restarts != agent.restarts {
			t.Errorf("max_message_redelivery %d: the checkpointer does not share the agent's restart counter, so a pause would not start the count again", tc.configured)
		}
		got := 0
		if agent.restarts != nil {
			got = agent.restarts.limit
		}
		if got != tc.wantLimit {
			t.Errorf("max_message_redelivery %d: restart limit = %d, want %d (0 = unlimited, no counter)", tc.configured, got, tc.wantLimit)
		}
		if q := redeliveryLimit(tc.configured); int(q) != tc.wantLimit {
			t.Errorf("max_message_redelivery %d: queue limit = %d, want the same %d as the restart limit", tc.configured, q, tc.wantLimit)
		}
	}
}

func TestARedeliveryLeftToItsCheckpointIsNotCountedAsARestart(t *testing.T) {
	store := session.NewMemoryStore()
	owner, _, _ := replicaOf(t, store, "old")
	other, otherLLM, _ := replicaOf(t, store, "new", restartLimit(adoptionTestLimit))
	taskID := resolvedCheckpoint(t, store, owner)

	deliverTask(t, other, taskID, true)

	if got := len(otherLLM.getCalls()); got != 0 {
		t.Fatalf("LLM calls = %d, want the redelivered copy left to the checkpoint", got)
	}
	if got, _ := store.RecordTaskRestart(t.Context(), taskID, "test-agent", time.Now()); got != 1 {
		t.Errorf("next restart = %d, want 1: a redelivery that did not run the task must not count, or the adoption that follows counts the same crash twice", got)
	}
}

func TestPausingClearsOnlyARestartCountThisProcessRecorded(t *testing.T) {
	store := session.NewMemoryStore()
	replica, _, _ := replicaOf(t, store, "only", restartLimit(adoptionTestLimit))
	ctx := t.Context()

	counted := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	replica.restarts.exhausted(ctx, counted.TaskID, slog.New(slog.DiscardHandler))
	replica.restarts.exhausted(ctx, counted.TaskID, slog.New(slog.DiscardHandler))
	if err := replica.checkpoints.save(ctx, counted); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got, _ := store.RecordTaskRestart(ctx, counted.TaskID, "test-agent", time.Now()); got != 1 {
		t.Errorf("restart after a pause = %d, want the count started again at 1", got)
	}

	other := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	if _, err := store.RecordTaskRestart(ctx, other.TaskID, "test-agent", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := replica.checkpoints.save(ctx, other); err != nil {
		t.Fatalf("save: %v", err)
	}
	if got, _ := store.RecordTaskRestart(ctx, other.TaskID, "test-agent", time.Now()); got != 2 {
		t.Errorf("restart = %d, want 2: a pause must not clear a count this process never recorded", got)
	}
}

type failingRestartStore struct{ session.Store }

func (failingRestartStore) RecordTaskRestart(context.Context, string, string, time.Time) (int, error) {
	return 0, errors.New("database unavailable")
}

func (failingRestartStore) ClearTaskRestarts(context.Context, string) error {
	return errors.New("database unavailable")
}

func TestARestartThatCannotBeRecordedStillRuns(t *testing.T) {
	counter := newRestartCounter(failingRestartStore{Store: session.NewMemoryStore()}, "test-agent", 1)

	if counter.exhausted(t.Context(), "task-a", slog.New(slog.DiscardHandler)) {
		t.Error("a restart the store could not record must run, not fail the task")
	}
	counter.counted.Store("task-a", struct{}{})
	counter.clear(t.Context(), "task-a", slog.New(slog.DiscardHandler))
	if _, still := counter.counted.Load("task-a"); still {
		t.Error("a failed clear must still forget the task in memory")
	}
}

func TestRestartLimitFollowsTheQueueRedeliveryLimit(t *testing.T) {
	store := session.NewMemoryStore()
	if c := newRestartCounter(nil, "a", 3); c != nil {
		t.Error("an agent without a session store must have no restart counter")
	}
	if c := newRestartCounter(store, "a", 0); c != nil {
		t.Error("max_message_redelivery 0 leaves redelivery unlimited, so it must have no restart counter")
	}
	if got := newRestartCounter(store, "a", 2).limit; got != 2 {
		t.Errorf("limit = %d, want the configured 2", got)
	}
	var none *restartCounter
	if none.exhausted(t.Context(), "t", slog.New(slog.DiscardHandler)) {
		t.Error("a nil counter must never fail a task")
	}
	none.clear(t.Context(), "t", slog.New(slog.DiscardHandler))
	none.forget("t")
}
