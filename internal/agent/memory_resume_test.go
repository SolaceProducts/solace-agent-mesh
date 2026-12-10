// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/structured"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	resumedMemoryUser  = "user-1"
	resumedPlatformRow = "0192e3a4-5b6c-7d8e-9f01-23456789abcd"
)

type resumedMemoryFixture struct {
	agent  *Agent
	model  *mockLLM
	memory *agentmemory.Service
	store  session.Store
	state  *TaskExecutionState
}

func newResumedMemoryFixture(t *testing.T, message string) *resumedMemoryFixture {
	t.Helper()
	store := session.NewMemoryStore()
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	agent, model, _ := replicaOf(t, store, "resumed-memory", func(a *Agent) {
		a.cfg.AgentMemory = &AgentMemoryConfig{Enabled: true, Pipeline: AgentMemoryPipelineConfig{Background: true}}
		svc := a.svc.(*mockServices)
		svc.agentMemory = memory
		reg := durableResumeRegistry(true)
		reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
		svc.featureRegistry = reg
	})
	state := pausedOnPeerCall(t, store, idgen.New(), idgen.New())
	state.UserProps.Channel = ""
	state.Messages[0].Content = message
	state.Question = state.Messages[0]
	state.SyncResults[0] = tool.OK("the peer answered")
	state.PendingCalls = map[string]*PendingToolCall{}
	state.TotalPending = 0
	agent.pausedTasks.Store(state)
	model.responses = []*llm.ChatResponse{{Content: "done"}}
	return &resumedMemoryFixture{agent: agent, model: model, memory: memory, store: store, state: state}
}

func (f *resumedMemoryFixture) resume(t *testing.T) string {
	t.Helper()
	f.agent.resumeTaskExecution(f.state)
	calls := f.model.getCalls()
	if len(calls) == 0 {
		t.Fatal("the resumed task never called the model")
	}
	var request strings.Builder
	for _, m := range calls[0].Messages {
		request.WriteString(m.Content)
		request.WriteString("\n")
	}
	return request.String()
}

func (f *resumedMemoryFixture) session(t *testing.T) *session.Session {
	t.Helper()
	sess, err := f.store.Get(t.Context(), "test-agent", resumedMemoryUser, f.state.EffectiveSessionID)
	if err != nil || sess == nil {
		t.Fatalf("session of the paused task = %v, %v", sess, err)
	}
	return sess
}

func TestAResumedTaskRendersRecallForItsLastMessage(t *testing.T) {
	f := newResumedMemoryFixture(t, "which units do I prefer for metric reports")
	h := f.memory.ForUser(t.Context(), resumedMemoryUser, "test-agent", agentmemory.Config{}, agentmemory.Source{})
	sess := f.session(t)
	sessionMemoryDigest(t.Context(), h, memoryNotes(t.Context(), h), sess, false, slog.Default())
	if err := f.store.Save(t.Context(), sess); err != nil {
		t.Fatalf("Save: %v", err)
	}
	remember(t, f.memory, resumedMemoryUser, "Prefers metric units")

	request := f.resume(t)

	if !strings.Contains(request, recallHeader) || !strings.Contains(request, "Prefers metric units") {
		t.Errorf("the model request after the resume carries no recall of the note the message is about:\n%s", request)
	}
}

func TestAResumedTaskThatAnotherPodAdoptedRendersRecallFromItsQuestion(t *testing.T) {
	f := newResumedMemoryFixture(t, "which units do I prefer for metric reports")
	h := f.memory.ForUser(t.Context(), resumedMemoryUser, "test-agent", agentmemory.Config{}, agentmemory.Source{})
	sess := f.session(t)
	sessionMemoryDigest(t.Context(), h, memoryNotes(t.Context(), h), sess, false, slog.Default())
	if err := f.store.Save(t.Context(), sess); err != nil {
		t.Fatalf("Save: %v", err)
	}
	remember(t, f.memory, resumedMemoryUser, "Prefers metric units")
	f.state.Messages = nil
	f.state.rebuildFromRows = true
	f.state.searchTurns = &tool.SearchTurns{}

	request := f.resume(t)

	if !strings.Contains(request, recallHeader) || !strings.Contains(request, "Prefers metric units") {
		t.Errorf("the model request after an adopted resume carries no recall:\n%s", request)
	}
}

