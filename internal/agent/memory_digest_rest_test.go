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

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestStoredDigestHoldsNoNoteTextAndDropsDeletedNotes(t *testing.T) {
	t.Parallel()
	memory := agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))
	ctx := context.Background()
	alice := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	doomed, _, err := alice.Add(ctx, agentmemory.KindFact, "Owns the confidential EMEA account")
	if err != nil {
		t.Fatalf("Add(doomed): %v", err)
	}
	if _, _, stepErr := alice.Add(ctx, agentmemory.KindPreference, "Prefers tables"); stepErr != nil {
		t.Fatalf("Add(kept): %v", stepErr)
	}

	sess := &session.Session{}
	text := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), sess, false, slog.Default())
	if !strings.Contains(text, "confidential EMEA") || !strings.Contains(text, "Prefers tables") {
		t.Fatalf("first digest = %q, want both notes", text)
	}
	raw, err := json.Marshal(sess.Metadata)
	if err != nil {
		t.Fatalf("Marshal(session metadata): %v", err)
	}
	if strings.Contains(string(raw), "confidential") || strings.Contains(string(raw), "Prefers") {
		t.Errorf("the session row carries note text at rest: %s", raw)
	}

	if err := memory.DeleteByPerson(ctx, "alice", doomed.ID); err != nil {
		t.Fatalf("DeleteByPerson(%s): %v", doomed.ID, err)
	}
	if got := sessionMemoryDigest(ctx, alice, memoryNotes(ctx, alice), sess, false, slog.Default()); strings.Contains(got, "confidential") || !strings.Contains(got, "Prefers tables") {
		t.Errorf("digest after the delete = %q, want the kept note only", got)
	}
	if got := resumedMemoryDigest(ctx, alice, memoryNotes(ctx, alice), sess, false, slog.Default()); strings.Contains(got, "confidential") {
		t.Errorf("resumed digest after the delete = %q, want the deleted note gone", got)
	}

	if _, err := memory.Erase(ctx, "alice"); err != nil {
		t.Fatalf("Erase(alice): %v", err)
	}
	after := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{})
	if got := sessionMemoryDigest(ctx, after, memoryNotes(ctx, after), sess, false, slog.Default()); got != "" {
		t.Errorf("digest after the erasure = %q, want empty", got)
	}
}
