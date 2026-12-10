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
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/structured"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type taskSessionKind struct {
	name         string
	apply        func(*TaskExecutionState)
	wantKept     bool
	wantRecorded bool
}

func taskSessionKinds() []taskSessionKind {
	return []taskSessionKind{
		{"chat", func(*TaskExecutionState) {}, true, true},
		{"run-based", func(s *TaskExecutionState) { s.IsRunBased = true }, false, false},
		{"run-based that keeps its session", func(s *TaskExecutionState) { s.IsRunBased, s.KeepsRunSession = true, true }, true, false},
		{"structured", func(s *TaskExecutionState) {
			s.StructuredCtx = &structured.Context{Request: &a2a.StructuredInvocationRequest{WorkflowName: "wf", NodeID: "step_1"}}
		}, false, false},
		{"eval trial", func(s *TaskExecutionState) { s.UserProps.ClientID = a2a.EvalGatewayID }, false, false},
	}
}

func sessionKept(t *testing.T, store session.Store, state *TaskExecutionState) bool {
	t.Helper()
	sess, err := store.Get(t.Context(), "test-agent", state.UserProps.UserID, state.EffectiveSessionID)
	if err != nil {
		t.Fatalf("get session: %v", err)
	}
	return sess != nil
}

func learningMemory(memory *agentmemory.Service) func(*Agent) {
	return func(a *Agent) {
		a.cfg.AgentMemory = &AgentMemoryConfig{Enabled: true, Pipeline: AgentMemoryPipelineConfig{Background: true}}
		svc := a.svc.(*mockServices)
		svc.agentMemory = memory
		svc.featureRegistry.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	}
}

func recordedForDistillation(t *testing.T, memory *agentmemory.Service, userID string) bool {
	t.Helper()
	recorded, err := memory.Watermarks().UserSessions(t.Context(), agentmemory.SessionQuery{AgentName: "test-agent", UserID: userID, AnyProject: true, Limit: 10})
	if err != nil {
		t.Fatalf("UserSessions: %v", err)
	}
	return len(recorded) > 0
}

func TestAFinishedTaskDeletesOnlyAPerTaskSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		clientID string
		metadata map[string]any
		wantLeft int
	}{
		{"chat", "web-1", nil, 1},
		{"run-based", "web-1", map[string]any{"sessionBehavior": "RUN_BASED"}, 0},
		{"run-based that keeps its session", "web-1", map[string]any{"sessionBehavior": "RUN_BASED", a2a.MetadataKeepsRunSession: true}, 1},
		{"run-based that does not keep its session", "web-1", map[string]any{"sessionBehavior": "RUN_BASED", a2a.MetadataKeepsRunSession: false}, 0},
		{"run-based whose keep is not a boolean", "web-1", map[string]any{"sessionBehavior": "RUN_BASED", a2a.MetadataKeepsRunSession: "true"}, 0},
		{"eval trial", a2a.EvalGatewayID, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "the answer", FinishReason: "stop"})
			agent.svc.(*mockServices).brk = newMockBroker()
			store := newSQLiteSessionStore(t)
			agent.svc.(*mockServices).sessions = store
			taskID := idgen.New()

			resp, err := agent.HandleTask(t.Context(), taskID, a2a.Message{
				Kind: "message", MessageID: "m1", Role: a2a.RoleUser,
				Parts: []a2a.Part{a2a.NewTextPart("answer me")}, ContextID: taskID,
				Metadata: tc.metadata,
			}, a2a.UserProperties{Timestamp: time.Now().UnixMilli(), ClientID: tc.clientID, UserID: quietUserID})
			if err != nil || resp == nil {
				t.Fatalf("HandleTask = %v, %v; want an answer", resp, err)
			}

			sessions, err := store.ListSessions(t.Context(), agent.cfg.Name, quietUserID)
			if err != nil {
				t.Fatalf("list sessions: %v", err)
			}
			if len(sessions) != tc.wantLeft {
				t.Errorf("sessions left = %d, want %d: a run-based task or an evaluation trial ends with its session", len(sessions), tc.wantLeft)
			}
		})
	}
}

