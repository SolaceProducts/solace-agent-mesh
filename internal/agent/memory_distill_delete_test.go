// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestDistillingASessionAfterAPersonDeletedANoteSavedInItNeverWritesTheNoteAgain(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal), extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	saved := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
	note, _, err := saved.Add(ctx, agentmemory.KindPreference, "Prefers metric units")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err = memory.DeleteByPerson(ctx, "alice", note.ID); err != nil {
		t.Fatalf("DeleteByPerson: %v", err)
	}

	due, err := memory.Watermarks().DueSessions(ctx, []string{"test-agent"}, time.Now(), time.Now(), 10)
	if err != nil || len(due) != 0 {
		t.Errorf("DueSessions after the delete = %d sessions, %v; want the session no longer due", len(due), err)
	}
	reloaded, err := memory.Watermarks().GetWatermark(ctx, w.Key())
	if err != nil {
		t.Fatalf("GetWatermark: %v", err)
	}
	if err = agent.DistillSession(ctx, reloaded); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls over a session the user deleted a note from = %d, want 0", len(calls))
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Fatalf("alice's memory after distilling the session she deleted a note from = %+v, %v; want none", view.Entries, err)
	}
}

func TestDistillingAnotherSessionStillLearnsAfterANoteWasDeleted(t *testing.T) {
	t.Parallel()
	agent, _, memory, _, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	saved := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
	note, _, err := saved.Add(ctx, agentmemory.KindFact, "Globex pilot uses the blue rack")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	start := time.Now().Add(-2 * time.Hour)
	if err = agent.svc.Sessions().Create(ctx, &session.Session{
		AppName: "test-agent", UserID: "alice", SessionID: "s2",
		Messages: []session.Message{{Role: "user", Content: "Use metric units from now on.", Timestamp: start.Add(time.Minute)}},
	}); err != nil {
		t.Fatalf("Create session s2: %v", err)
	}
	other := agentmemory.Watermark{SessionID: "s2", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice",
		DistilledThrough: start, LastSeenAt: start}
	if err = memory.Watermarks().TouchSession(ctx, other); err != nil {
		t.Fatalf("TouchSession s2: %v", err)
	}
	if err = memory.DeleteByPerson(ctx, "alice", note.ID); err != nil {
		t.Fatalf("DeleteByPerson: %v", err)
	}

	reloaded, err := memory.Watermarks().GetWatermark(ctx, other.Key())
	if err != nil {
		t.Fatalf("GetWatermark: %v", err)
	}
	if err = agent.DistillSession(ctx, reloaded); err != nil {
		t.Fatalf("DistillSession of the other session: %v", err)
	}

	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 1 {
		t.Fatalf("alice's memory after distilling a different session = %+v, %v; want the note", view.Entries, err)
	}
}

func TestDistillingASessionAfterAPersonEditedANoteSavedInItDoesNotWriteTheOldFactAgain(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	note := saveNoteInSession(t, memory, "Prefers metric units")
	if _, err := memory.EditByPerson(ctx, "alice", agentmemory.Config{}, note.ID, note.Version, agentmemory.KindPreference, "Prefers imperial units"); err != nil {
		t.Fatalf("EditByPerson: %v", err)
	}
	reloaded, err := memory.Watermarks().GetWatermark(ctx, w.Key())
	if err != nil {
		t.Fatalf("GetWatermark: %v", err)
	}

	if err = agent.DistillSession(ctx, reloaded); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls over a session whose note the person edited = %d, want 0", len(calls))
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 1 || view.Entries[0].Content != "Prefers imperial units" {
		t.Fatalf("alice's memory after distilling that session = %+v, %v; want only her edit", view.Entries, err)
	}
}
