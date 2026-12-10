// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

var memoryTestStores sync.Map

func memoryStoreOf(svc *agentmemory.Service) agentmemory.Store {
	store, _ := memoryTestStores.Load(svc)
	return store.(agentmemory.Store)
}

func newMemoryTestAgent(t *testing.T, flagOn bool, responses ...*llm.ChatResponse) (*Agent, *mockLLM, *agentmemory.Service) {
	t.Helper()
	agent, mock, _ := newTestAgent(responses...)
	agent.cfg.AgentMemory = &AgentMemoryConfig{Enabled: true}
	store := agentmemory.NewInMemoryStore()
	memory := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	memoryTestStores.Store(memory, agentmemory.Store(store))
	svc := agent.svc.(*mockServices)
	svc.agentMemory = memory
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: flagOn})
	svc.featureRegistry = reg
	return agent, mock, memory
}

func remember(t *testing.T, memory *agentmemory.Service, userID, content string) {
	t.Helper()
	h := memory.ForUser(context.Background(), userID, "test-agent", agentmemory.Config{}, agentmemory.Source{})
	if _, _, err := h.Add(t.Context(), agentmemory.KindPreference, content); err != nil {
		t.Fatal(err)
	}
}

func runTurn(t *testing.T, agent *Agent, taskID, contextID, userID string) {
	t.Helper()
	msg := newUserMessage("hello")
	msg.ContextID = contextID
	resp, err := agent.HandleTask(t.Context(), taskID, msg, a2a.UserProperties{ClientID: userID, UserID: userID})
	if err != nil || resp.Error != nil {
		t.Fatalf("HandleTask: %v %+v", err, resp)
	}
}

func requestCarries(t *testing.T, mock *mockLLM, want string) bool {
	t.Helper()
	calls := mock.getCalls()
	req := calls[len(calls)-1]
	found := false
	for _, m := range req.Messages {
		if !strings.Contains(m.Content, want) {
			continue
		}
		if m.Role == "system" {
			t.Fatalf("%q reached the system prompt; it must ride the uncached per-request turn", want)
		}
		if !m.NoCacheBreakpoint {
			t.Fatalf("%q rode a message that can carry a cache breakpoint", want)
		}
		found = true
	}
	return found
}

func stop(text string) *llm.ChatResponse {
	return &llm.ChatResponse{Content: text, FinishReason: "stop"}
}

func TestMemoryDigestIsFrozenForTheSession(t *testing.T) {
	agent, mock, memory := newMemoryTestAgent(t, true, stop("one"), stop("two"), stop("three"))
	remember(t, memory, "user-1", "Prefers answers as a table")

	runTurn(t, agent, "task-1", "ctx-1", "user-1")
	if !requestCarries(t, mock, "Prefers answers as a table") {
		t.Fatal("first turn: the digest is missing")
	}

	remember(t, memory, "user-1", "Works from Lisbon")
	runTurn(t, agent, "task-2", "ctx-1", "user-1")
	if !requestCarries(t, mock, "Prefers answers as a table") || requestCarries(t, mock, "Works from Lisbon") {
		t.Fatal("second turn in the same session: the digest must stay as it was built")
	}

	runTurn(t, agent, "task-3", "ctx-2", "user-1")
	if !requestCarries(t, mock, "Works from Lisbon") {
		t.Fatal("a new session must build a fresh digest")
	}
}

func TestMemoryDigestNeverReachesOtherOrSystemUsers(t *testing.T) {
	agent, mock, memory := newMemoryTestAgent(t, true, stop("a"), stop("b"))
	remember(t, memory, "user-1", "Prefers answers as a table")

	runTurn(t, agent, "task-1", "ctx-1", "user-2")
	if requestCarries(t, mock, "Prefers answers as a table") {
		t.Fatal("another user received user-1's digest")
	}
	runTurn(t, agent, "task-2", "ctx-9", "system:default")
	if requestCarries(t, mock, "What you remember") {
		t.Fatal("a system user received a digest")
	}
}

func TestMemoryDigestNeedsTheFlagAndTheAgentConfig(t *testing.T) {
	agent, mock, memory := newMemoryTestAgent(t, false, stop("a"), stop("b"))
	remember(t, memory, "user-1", "Prefers answers as a table")
	runTurn(t, agent, "task-1", "ctx-1", "user-1")
	if requestCarries(t, mock, "Prefers answers as a table") {
		t.Fatal("flag off: the digest must not be injected")
	}

	agent, mock, memory = newMemoryTestAgent(t, true, stop("a"))
	agent.cfg.AgentMemory.Enabled = false
	remember(t, memory, "user-1", "Prefers answers as a table")
	runTurn(t, agent, "task-1", "ctx-1", "user-1")
	if requestCarries(t, mock, "Prefers answers as a table") {
		t.Fatal("agent_memory.enabled false: the digest must not be injected")
	}
}

