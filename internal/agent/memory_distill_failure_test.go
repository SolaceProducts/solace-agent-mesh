// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func distillFixture(t *testing.T, responses ...*llm.ChatResponse) (*Agent, *mockLLM, *agentmemory.Service, agentmemory.Watermark, []session.Message) {
	t.Helper()
	agent, mock, memory := newMemoryTestAgent(t, true, responses...)
	agent.cfg.AgentMemory.Pipeline = AgentMemoryPipelineConfig{Background: true}
	start := time.Now().Add(-2 * time.Hour)
	messages := []session.Message{
		{Role: "user", Content: "Use metric units from now on.", Timestamp: start.Add(time.Minute)},
		{Role: "assistant", Content: "Will do.", Timestamp: start.Add(2 * time.Minute)},
	}
	if err := agent.svc.Sessions().Create(t.Context(), &session.Session{
		AppName: "test-agent", UserID: "alice", SessionID: "s1", Messages: messages,
	}); err != nil {
		t.Fatalf("Create session: %v", err)
	}
	w := agentmemory.Watermark{SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice",
		DistilledThrough: start, LastSeenAt: start}
	if err := memory.Watermarks().TouchSession(t.Context(), w); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}
	return agent, mock, memory, w, messages
}

func TestFailedExtractionLeavesTheSpanForTheNextPass(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, messages := distillFixture(t,
		extractionResponse(`{"proposals": [`),
		extractionResponse(`{"proposals": [{"action": "add", "scope": "user", "kind": "preference", "content": "Prefers metric units"}]}`))
	ctx := t.Context()

	if err := agent.DistillSession(ctx, w); err == nil {
		t.Fatal("DistillSession with an unparsable extraction answer = nil, want an error")
	}
	held, err := memory.Watermarks().GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
	if err != nil {
		t.Fatalf("GetWatermark after the failure: %v", err)
	}
	if !held.DistilledThrough.Equal(w.DistilledThrough) {
		t.Errorf("watermark moved to %v after a failed extraction, want it to stay at %v", held.DistilledThrough, w.DistilledThrough)
	}
	due, err := memory.Watermarks().DueSessions(ctx, []string{"test-agent"}, time.Now(), time.Now(), 10)
	if err != nil || len(due) != 1 {
		t.Errorf("DueSessions after the failure = %d sessions, %v; want the session still due", len(due), err)
	}

	if stepErr := agent.DistillSession(ctx, held); stepErr != nil {
		t.Fatalf("DistillSession on the next pass: %v", stepErr)
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 1 {
		t.Fatalf("alice's memory after the retry = %+v, %v; want the note", view.Entries, err)
	}
	done, err := memory.Watermarks().GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
	if err != nil || !done.DistilledThrough.Equal(messages[len(messages)-1].Timestamp) {
		t.Errorf("watermark after the retry = %+v, %v; want it at the last message", done, err)
	}
}

func TestExtractionIsSkippedWhileMemoryIsOffAndNotLearnedLater(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, messages := distillFixture(t)
	ctx := t.Context()
	if err := memory.SetEnabled(ctx, "alice", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}

	if err := agent.DistillSession(ctx, w); err != nil {
		t.Fatalf("DistillSession while memory is off: %v", err)
	}
	if calls := mock.getCalls(); len(calls) != 0 {
		t.Fatalf("extraction calls while memory is off = %d, want 0", len(calls))
	}
	if err := memory.SetEnabled(ctx, "alice", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	after, err := memory.Watermarks().GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
	if err != nil {
		t.Fatalf("GetWatermark: %v", err)
	}
	if err := agent.DistillSession(ctx, after); err != nil {
		t.Fatalf("DistillSession after memory is back on: %v", err)
	}
	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls after re-enabling = %d, want 0: what was said while memory was off stays unlearned", len(calls))
	}
	if !after.DistilledThrough.After(messages[len(messages)-1].Timestamp) {
		t.Errorf("watermark after re-enabling = %v, want it past the last message %v", after.DistilledThrough, messages[len(messages)-1].Timestamp)
	}
}

func TestDistillingASessionThatIsGoneDropsItsWatermark(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t)
	ctx := t.Context()
	if err := agent.svc.Sessions().Delete(ctx, "test-agent", "alice", "s1"); err != nil {
		t.Fatalf("Delete session: %v", err)
	}

	if err := agent.DistillSession(ctx, w); err != nil {
		t.Fatalf("DistillSession for a deleted session: %v", err)
	}
	if _, err := memory.Watermarks().GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"}); !errors.Is(err, agentmemory.ErrNotFound) {
		t.Errorf("GetWatermark after distilling a deleted session = %v, want ErrNotFound", err)
	}
	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls for a deleted session = %d, want 0", len(calls))
	}
}
