// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestTheExtractionAndRecallLimitsHaveTheirDocumentedValues(t *testing.T) {
	t.Parallel()
	checks := []struct {
		name      string
		got, want any
	}{
		{"extractionTranscriptMax", extractionTranscriptMax, 24000},
		{"extractionRelatedEntries", extractionRelatedEntries, 30},
		{"extractionMaxProposals", extractionMaxProposals, 12},
		{"extractionMaxTokens", extractionMaxTokens, 2000},
		{"pastConversationsTimeout", pastConversationsTimeout, 3 * time.Second},
		{"preCompactionDistillTimeout", preCompactionDistillTimeout, 2 * time.Minute},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestTheTranscriptKeepsTheLast24000Bytes(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("a", 30000) + "THE END"
	got := renderTranscript([]session.Message{{Role: "user", Content: body}})
	if len(got) != 24000 || !strings.HasSuffix(got, "THE END\n\n") {
		t.Errorf("transcript = %d bytes ending %q; want exactly 24000 bytes that keep the end of the conversation", len(got), got[len(got)-12:])
	}
	short := renderTranscript([]session.Message{{Role: "user", Content: strings.Repeat("b", 23990)}})
	if len(short) != len("User: ")+23990+2 {
		t.Errorf("a transcript under the cap was cut to %d bytes", len(short))
	}
}

func TestOnlyTwelveProposalsOfOneExtractionAreApplied(t *testing.T) {
	t.Parallel()
	var proposals []string
	for i := range 13 {
		proposals = append(proposals, fmt.Sprintf(`{"action": "add", "scope": "user", "kind": "fact", "content": "Fact number %d about the team"}`, i))
	}
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(`{"proposals": [`+strings.Join(proposals, ",")+`]}`))
	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	view, err := memory.UserMemory(t.Context(), "alice", agentmemory.Config{MaxEntries: 100})
	if err != nil || len(view.Entries) != 12 {
		t.Errorf("notes saved from 13 proposals = %d, %v; want 12", len(view.Entries), err)
	}
}

func TestTheExtractionPromptListsAtMostThirtyHeldNotes(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t, extractionResponse(`{"proposals": []}`))
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{MaxEntries: 100}, agentmemory.Source{})
	for i := range 35 {
		if _, _, err := h.Add(t.Context(), agentmemory.KindFact, fmt.Sprintf("Metric units marker%02d are used in every report", i)); err != nil {
			t.Fatalf("Add %d: %v", i, err)
		}
	}
	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	calls := mock.getCalls()
	if len(calls) != 1 {
		t.Fatalf("extraction calls = %d, want 1", len(calls))
	}
	prompt := calls[0].Messages[len(calls[0].Messages)-1].Content
	if n := strings.Count(prompt, " marker"); n != 30 {
		t.Errorf("held notes in the extraction prompt = %d, want 30", n)
	}
}

func TestAnAgentThatDoesNotLearnInTheBackgroundMakesNoExtractionCall(t *testing.T) {
	t.Parallel()
	agent, mock, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls from an agent without a background pipeline = %d, want 0 even though the session exists", len(calls))
	}
}

func TestADistilledProjectSessionSavesItsProjectNotesInThatProject(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(`{"proposals": [{"action": "add", "scope": "project", "kind": "fact", "content": "Acme renews in May"}]}`))
	w.ProjectID = "acme"
	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	notes, err := memory.ProjectMemory(t.Context(), "acme")
	if err != nil || len(notes) != 1 || notes[0].Content != "Acme renews in May" {
		t.Errorf("notes in the project = %+v, %v; want the one the session produced", notes, err)
	}
}

func TestATurnByAUserWithoutMemoryRecordsNoSession(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	sess := &session.Session{AppName: "test-agent", UserID: "system:scheduler", SessionID: "s-system"}
	agent.recordMemorySession(t.Context(), nil, sess, time.Now(), "", false, slog.New(slog.DiscardHandler))
	if _, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s-system", AgentName: "test-agent", UserID: "alice"}); err == nil {
		t.Error("a session of a user without memory got a watermark")
	}
}