func TestARunBasedTaskThatKeepsItsSessionContinuesTheConversation(t *testing.T) {
	t.Parallel()
	agent, mock, _ := newTestAgent(&llm.ChatResponse{Content: "first answer", FinishReason: "stop"}, &llm.ChatResponse{Content: "second answer", FinishReason: "stop"})
	agent.svc.(*mockServices).brk = newMockBroker()
	store := newSQLiteSessionStore(t)
	agent.svc.(*mockServices).sessions = store
	threadSession := idgen.New()
	for _, text := range []string{"order 1042 was delayed", "order 1042 shipped"} {
		resp, err := agent.HandleTask(t.Context(), idgen.New(), a2a.Message{
			Kind: "message", MessageID: idgen.New(), Role: a2a.RoleUser,
			Parts: []a2a.Part{a2a.NewTextPart(text)}, ContextID: threadSession,
			Metadata: map[string]any{"sessionBehavior": "RUN_BASED", a2a.MetadataKeepsRunSession: true},
		}, a2a.UserProperties{Timestamp: time.Now().UnixMilli(), ClientID: "web-1", UserID: quietUserID})
		if err != nil || resp == nil {
			t.Fatalf("HandleTask = %v, %v; want an answer", resp, err)
		}
	}
	if sess, err := store.Get(t.Context(), agent.cfg.Name, quietUserID, threadSession); err != nil || sess == nil {
		t.Fatalf("thread session = %v, %v; want it kept after both runs", sess, err)
	}
	calls := mock.getCalls()
	if len(calls) != 2 {
		t.Fatalf("model calls = %d, want 2", len(calls))
	}
	var seen []string
	for _, m := range calls[1].Messages {
		seen = append(seen, m.Content)
	}
	if joined := strings.Join(seen, "\n"); !strings.Contains(joined, "order 1042 was delayed") || !strings.Contains(joined, "first answer") {
		t.Errorf("the second run's model call did not carry the first run of its thread: %q", seen)
	}
}

func TestATaskResumedOnAnotherReplicaDeletesOnlyAPerTaskSession(t *testing.T) {
	t.Parallel()
	for _, kind := range taskSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
			owner, _, _ := replicaOf(t, store, "owner")
			survivor, survivorLLM, survivorBrk := replicaOf(t, store, "survivor", learningMemory(memory))
			taskID, subTaskID := idgen.New(), idgen.New()
			state := pausedOnPeerCall(t, store, taskID, subTaskID)
			state.UserProps.Channel = "webui"
			kind.apply(state)
			if err := owner.checkpoints.save(context.Background(), state); err != nil {
				t.Fatalf("owner checkpoint: %v", err)
			}
			loseOwner(t, store, state, 1)

			survivor.peerRouter.HandleResponse(subTaskID, peerReplyMessage(t, "peer finished the work"))

			assertResumedToCompletion(t, survivor, survivorLLM, survivorBrk, taskID, "peer finished the work")
			if kept := sessionKept(t, store, state); kept != kind.wantKept {
				t.Errorf("session kept = %v, want %v", kept, kind.wantKept)
			}
			if recorded := recordedForDistillation(t, memory, state.UserProps.UserID); recorded != kind.wantRecorded {
				t.Errorf("recorded for distillation = %v, want %v: a per-task or run session is never distilled", recorded, kind.wantRecorded)
			}
		})
	}
}

func TestACancelledPausedTaskDeletesOnlyAPerTaskSession(t *testing.T) {
	t.Parallel()
	for _, kind := range taskSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			store := session.NewMemoryStore()
			owner, _, ownerBrk := replicaOf(t, store, "owner")
			taskID, subTaskID := idgen.New(), idgen.New()
			state := pausedOnPeerCall(t, store, taskID, subTaskID)
			kind.apply(state)
			if err := owner.checkpoints.save(context.Background(), state); err != nil {
				t.Fatalf("owner checkpoint: %v", err)
			}
			owner.pausedTasks.Store(state)

			cancelOnTheWire(owner, taskID)

			if !waitUntil(func() bool { return replyOnTopic(ownerBrk, resumedReplyTopic) != nil }) {
				t.Fatal("the cancelled task published no answer")
			}
			if kept := sessionKept(t, store, state); kept != kind.wantKept {
				t.Errorf("session kept = %v, want %v", kept, kind.wantKept)
			}
		})
	}
}