func TestTheLastUserMessageOfAResumedTaskIsWhatRecallIsAbout(t *testing.T) {
	t.Parallel()
	user := func(s string) llm.ChatMessage { return llm.ChatMessage{Role: "user", Content: s} }
	assistant := llm.ChatMessage{Role: "assistant", Content: "ok"}
	cases := []struct {
		name     string
		messages []llm.ChatMessage
		want     string
	}{
		{"two user turns", []llm.ChatMessage{user("first question"), assistant, user("second question"), assistant}, "second question"},
		{"a trailing injected turn", []llm.ChatMessage{user("real question"), assistant, user(injectedTurnPrefix + "reminder")}, "real question"},
		{"no user turn", []llm.ChatMessage{assistant}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := lastUserMessageText(tc.messages); got != tc.want {
				t.Errorf("lastUserMessageText = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAResumedTaskRebuildsADigestWhoseMetadataWasNeverSaved(t *testing.T) {
	f := newResumedMemoryFixture(t, "delegate this")
	remember(t, f.memory, resumedMemoryUser, "Prefers metric units")

	request := f.resume(t)

	if !strings.Contains(request, "What you remember about this user") || !strings.Contains(request, "Prefers metric units") {
		t.Errorf("the model request after the resume lost the digest:\n%s", request)
	}
	if _, ok := storedMemoryDigest(f.session(t)); !ok {
		t.Error("the rebuilt digest was not saved with the session, so the next resume would rebuild it again")
	}
}

func TestAResumedTaskRecordsItsSessionAgainForDistillationUnlessItIsRunScoped(t *testing.T) {
	cases := []struct {
		name       string
		channel    string
		trigger    string
		runBased   bool
		structured bool
		wantMoved  bool
	}{
		{name: "a user's own task", wantMoved: true},
		{name: "a task from a webhook", channel: "webhook"},
		{name: "a task from an MCP client", channel: "mcp"},
		{name: "a run-based task", runBased: true},
		{name: "a structured invocation", structured: true},
		{name: "an event-triggered task", trigger: a2a.TriggerEvent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumedMemoryFixture(t, "delegate this")
			handler, err := structured.NewHandler(structured.HandlerConfig{MaxRetries: 1, Logger: slog.Default()})
			if err != nil {
				t.Fatalf("structured.NewHandler: %v", err)
			}
			f.agent.structuredHandler = handler
			f.state.CreatedAt = time.Now().Add(-2 * time.Hour)
			f.state.Identity.PlatformUserID = resumedPlatformRow
			f.state.UserProps.Channel, f.state.UserProps.Trigger, f.state.IsRunBased = tc.channel, tc.trigger, tc.runBased
			if tc.structured {
				f.state.StructuredCtx = &structured.Context{Request: &a2a.StructuredInvocationRequest{NodeID: "node-1"}, MaxRetries: 1}
			}
			key := agentmemory.WatermarkKey{SessionID: f.state.EffectiveSessionID, AgentName: "test-agent", UserID: resumedMemoryUser}
			earlier := time.Now().Add(-2 * time.Hour).UTC()
			if touchErr := f.memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
				SessionID: key.SessionID, AgentName: key.AgentName, UserID: key.UserID, SessionUserID: resumedMemoryUser,
				DistilledThrough: earlier, LastSeenAt: earlier,
			}); touchErr != nil {
				t.Fatalf("TouchSession: %v", touchErr)
			}

			f.resume(t)

			w, err := f.memory.Watermarks().GetWatermark(t.Context(), key)
			if err != nil {
				t.Fatalf("GetWatermark: %v", err)
			}
			if moved := w.LastSeenAt.After(earlier.Add(time.Hour)); moved != tc.wantMoved {
				t.Errorf("watermark last seen after the resume = %v (moved = %v), want moved = %v", w.LastSeenAt, moved, tc.wantMoved)
			}
			if tc.wantMoved && w.UserUUID != resumedPlatformRow {
				t.Errorf("watermark platform row = %q, want %q so the background pass is booked to the user", w.UserUUID, resumedPlatformRow)
			}
		})
	}
}