func TestExtractionBeforeCompactionIsBookedToMemoryExtractionWithTheTasksOwnerIntact(t *testing.T) {
	t.Parallel()
	agent, mock, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{Content: "condensed history"}, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	start := time.Now().Add(-2 * time.Hour)
	sess := compactionSession(start)
	if err := agent.svc.Sessions().Create(t.Context(), sess); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: sess.Messages[len(sess.Messages)-1].Timestamp,
	}); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	booked := &llm.SpendAttribution{UserSub: "alice", Surface: "chat", TaskID: "task-1"}
	if _, err := agent.performCompaction(t.Context(), sess, CompactionConfig{Enabled: true, CompactionPercentage: 0.5}, booked, memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})); err != nil {
		t.Fatalf("performCompaction: %v", err)
	}
	agent.wg.Wait()

	var extraction *llm.SpendAttribution
	for _, call := range mock.getCalls() {
		if call.ToolChoice == extractionToolName {
			extraction = call.Spend
		}
	}
	if extraction == nil || extraction.Surface != "memory_extraction" || extraction.UserSub != "alice" || extraction.TaskID != "task-1" {
		t.Errorf("extraction spend = %+v, want surface memory_extraction with the task's user and task kept", extraction)
	}
	if booked.Surface != "chat" {
		t.Errorf("the caller's attribution was rewritten to %q", booked.Surface)
	}
}

func TestAMemoryAgentOffersItsControlMethodsFromInitAndItsDistillerFromStartUntilStop(t *testing.T) {
	agent := New(AgentConfig{Name: "mem-agent", Namespace: "test-ns", AgentMemory: &AgentMemoryConfig{
		Enabled: true, Pipeline: AgentMemoryPipelineConfig{Background: true},
	}})
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	svc := newMockServices(newMockLLM(), newMemSessionStore())
	svc.brk = newMockBroker()
	svc.agentMemory = memory
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	svc.featureRegistry = reg
	agent.svc = svc
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := agent.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = agent.Stop(context.Background()) })

	if _, extErr := agent.extensions.Dispatch(t.Context(), memorycontrol.URI, memorycontrol.MethodList, extensions.RequestInfo{UserID: "alice"}, nil); extErr != nil {
		t.Errorf("memory/list after Start = %+v, want it served", extErr)
	}
	seen := time.Now().Add(-3 * time.Hour)
	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: "s1", AgentName: "mem-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: seen, LastSeenAt: seen,
	}); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	if handled, err := memory.DistillDue(t.Context()); err != nil || handled != 1 {
		t.Errorf("DistillDue while the agent runs = %d, %v; want the agent's distiller to take the session", handled, err)
	}

	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: "s2", AgentName: "mem-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: seen, LastSeenAt: seen,
	}); err != nil {
		t.Fatalf("TouchSession(s2): %v", err)
	}
	if err := agent.Stop(t.Context()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if handled, err := memory.DistillDue(t.Context()); err != nil || handled != 0 {
		t.Errorf("DistillDue after Stop = %d, %v; want no distiller left to route to", handled, err)
	}
}

func startMemoryAgent(t *testing.T, memory *agentmemory.Service, background bool) *Agent {
	t.Helper()
	agent := New(AgentConfig{Name: "mem-agent", Namespace: "test-ns", AgentMemory: &AgentMemoryConfig{
		Enabled: true, Pipeline: AgentMemoryPipelineConfig{Background: background},
	}})
	svc := newMockServices(newMockLLM(), newMemSessionStore())
	svc.brk = newMockBroker()
	svc.agentMemory = memory
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: true})
	svc.featureRegistry = reg
	agent.svc = svc
	if err := agent.Init(t.Context(), nil, svc); err != nil {
		t.Fatalf("Init(background=%v): %v", background, err)
	}
	if err := agent.Start(t.Context()); err != nil {
		t.Fatalf("Start(background=%v): %v", background, err)
	}
	t.Cleanup(func() { _ = agent.Stop(context.Background()) })
	return agent
}