type builtinMemoryTool struct{ testBuiltinTool }

func (builtinMemoryTool) IsAgentMemoryTool() bool { return true }

func memoryToolList(ds []llm.ToolDefinition) string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Name
	}
	return strings.Join(out, ",")
}

func TestMemoryToolsAreOfferedOnlyWithMemory(t *testing.T) {
	agent, _, memory := newMemoryTestAgent(t, true)
	for _, name := range memoryToolNames {
		if err := agent.tools.Register(&builtinMemoryTool{testBuiltinTool{name: name}}); err != nil {
			t.Fatalf("Register(%s): %v", name, err)
		}
	}
	defs := []llm.ToolDefinition{{Name: "memory_search"}, {Name: "get_current_time"}, {Name: "memory_save"}}
	if got := memoryToolList(agent.memoryToolsFor(defs, &tool.Context{})); got != "get_current_time" {
		t.Fatalf("no memory handle: offered %s, want only get_current_time", got)
	}
	if got := memoryToolList(defs); got != "memory_search,get_current_time,memory_save" {
		t.Fatalf("memoryToolsFor changed its input: %s", got)
	}
	withMemory := &tool.Context{AgentMemory: memory.ForUser(context.Background(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})}
	if got := memoryToolList(agent.memoryToolsFor(defs, withMemory)); got != "memory_search,get_current_time,memory_save" {
		t.Fatalf("with a memory handle: offered %s", got)
	}
}

func TestOperatorToolsNamedLikeMemoryToolsAreKeptWithTheFlagOff(t *testing.T) {
	agent, mock, _ := newMemoryTestAgent(t, false, stop("done"))
	for _, name := range memoryToolNames {
		if err := agent.tools.Register(&testBuiltinTool{name: name, description: "operator tool " + name}); err != nil {
			t.Fatalf("Register(%s): %v", name, err)
		}
	}
	runTurn(t, agent, "task-1", "ctx-1", "user-1")
	calls := mock.getCalls()
	if len(calls) == 0 {
		t.Fatal("the model was never called")
	}
	var offered []string
	for _, d := range calls[0].Tools {
		offered = append(offered, d.Name)
	}
	for _, name := range memoryToolNames {
		if !slices.Contains(offered, name) {
			t.Errorf("the operator's %s tool was dropped from the model's tool list: %v", name, offered)
		}
	}
}

func TestMemoryDecisionGateWithoutARegistryRefusesSaves(t *testing.T) {
	agent, _, _ := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Decision = &AgentMemoryDecisionConfig{
		ModelAlias: "jev", Gate: agentmemory.DecisionConfig{ScreenSaves: true, FilterRecall: true},
	}
	toolCtx := &tool.Context{UserID: "user-1"}
	toolCtx.AgentMemory = agent.memoryHandle(context.Background(), toolCtx, agentmemory.Source{SessionID: "s1", TaskID: "t1", StartedAt: time.Now()}, false, a2a.UserProperties{})
	agent.attachMemoryDecisions(toolCtx, func() *llm.SpendAttribution { return nil }, agent.logger)
	_, _, err := toolCtx.AgentMemory.Add(t.Context(), agentmemory.KindPreference, "Prefers tables")
	if !errors.Is(err, agentmemory.ErrScreenUnavailable) {
		t.Fatalf("save without a decision model registry: err = %v, want ErrScreenUnavailable", err)
	}

	plain := &tool.Context{UserID: "user-1"}
	plain.AgentMemory = agent.memoryHandle(context.Background(), plain, agentmemory.Source{SessionID: "s1", TaskID: "t1", StartedAt: time.Now()}, false, a2a.UserProperties{})
	agent.cfg.AgentMemory.Decision = nil
	agent.attachMemoryDecisions(plain, func() *llm.SpendAttribution { return nil }, agent.logger)
	if _, _, err := plain.AgentMemory.Add(t.Context(), agentmemory.KindPreference, "Prefers tables"); err != nil {
		t.Fatalf("no decision block: %v", err)
	}
}

var memoryToolNames = []string{"memory_search", "memory_save"}

