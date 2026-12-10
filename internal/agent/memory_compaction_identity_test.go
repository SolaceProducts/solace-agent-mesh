// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestCompactionDistilsIntoTheVerifiedUsersWatermarkNotTheClaimedOne(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{Content: "condensed history"}, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	start := time.Now().Add(-2 * time.Hour)
	sess := compactionSession(start)
	sess.UserID = "mallory"
	if err := agent.svc.Sessions().Create(t.Context(), sess); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	verified := memory.ForUser(t.Context(), "user-1", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
	for _, w := range []agentmemory.Watermark{
		{SessionID: "s1", AgentName: "test-agent", UserID: "user-1", SessionUserID: "mallory", DistilledThrough: start, LastSeenAt: start},
		{SessionID: "s1", AgentName: "test-agent", UserID: "mallory", SessionUserID: "mallory", DistilledThrough: start, LastSeenAt: start},
	} {
		if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
			t.Fatalf("TouchSession(%s): %v", w.UserID, err)
		}
	}

	if _, err := agent.performCompaction(t.Context(), sess, CompactionConfig{Enabled: true, CompactionPercentage: 0.5}, nil, verified); err != nil {
		t.Fatalf("performCompaction: %v", err)
	}
	agent.wg.Wait()

	for user, wantMoved := range map[string]bool{"user-1": true, "mallory": false} {
		w, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: user})
		if err != nil {
			t.Fatalf("GetWatermark(%s): %v", user, err)
		}
		if moved := w.DistilledThrough.After(start); moved != wantMoved {
			t.Errorf("watermark of %s moved = %v, want %v", user, moved, wantMoved)
		}
	}
	if view, err := memory.UserMemory(t.Context(), "user-1", agentmemory.Config{}); err != nil || len(view.Entries) != 1 {
		t.Errorf("the verified user's memory after compaction = %+v, %v; want the extracted note", view.Entries, err)
	}
	if view, err := memory.UserMemory(t.Context(), "mallory", agentmemory.Config{}); err != nil || len(view.Entries) != 0 {
		t.Errorf("the claimed user's memory after compaction = %+v, %v; want nothing", view.Entries, err)
	}
}

func TestARecordedSessionNamesTheVerifiedUserAndKeepsTheClaimedOneAsItsOwner(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	verified := memory.ForUser(t.Context(), "user-1", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
	sess := &session.Session{AppName: "test-agent", UserID: "mallory", SessionID: "s1"}

	agent.recordMemorySession(t.Context(), verified, sess, time.Now(), "", false, slog.Default())

	w, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "user-1"})
	if err != nil || w.SessionUserID != "mallory" {
		t.Errorf("recorded watermark = %+v, %v; want it keyed by the verified user with the session row's user kept as its owner", w, err)
	}
}

func TestDistillingASessionLoadsItUnderItsOwnerAndWritesTheVerifiedUsersMemory(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	start := time.Now().Add(-2 * time.Hour)
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: "test-agent", UserID: "mallory", SessionID: "s1",
		Messages: []session.Message{{Role: "user", Content: "Use metric units from now on.", Timestamp: start.Add(time.Minute)}},
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	w := agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "user-1", SessionUserID: "mallory", DistilledThrough: start, LastSeenAt: start}
	if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	got, err := memory.Watermarks().GetWatermark(t.Context(), w.Key())
	if err != nil || !got.DistilledThrough.After(start) {
		t.Errorf("watermark after distilling = %+v, %v; want the row kept and advanced", got, err)
	}
	if view, err := memory.UserMemory(t.Context(), "user-1", agentmemory.Config{}); err != nil || len(view.Entries) != 1 {
		t.Errorf("the verified user's memory = %+v, %v; want the extracted note", view.Entries, err)
	}
}

func TestManualCompactionSkipsPreCompactionDistillation(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{Content: "condensed history"}, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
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

	if _, err := agent.performCompaction(t.Context(), sess, CompactionConfig{Enabled: true, CompactionPercentage: 0.5}, nil, nil); err != nil {
		t.Fatalf("performCompaction: %v", err)
	}
	agent.wg.Wait()

	if view, err := memory.UserMemory(t.Context(), "alice", agentmemory.Config{}); err != nil || len(view.Entries) != 0 {
		t.Errorf("memory after a compaction with no verified memory handle = %+v, %v; want nothing extracted", view.Entries, err)
	}
}

