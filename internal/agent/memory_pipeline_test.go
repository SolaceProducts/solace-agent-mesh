// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func compactionSession(start time.Time) *session.Session {
	return &session.Session{AppName: "test-agent", UserID: "alice", SessionID: "s1", Messages: []session.Message{
		{Role: "user", Content: "Use metric units from now on.", Timestamp: start.Add(time.Minute)},
		{Role: "assistant", Content: "Will do.", Timestamp: start.Add(2 * time.Minute)},
		{Role: "user", Content: "And report in euros.", Timestamp: start.Add(3 * time.Minute)},
		{Role: "assistant", Content: "Noted.", Timestamp: start.Add(4 * time.Minute)},
		{Role: "user", Content: "What next?", Timestamp: start.Add(5 * time.Minute)},
		{Role: "assistant", Content: "Ready.", Timestamp: start.Add(6 * time.Minute)},
	}}
}

func TestCompactionDistillsTheSpanItSummarisesWhenPreCompactionIsOn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		preCompaction bool
		flagOn        bool
		wantNote      bool
	}{
		{"pre_compaction on", true, true, true},
		{"pre_compaction off", false, true, false},
		{"flag off", true, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, mock, memory := newMemoryTestAgent(t, tc.flagOn, &llm.ChatResponse{Content: "condensed history"}, extractionResponse(addPreferenceProposal))
			agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: tc.preCompaction}
			start := time.Now().Add(-2 * time.Hour)
			sess := compactionSession(start)
			if err := agent.svc.Sessions().Create(t.Context(), sess); err != nil {
				t.Fatalf("Create session: %v", err)
			}
			if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
				SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start,
			}); err != nil {
				t.Fatalf("TouchSession: %v", err)
			}

			if _, err := agent.performCompaction(t.Context(), sess, CompactionConfig{Enabled: true, CompactionPercentage: 0.5}, nil, memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})); err != nil {
				t.Fatalf("performCompaction: %v", err)
			}
			agent.wg.Wait()

			view, err := memory.UserMemory(t.Context(), "alice", agentmemory.Config{})
			if err != nil || (len(view.Entries) == 1) != tc.wantNote {
				t.Errorf("alice's memory after compaction = %+v, %v; want a note = %v", view.Entries, err, tc.wantNote)
			}
			w, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
			if err != nil {
				t.Fatalf("GetWatermark: %v", err)
			}
			if advanced := w.DistilledThrough.After(start); advanced != tc.wantNote {
				t.Errorf("watermark advanced = %v, want %v", advanced, tc.wantNote)
			}
			if calls := len(mock.getCalls()); tc.wantNote && calls != 2 || !tc.wantNote && calls != 1 {
				t.Errorf("LLM calls = %d, want the summary plus %v an extraction", calls, tc.wantNote)
			}
		})
	}
}

func TestMemoryDistillerIsRegisteredOnlyForBackgroundAgentsAndUnregisteredOnStop(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		background bool
	}{
		{"background pipeline", true},
		{"no background pipeline", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, memory := newMemoryTestAgent(t, true)
			agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: tc.background}
			registerMemoryFully(agent)
			start := time.Now().Add(-2 * time.Hour)
			if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
				SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start,
			}); err != nil {
				t.Fatalf("TouchSession: %v", err)
			}

			handled, err := memory.DistillDue(t.Context())
			if registered := handled > 0 || err != nil; registered != tc.background {
				t.Errorf("DistillDue = %d sessions, %v; want the agent registered = %v", handled, err, tc.background)
			}
			if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
				SessionID: "s2", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", DistilledThrough: start, LastSeenAt: start,
			}); err != nil {
				t.Fatalf("TouchSession(s2): %v", err)
			}
			agent.unregisterMemory()
			if handled, err := memory.DistillDue(t.Context()); handled != 0 || err != nil {
				t.Errorf("DistillDue after unregister = %d sessions, %v; want none", handled, err)
			}
		})
	}
}

func TestMemoryHandleUsesTheAgentsLimits(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Limits = agentmemory.Config{MaxEntries: 1}
	toolCtx := &tool.Context{UserID: "alice"}
	h := agent.memoryHandle(t.Context(), toolCtx, agentmemory.Source{SessionID: "s1", TaskID: "t1", StartedAt: time.Now()}, false, a2a.UserProperties{})
	if h == nil {
		t.Fatal("memoryHandle for alice = nil")
	}
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Lisbon"); err != nil {
		t.Fatalf("first Add: %v", err)
	}
	var full *agentmemory.FullError
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Porto"); !errors.As(err, &full) {
		t.Errorf("second Add with max_entries 1 = %v, want a FullError from the agent's limits", err)
	}
}

type settingsFailStore struct{ agentmemory.Store }

func (settingsFailStore) Settings(context.Context, string) (agentmemory.UserSettings, error) {
	return agentmemory.UserSettings{}, errors.New("settings table unavailable")
}

type advanceFailStore struct{ agentmemory.Store }

func (advanceFailStore) AdvanceWatermark(context.Context, agentmemory.WatermarkKey, time.Time, time.Time, time.Time) (bool, error) {
	return false, errors.New("watermark table unavailable")
}

func TestDistillSpanReportsSettingsAndWatermarkFailures(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		wrap func(agentmemory.Store) agentmemory.Store
	}{
		{"unreadable settings", func(s agentmemory.Store) agentmemory.Store { return settingsFailStore{s} }},
		{"unwritable watermark", func(s agentmemory.Store) agentmemory.Store { return advanceFailStore{s} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, _, memory, w, _ := distillFixture(t, extractionResponse(`{"proposals": []}`))
			agent.svc.(*mockServices).agentMemory = agentmemory.NewService(tc.wrap(memoryStoreOf(memory)), slog.New(slog.DiscardHandler))
			if err := agent.DistillSession(t.Context(), w); err == nil {
				t.Errorf("DistillSession with %s = nil, want the error so the span is retried", tc.name)
			}
			held, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
			if err != nil || !held.DistilledThrough.Equal(w.DistilledThrough) {
				t.Errorf("watermark after %s = %+v, %v; want it unmoved", tc.name, held, err)
			}
		})
	}
}