func touchDue(t *testing.T, memory *agentmemory.Service, sessionID string) {
	t.Helper()
	seen := time.Now().Add(-3 * time.Hour)
	if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: sessionID, AgentName: "mem-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: seen, LastSeenAt: seen,
	}); err != nil {
		t.Fatalf("TouchSession(%s): %v", sessionID, err)
	}
}

func TestAReplacedAgentWithBackgroundLearningSwitchedOffStopsBeingAskedToDistil(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	old := startMemoryAgent(t, memory, true)
	startMemoryAgent(t, memory, false)
	touchDue(t, memory, "s1")
	if err := old.StopForReplace(t.Context()); err != nil {
		t.Fatalf("StopForReplace: %v", err)
	}
	if handled, err := memory.DistillDue(t.Context()); err != nil || handled != 0 {
		t.Errorf("DistillDue after a redeploy that turned background learning off = %d, %v; want the old copy gone", handled, err)
	}
}

func TestAReplacedAgentDoesNotUnregisterTheNewCopyThatAlreadyRegistered(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	old := startMemoryAgent(t, memory, true)
	startMemoryAgent(t, memory, true)
	touchDue(t, memory, "s1")
	if err := old.StopForReplace(t.Context()); err != nil {
		t.Fatalf("StopForReplace: %v", err)
	}
	if handled, err := memory.DistillDue(t.Context()); err != nil || handled != 1 {
		t.Errorf("DistillDue after the old copy stopped = %d, %v; want the new copy's distiller to take the session", handled, err)
	}
}

func TestAProcessExitUnregistersTheDistiller(t *testing.T) {
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	agent := startMemoryAgent(t, memory, true)
	touchDue(t, memory, "s1")
	if err := agent.StopForProcessExit(t.Context()); err != nil {
		t.Fatalf("StopForProcessExit: %v", err)
	}
	if handled, err := memory.DistillDue(t.Context()); err != nil || handled != 0 {
		t.Errorf("DistillDue after a process exit = %d, %v; want no distiller", handled, err)
	}
}

type wrappedMemoryTool struct{ testBuiltinTool }

func (w *wrappedMemoryTool) WrapsAgentMemoryTool() bool { return true }

func TestAQualifiedMemoryToolIsHiddenWithoutAHandleAndDoesNotTaintTheTurn(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	if err := agent.tools.Register(&wrappedMemoryTool{testBuiltinTool{name: "my-skill:memory_save"}}); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if err := agent.tools.Register(&builtinMemoryTool{testBuiltinTool{name: "memory_save"}}); err != nil {
		t.Fatalf("Register(memory_save): %v", err)
	}

	defs := []llm.ToolDefinition{{Name: "my-skill:memory_save"}, {Name: "web_request"}}
	got := agent.memoryToolsFor(defs, &tool.Context{})
	if len(got) != 1 || got[0].Name != "web_request" {
		t.Errorf("tools offered without a memory handle = %+v, want the qualified memory tool hidden", got)
	}

	messages := []llm.ChatMessage{
		{Role: "user", Content: "remember I like tables"},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{Name: "my-skill:memory_save"}}},
		{Role: "tool", Content: "..."},
		{Role: "assistant", ToolCalls: []llm.ToolCall{{Name: "memory_save"}}},
	}
	if turnReadToolResults(messages, agent.isMemoryToolName) {
		t.Error("a call to a qualified memory tool counted as reading a tool result")
	}
}

func TestTheTranscriptCutNeverSplitsACharacter(t *testing.T) {
	t.Parallel()
	got := renderTranscript([]session.Message{{Role: "user", Content: strings.Repeat("\u65e5", 9000)}})
	if !utf8.ValidString(got) || len(got) > 24000 || len(got) < 24000-utf8.UTFMax {
		t.Errorf("transcript of multibyte text: valid %v, %d bytes; want valid UTF-8 cut at a character boundary just under 24000 bytes", utf8.ValidString(got), len(got))
	}
}