func TestAnAgentThatOnlyDistilsBeforeCompactionIsHostedByItsProcess(t *testing.T) {
	t.Parallel()
	agent, _, _ := newMemoryTestAgent(t, true)
	var logs bytes.Buffer
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.NewJSONHandler(&logs, nil)))
	agent.svc.(*mockServices).agentMemory = memory
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	registerMemoryFully(agent)
	started := time.Now().Add(-2 * time.Hour)
	h := memory.ForUser(t.Context(), "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
	agent.recordMemorySession(t.Context(), h, &session.Session{AppName: "test-agent", UserID: "alice", SessionID: "s1"}, started, "", false, slog.Default())

	if _, err := memory.DistillDue(t.Context()); err != nil {
		t.Fatalf("DistillDue: %v", err)
	}
	if strings.Contains(logs.String(), "does not host") {
		t.Errorf("a pass on the process that hosts the pre-compaction agent reported it as unhosted: %s", logs.String())
	}

	agent.unregisterMemory()
	if _, err := memory.DistillDue(t.Context()); err != nil {
		t.Fatalf("DistillDue: %v", err)
	}
	if !strings.Contains(logs.String(), "does not host") {
		t.Errorf("a stopped agent's due sessions were not reported: %s", logs.String())
	}
}

func TestAContextLimitCompactionDistilsIntoTheTasksVerifiedUsersMemory(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true, &llm.ChatResponse{Content: "condensed history"}, extractionResponse(addPreferenceProposal))
	agent.cfg.AutoSummarization = &CompactionConfig{Enabled: true, CompactionPercentage: 0.5}
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{PreCompaction: true}
	start := time.Now().Add(-2 * time.Hour)
	sess := compactionSession(start)
	sess.UserID = "mallory"
	if err := agent.svc.Sessions().Create(t.Context(), sess); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	for _, user := range []string{"user-1", "mallory"} {
		if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
			SessionID: "s1", AgentName: "test-agent", UserID: user, SessionUserID: "mallory", DistilledThrough: start, LastSeenAt: start,
		}); err != nil {
			t.Fatalf("TouchSession(%s): %v", user, err)
		}
	}
	state := newTestTaskState(agent)
	verified := memory.ForUser(t.Context(), "user-1", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1"})
	rc := &taskRunContext{sess: sess, logger: agent.logger, toolCtx: &tool.Context{AgentMemory: verified}}

	if _, outcome, err := agent.handleContextLimitRetry(t.Context(), state, rc); err != nil || outcome != loopContinue {
		t.Fatalf("handleContextLimitRetry = %v, %v", outcome, err)
	}
	agent.wg.Wait()

	for user, wantMoved := range map[string]bool{"user-1": true, "mallory": false} {
		w, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: user})
		if err != nil {
			t.Fatalf("GetWatermark(%s): %v", user, err)
		}
		if moved := w.DistilledThrough.After(start); moved != wantMoved {
			t.Errorf("watermark of %s moved = %v, want %v", user, moved, wantMoved)
		}
	}
}

func TestADistilledSessionThatIsGoneLosesTheVerifiedUsersWatermarkOnly(t *testing.T) {
	t.Parallel()
	agent, _, memory := newMemoryTestAgent(t, true)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	start := time.Now().Add(-2 * time.Hour)
	for _, user := range []string{"user-1", "mallory"} {
		if err := memory.Watermarks().TouchSession(t.Context(), agentmemory.Watermark{
			SessionID: "gone", AgentName: "test-agent", UserID: user, SessionUserID: "mallory", DistilledThrough: start, LastSeenAt: start,
		}); err != nil {
			t.Fatalf("TouchSession(%s): %v", user, err)
		}
	}
	w := agentmemory.Watermark{SessionID: "gone", AgentName: "test-agent", UserID: "user-1", SessionUserID: "mallory"}

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession of a session that no longer exists: %v", err)
	}

	if _, err := memory.Watermarks().GetWatermark(t.Context(), w.Key()); !errors.Is(err, agentmemory.ErrNotFound) {
		t.Errorf("the verified user's watermark after distilling a deleted session = %v, want it removed", err)
	}
	if _, err := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "gone", AgentName: "test-agent", UserID: "mallory"}); err != nil {
		t.Errorf("the session owner's own watermark = %v, want it kept", err)
	}
}
