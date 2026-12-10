// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestNotesSavedFromToolResultsStayOutOfTheDigestAndRecallInEveryScope(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "acme")
		tainted := h.WithOrigin(agentmemory.OriginToolResult)
		for _, target := range []agentmemory.ScopeKind{agentmemory.ScopeUser, agentmemory.ScopeProject, agentmemory.ScopeAgent} {
			if _, _, err := tainted.AddTo(ctx, target, agentmemory.KindFact, "Invoices go to the "+string(target)+" ledger mailbox"); err != nil {
				t.Fatalf("AddTo(%s): %v", target, err)
			}
		}
		agentNotes, err := store.ListByReview(ctx, agentmemory.ScopeAgent, agentmemory.ReviewPending)
		if err != nil || len(agentNotes) != 1 {
			t.Fatalf("pending agent notes = %d, %v; want the one proposal", len(agentNotes), err)
		}
		if _, err := svc.ReviewKnowledge(ctx, "rita", agentmemory.Config{}, "a", agentNotes[0].ID, agentNotes[0].Version, true); err != nil {
			t.Fatalf("approve: %v", err)
		}

		if d, err := h.BuildDigest(ctx); err != nil || d.Text != "" {
			t.Errorf("digest = %q, %v; want nothing from notes saved while reading a tool result", d.Text, err)
		}
		if hits, err := h.Recall(ctx, "invoices ledger mailbox", nil); err != nil || len(hits) != 0 {
			t.Errorf("recall = %d hits, %v; want none from tool-result notes", len(hits), err)
		}
		if found, err := h.Search(ctx, "invoices ledger mailbox", "", 10); err != nil || len(found) != 3 {
			t.Errorf("search = %d hits, %v; want all three findable on request", len(found), err)
		}
	})
}

func TestShrinkingASupersededNoteIsAllowedOverTheCapAndGrowingIsRefusedAtTheEdge(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		open := func(total int) *agentmemory.Handle {
			return svc.ForUser(ctx, "alice", "a", agentmemory.Config{MaxTotalChars: total}, agentmemory.Source{SessionID: "s1"})
		}
		first, _, err := open(1000).Add(ctx, agentmemory.KindFact, strings.Repeat("a", 60))
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if _, _, secondErr := open(1000).Add(ctx, agentmemory.KindFact, strings.Repeat("b", 60)); secondErr != nil {
			t.Fatalf("Add(second): %v", secondErr)
		}

		slightly, err := open(50).Supersede(ctx, first.ID, agentmemory.KindFact, strings.Repeat("g", 55))
		if err != nil {
			t.Fatalf("Supersede that shrinks a note but leaves 115 of 50 characters used = %v, want it accepted", err)
		}

		shrunk, err := open(100).Supersede(ctx, slightly.ID, agentmemory.KindFact, strings.Repeat("c", 30))
		if err != nil {
			t.Fatalf("Supersede that shrinks a note while 120 of 100 characters are used = %v, want it accepted", err)
		}
		if _, growErr := open(100).Supersede(ctx, shrunk.ID, agentmemory.KindFact, strings.Repeat("d", 45)); growErr == nil {
			t.Fatal("Supersede that grows a note past the cap succeeded")
		}

		atCap, err := open(120).Supersede(ctx, shrunk.ID, agentmemory.KindFact, strings.Repeat("e", 60))
		if err != nil {
			t.Fatalf("Supersede that grows a note to exactly the cap = %v, want it accepted", err)
		}
		var full *agentmemory.FullError
		if _, err := open(120).Supersede(ctx, atCap.ID, agentmemory.KindFact, strings.Repeat("f", 61)); !errors.As(err, &full) {
			t.Errorf("Supersede that grows a note one character past the cap = %v, want a FullError", err)
		}
		if live, err := store.List(ctx, agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}, time.Now()); err != nil || len(live) != 2 {
			t.Errorf("live notes = %d, %v; want the two notes", len(live), err)
		}
	})
}