func TestTakeoverOfAnAnsweringTaskDeletesOnlyAPerTaskSession(t *testing.T) {
	t.Parallel()
	for _, kind := range taskSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			store, db := newSQLiteCheckpointStore(t)
			owner, _, _ := replicaOf(t, store, "owner")
			successor, _, successorBrk := replicaOf(t, store, "successor")
			ctx := t.Context()

			state := pauseOnPeer(t, owner, store)
			kind.apply(state)
			if err := owner.checkpoints.save(ctx, state); err != nil {
				t.Fatalf("save: %v", err)
			}
			resp := buildCancelledResponse(state.TaskID, state.ContextID, owner.cfg.Name, state.usageSnapshot(), &state.usageFacts)
			if !owner.checkpoints.markAnswering(ctx, state, owner.finalMessageFor(resp, state, owner.logger)) {
				t.Fatal("the owner could not mark its own row answering")
			}
			owner.pausedTasks.Delete(state.TaskID)

			silenceOwner(t, db, state.TaskID, checkpointTakeoverAfter+time.Second)
			successor.resumeAbandonedCheckpoints(ctx, time.Now())

			if got := publishedOn(successorBrk, resumedReplyTopic); len(got) != 1 {
				t.Fatalf("the successor published %d answers, want the stored one", len(got))
			}
			if kept := sessionKept(t, store, state); kept != kind.wantKept {
				t.Errorf("session kept = %v, want %v", kept, kind.wantKept)
			}
		})
	}
}

func TestAHolderThatLostItsTaskLeavesTheSessionToTheSuccessorOnCancel(t *testing.T) {
	t.Parallel()
	for _, kind := range taskSessionKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			store, _ := newSQLiteCheckpointStore(t)
			owner, _, _ := replicaOf(t, store, "owner")
			state := pauseOnPeer(t, owner, store)
			kind.apply(state)
			if err := owner.checkpoints.save(t.Context(), state); err != nil {
				t.Fatalf("save: %v", err)
			}
			owner.checkpoints.recordResult(t.Context(), state.TaskID, state.PendingCalls["tc-1"], tool.OK("answer"))
			if cp, err := takeOver(t, store, state.TaskID, "successor"); err != nil || cp == nil {
				t.Fatalf("setup: the successor did not take the task over: %v, %v", cp, err)
			}

			owner.cancelPausedTask(state, cancelFromElsewhere)

			if cp, _ := store.GetCheckpoint(t.Context(), state.TaskID); cp != nil {
				t.Fatal("the cancel left the successor's row; the held-elsewhere branch did not cancel it")
			}
			if !sessionKept(t, store, state) {
				t.Error("a holder that lost its task deleted the session the successor may still be writing")
			}
		})
	}
}

func TestAPerTaskSessionIsDeletedOnlyAfterItsRequestIsAcknowledged(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		clientID string
		wantLeft int
	}{
		{"chat", "web-1", 1},
		{"eval trial", a2a.EvalGatewayID, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newTestAgent(&llm.ChatResponse{Content: "the answer", FinishReason: "stop"})
			agent.svc.(*mockServices).brk = newMockBroker()
			store := newSQLiteSessionStore(t)
			agent.svc.(*mockServices).sessions = store
			taskID := idgen.New()
			sessionsNow := func() int {
				sessions, err := store.ListSessions(context.Background(), agent.cfg.Name, quietUserID)
				if err != nil {
					t.Errorf("list sessions: %v", err)
				}
				return len(sessions)
			}
			message := a2a.Message{Kind: "message", MessageID: "m1", Role: a2a.RoleUser, Parts: []a2a.Part{a2a.NewTextPart("answer me")}, ContextID: taskID}
			payload, err := json.Marshal(a2a.NewRequest(taskID, "message/send", map[string]any{"message": message}))
			if err != nil {
				t.Fatal(err)
			}
			var req a2a.Request
			if err = json.Unmarshal(payload, &req); err != nil {
				t.Fatal(err)
			}
			sessionsAtAck := -1
			msg := broker.NewDeliveredMessage("delivery-"+taskID, a2a.AgentRequestTopic("test-ns", "test-agent"), payload,
				func() { sessionsAtAck = sessionsNow() }, func() {})
			props := a2a.UserProperties{Timestamp: time.Now().UnixMilli(), ClientID: tc.clientID, UserID: quietUserID, ReplyTo: resumedReplyTopic}
			msg.UserProperties = a2a.EncodeUserProperties(&props)

			agent.processMessage(t.Context(), msg, &req)

			if sessionsAtAck != 1 {
				t.Errorf("sessions when the request was acknowledged = %d, want 1: a pod killed before the acknowledgement must still find the stored answer", sessionsAtAck)
			}
			if left := sessionsNow(); left != tc.wantLeft {
				t.Errorf("sessions after the task = %d, want %d", left, tc.wantLeft)
			}
		})
	}
}

