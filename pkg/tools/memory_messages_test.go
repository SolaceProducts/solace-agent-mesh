// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/taxonomy"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

type scriptedMemoryGate struct{ err error }

func (g scriptedMemoryGate) ScreenSave(context.Context, agentmemory.ScopeKind, string) error {
	return g.err
}

func (scriptedMemoryGate) FilterRecall(_ context.Context, _ string, hits []agentmemory.Entry) []agentmemory.Entry {
	return hits
}

func TestMemorySearchReturnsFiveNotesByDefaultAndAtMostTwenty(t *testing.T) {
	t.Parallel()
	toolCtx := memoryToolCtx(agentmemory.NewInMemoryStore(), "alice")
	for i := range 25 {
		res := runMemoryTool(t, &MemorySaveTool{}, toolCtx, map[string]any{
			"action": "add", "kind": "fact", "content": fmt.Sprintf("Invoice batch %d goes to the finance mailbox", i),
		})
		if res.Status != tool.StatusSuccess {
			t.Fatalf("add %d: %+v", i, res)
		}
	}
	cases := []struct {
		name   string
		params map[string]any
		want   int
	}{
		{"no limit", map[string]any{"query": "invoice batch"}, 5},
		{"a limit of 3", map[string]any{"query": "invoice batch", "limit": float64(3)}, 3},
		{"a limit of 0", map[string]any{"query": "invoice batch", "limit": float64(0)}, 1},
		{"a limit of 20", map[string]any{"query": "invoice batch", "limit": float64(20)}, 20},
		{"a limit of 100", map[string]any{"query": "invoice batch", "limit": float64(100)}, 20},
	}
	for _, tc := range cases {
		res := runMemoryTool(t, &MemorySearchTool{}, toolCtx, tc.params)
		if got := res.Data["num_results"]; got != tc.want {
			t.Errorf("%s: num_results = %v, want %d", tc.name, got, tc.want)
		}
	}
	if res := runMemoryTool(t, &MemorySearchTool{}, toolCtx, map[string]any{"query": "invoice", "kind": "rumour"}); res.Status != tool.StatusError || res.ErrorCode != taxonomy.ToolFailureInvalidQuery {
		t.Errorf("memory_search with an unknown kind = %+v, want an invalid-query error", res)
	}
}