func TestTurnReadToolResults(t *testing.T) {
	call := func(names ...string) llm.ChatMessage {
		m := llm.ChatMessage{Role: "assistant"}
		for _, n := range names {
			m.ToolCalls = append(m.ToolCalls, llm.ToolCall{Name: n})
		}
		return m
	}
	user := llm.ChatMessage{Role: "user", Content: "remember I like tables"}
	result := llm.ChatMessage{Role: "tool", Content: "..."}
	cases := []struct {
		name     string
		messages []llm.ChatMessage
		want     bool
	}{
		{"first batch of the turn", []llm.ChatMessage{user, call("memory_save")}, false},
		{"after a web request", []llm.ChatMessage{user, call("web_request"), result, call("memory_save")}, true},
		{"after only memory tools", []llm.ChatMessage{user, call("memory_search"), result, call("memory_save")}, false},
		{"tool result in an earlier turn", []llm.ChatMessage{call("web_request"), result, user, call("memory_save")}, false},
		{"same batch as a web request", []llm.ChatMessage{user, call("web_request", "memory_save")}, false},
	}
	for _, c := range cases {
		if got := turnReadToolResults(c.messages, func(name string) bool { return slices.Contains(memoryToolNames, name) }); got != c.want {
			t.Errorf("%s: turnReadToolResults = %v, want %v", c.name, got, c.want)
		}
	}
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	h := memory.ForUser(context.Background(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	plain := New(AgentConfig{Name: "a"})
	if plain.memoryForCall(h, &TaskExecutionState{Messages: cases[0].messages}) != h {
		t.Error("an untainted turn must keep the task's handle")
	}
	if plain.memoryForCall(nil, &TaskExecutionState{Messages: cases[1].messages}) != nil {
		t.Error("no memory stays no memory")
	}
}

func TestStoredDigestIsReadOnlyForItsUser(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	remember(t, memory, "alice", "Prefers tables")
	alice := memory.ForUser(context.Background(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	bob := memory.ForUser(context.Background(), "bob", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	ctx := t.Context()

	sess := &session.Session{}
	text := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), sess, false, slog.Default())
	if !strings.Contains(text, "Prefers tables") {
		t.Fatalf("digest = %q", text)
	}

	raw, err := json.Marshal(sess.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	reloaded := &session.Session{}
	if err := json.Unmarshal(raw, &reloaded.Metadata); err != nil {
		t.Fatal(err)
	}
	remember(t, memory, "alice", "Works from Lisbon")
	if got := resumedMemoryDigest(ctx, alice, memoryNotes(ctx, alice), reloaded, false, slog.Default()); got != text {
		t.Fatalf("resumed digest = %q, want the stored %q", got, text)
	}
	if got := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), reloaded, false, slog.Default()); got != text {
		t.Fatalf("second task's digest = %q, want the stored %q", got, text)
	}
	if got := resumedMemoryDigest(ctx, bob, memoryNotes(ctx, bob), reloaded, false, slog.Default()); got != "" {
		t.Fatalf("bob resumed with alice's digest: %q", got)
	}
	if got := sessionMemoryDigest(ctx, bob, memoryNotes(ctx, bob), reloaded, false, slog.Default()); strings.Contains(got, "Prefers tables") {
		t.Fatalf("bob read alice's digest: %q", got)
	}
	if got := resumedMemoryDigest(ctx, nil, memoryNotes(ctx, nil), reloaded, false, slog.Default()); got != "" {
		t.Fatalf("no handle: %q", got)
	}
}

func TestADigestStoredForAnotherUserIsNeverServedAndTheCurrentUserGetsTheirOwn(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	remember(t, memory, "alice", "Prefers tables")
	remember(t, memory, "bob", "Works from Lisbon")
	alice := memory.ForUser(context.Background(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	bob := memory.ForUser(context.Background(), "bob", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	sess := &session.Session{}
	sessionMemoryDigest(t.Context(), alice, memoryNotes(t.Context(), alice), sess, false, slog.Default())

	if got := sessionMemoryDigest(t.Context(), bob, memoryNotes(t.Context(), bob), sess, false, slog.Default()); !strings.Contains(got, "Works from Lisbon") || strings.Contains(got, "Prefers tables") {
		t.Errorf("bob's digest from a session holding alice's = %q, want his own note and none of alice's", got)
	}
}

func TestDigestThatLeftNotesOutPointsToSearch(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	remember(t, memory, "alice", "Prefers tables")
	remember(t, memory, "alice", "Works from the Lisbon office on Tuesdays and Thursdays")
	remember(t, memory, "alice", "Reports revenue in euros at the finance planning rate")
	tight := agentmemory.Config{DigestMaxChars: 60}
	ctx := t.Context()

	alice := memory.ForUser(ctx, "alice", "test-agent", tight, agentmemory.Source{})
	text := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), &session.Session{}, true, slog.Default())
	if !strings.Contains(text, "2 more saved notes are not shown here") || !strings.Contains(text, "memory_search") {
		t.Fatalf("digest that left two notes out does not say so:\n%s", text)
	}
	if got := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), &session.Session{}, false, slog.Default()); strings.Contains(got, "memory_search") {
		t.Fatalf("an agent without memory_search was told to use it:\n%s", got)
	}
	roomy := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	if got := sessionMemoryDigest(ctx, roomy, memoryNotes(ctx, roomy), &session.Session{}, true, slog.Default()); strings.Contains(got, "not shown here") {
		t.Fatalf("a digest holding every note claims some are missing:\n%s", got)
	}
}