func TestAPerTaskSessionIsDeletedWhenItsTaskEndsMidTurnAndKeptWhenItsRequestIsLeftForRedelivery(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		clientID        string
		duringModelCall func(agent *Agent, taskID string, exitProcess func())
		wantLeft        int
		wantAcked       bool
	}{
		{"chat cancelled", "web-1", cancelTaskOn, 1, true},
		{"eval trial cancelled", a2a.EvalGatewayID, cancelTaskOn, 0, true},
		{"chat panicked", "web-1", panicInTask, 1, true},
		{"eval trial panicked", a2a.EvalGatewayID, panicInTask, 0, true},
		{"eval trial cut by the process exit", a2a.EvalGatewayID, exitProcessDuringTask, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, mock, _ := newTestAgent(&llm.ChatResponse{Content: "the answer", FinishReason: "stop"})
			agent.svc.(*mockServices).brk = newMockBroker()
			store := newSQLiteSessionStore(t)
			agent.svc.(*mockServices).sessions = store
			taskID := idgen.New()
			running, exitProcess := context.WithCancel(t.Context())
			mock.setPreCallHook(func(int) { tc.duringModelCall(agent, taskID, exitProcess) })
			message := a2a.Message{Kind: "message", MessageID: "m1", Role: a2a.RoleUser, Parts: []a2a.Part{a2a.NewTextPart("answer me")}, ContextID: taskID}
			payload, err := json.Marshal(a2a.NewRequest(taskID, "message/send", map[string]any{"message": message}))
			if err != nil {
				t.Fatal(err)
			}
			var req a2a.Request
			if err = json.Unmarshal(payload, &req); err != nil {
				t.Fatal(err)
			}
			acked := false
			msg := broker.NewDeliveredMessage("delivery-"+taskID, a2a.AgentRequestTopic("test-ns", "test-agent"), payload, func() { acked = true }, func() {})
			props := a2a.UserProperties{Timestamp: time.Now().UnixMilli(), ClientID: tc.clientID, UserID: quietUserID, ReplyTo: resumedReplyTopic}
			msg.UserProperties = a2a.EncodeUserProperties(&props)

			agent.processMessage(running, msg, &req)

			if acked != tc.wantAcked {
				t.Errorf("request acknowledged = %v, want %v", acked, tc.wantAcked)
			}
			sessions, err := store.ListSessions(t.Context(), agent.cfg.Name, quietUserID)
			if err != nil {
				t.Fatalf("list sessions: %v", err)
			}
			if len(sessions) != tc.wantLeft {
				t.Errorf("sessions after the task ended = %d, want %d", len(sessions), tc.wantLeft)
			}
			for _, sess := range sessions {
				if marked, _ := sess.Metadata[session.EndsWithTaskMetadataKey].(bool); marked != (tc.clientID == a2a.EvalGatewayID) {
					t.Errorf("session left marked as ending with its task = %v, want %v", marked, tc.clientID == a2a.EvalGatewayID)
				}
			}
		})
	}
}

func cancelTaskOn(agent *Agent, taskID string, _ func()) {
	agent.handleCancelRequest(&a2a.Request{ID: "c1", Params: map[string]any{"id": taskID}})
}

func panicInTask(*Agent, string, func()) {
	panic("a tool bug")
}

func exitProcessDuringTask(agent *Agent, _ string, exitProcess func()) {
	agent.exitingProcess.Store(true)
	exitProcess()
}