func TestMemorySaveAnswersEachOutcomeInItsOwnWords(t *testing.T) {
	t.Parallel()
	store := agentmemory.NewInMemoryStore()
	svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	handle := func(source agentmemory.Source) *agentmemory.Handle {
		return svc.ForUser(context.Background(), "alice", "support", agentmemory.Config{}, source)
	}
	add := func(h *agentmemory.Handle, params map[string]any) *tool.Result {
		params["action"] = "add"
		return runMemoryTool(t, &MemorySaveTool{}, &tool.Context{AgentMemory: h}, params)
	}

	if res := add(handle(agentmemory.Source{}), map[string]any{"kind": "fact", "content": "Works in Lisbon"}); res.Message != "Saved. It will be in your context from the user's next conversation." {
		t.Errorf("user note message = %q", res.Message)
	}
	if res := add(handle(agentmemory.Source{ProjectID: "acme"}), map[string]any{"kind": "fact", "scope": "project", "content": "Acme renews in May"}); res.Message != "Saved to the project. It will be in the context of the project's next conversations." {
		t.Errorf("project note message = %q", res.Message)
	}
	if res := add(handle(agentmemory.Source{}).WithOrigin(agentmemory.OriginToolResult), map[string]any{"kind": "fact", "content": "Prefers invoices by email"}); res.Message != "Saved, but kept out of your automatic context because this turn has read tool results; memory_search still finds it." {
		t.Errorf("tool-result note message = %q", res.Message)
	}
	proposal := add(handle(agentmemory.Source{}), map[string]any{"kind": "procedure", "scope": "agent", "content": "Usage data lives in the billing_usage table"})
	if proposal.Message != "Proposed as agent knowledge. A reviewer approves it before any conversation sees it." {
		t.Errorf("agent proposal message = %q", proposal.Message)
	}

	pending, err := svc.PendingKnowledge(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("PendingKnowledge = %d, %v", len(pending), err)
	}
	if _, err = svc.ReviewKnowledge(t.Context(), "rita", agentmemory.Config{}, "support", pending[0].ID, pending[0].Version, false); err != nil {
		t.Fatalf("reject: %v", err)
	}
	again := add(handle(agentmemory.Source{}), map[string]any{"kind": "procedure", "scope": "agent", "content": "Usage data lives in the billing_usage table"})
	if again.Status != tool.StatusError || again.Message != "A reviewer already rejected this note, so it cannot be proposed again." || again.ErrorCode != taxonomy.ToolFailureInvalidQuery {
		t.Errorf("re-proposing a rejected note = %+v, want a refusal, not 'Saved'", again)
	}

	second := add(handle(agentmemory.Source{}), map[string]any{"kind": "procedure", "scope": "agent", "content": "Refunds go through the billing desk"})
	if second.Status != tool.StatusSuccess {
		t.Fatalf("second proposal: %+v", second)
	}
	pending, err = svc.PendingKnowledge(t.Context())
	if err != nil || len(pending) != 1 {
		t.Fatalf("PendingKnowledge = %d, %v", len(pending), err)
	}
	if _, err = svc.ReviewKnowledge(t.Context(), "rita", agentmemory.Config{}, "support", pending[0].ID, pending[0].Version, true); err != nil {
		t.Fatalf("approve: %v", err)
	}
	approved := add(handle(agentmemory.Source{}), map[string]any{"kind": "procedure", "scope": "agent", "content": "Refunds go through the billing desk"})
	if approved.Status != tool.StatusSuccess || approved.Message != "This is already agent knowledge a reviewer approved, so nothing was added." {
		t.Errorf("re-proposing an approved note = %+v", approved)
	}

	entry, _ := proposal.Data["entry"].(map[string]any)
	if id, _ := entry["id"].(string); id == "" {
		t.Fatalf("proposal carries no entry id: %+v", proposal.Data)
	}
	note := add(handle(agentmemory.Source{}), map[string]any{"kind": "fact", "content": "Prefers answers as tables"})
	noteID := note.Data["entry"].(map[string]any)["id"].(string)
	toolCtx := &tool.Context{AgentMemory: handle(agentmemory.Source{})}
	if res := runMemoryTool(t, &MemorySaveTool{}, toolCtx, map[string]any{"action": "patch", "id": noteID, "old_text": "tables", "content": "charts"}); res.Message != "Updated." {
		t.Errorf("patch message = %q", res.Message)
	}
	if res := runMemoryTool(t, &MemorySaveTool{}, toolCtx, map[string]any{"action": "forget", "id": noteID}); res.Message != "Forgotten." {
		t.Errorf("forget message = %q", res.Message)
	}
}

func TestMemorySaveMapsTheScreenAndErasureFailuresToTheirOwnAnswers(t *testing.T) {
	t.Parallel()
	save := func(h *agentmemory.Handle) *tool.Result {
		return runMemoryTool(t, &MemorySaveTool{}, &tool.Context{AgentMemory: h}, map[string]any{"action": "add", "kind": "fact", "content": "Works in Lisbon"})
	}
	newHandle := func(store agentmemory.Store) *agentmemory.Handle {
		return agentmemory.NewService(store, slog.New(slog.DiscardHandler)).ForUser(context.Background(), "alice", "support", agentmemory.Config{}, agentmemory.Source{})
	}

	refused := save(newHandle(agentmemory.NewInMemoryStore()).WithDecisionGate(scriptedMemoryGate{err: agentmemory.ErrScreenRefused}))
	if refused.ErrorCode != taxonomy.ToolFailureContentFiltered || refused.Message != "Not saved: the memory screen judged this is not a lasting fact about the user. Save only facts about the user themself." {
		t.Errorf("a refusal by the screen = %+v", refused)
	}
	unavailable := save(newHandle(agentmemory.NewInMemoryStore()).WithDecisionGate(scriptedMemoryGate{err: agentmemory.ErrScreenUnavailable}))
	if unavailable.Status != tool.StatusError || unavailable.Message != "Not saved: the memory screen is unavailable right now. Try again later." {
		t.Errorf("a screen that cannot run = %+v", unavailable)
	}

	store := agentmemory.NewInMemoryStore()
	h := newHandle(store)
	if err := store.SetDisabled(t.Context(), "alice", true, time.Now()); err != nil {
		t.Fatalf("SetDisabled: %v", err)
	}
	erased := save(h)
	if erased.ErrorCode != taxonomy.ToolFailurePermissionDenied || erased.Message != "Not saved: the user turned memory off or erased it during this conversation." {
		t.Errorf("a save after memory was turned off = %+v", erased)
	}
}
