// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestAPersonCannotEditTheirNotesPastTheTotalCapAndCanAlwaysShrinkThem(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		limits := agentmemory.Config{MaxTotalChars: 100, MaxEntryChars: 80}
		short, err := svc.AddByPerson(ctx, "alice", limits, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		if _, longErr := svc.AddByPerson(ctx, "alice", limits, agentmemory.KindFact, strings.Repeat("a long note ", 6)); longErr != nil {
			t.Fatalf("AddByPerson(long): %v", longErr)
		}

		_, err = svc.EditByPerson(ctx, "alice", limits, short.ID, short.Version, "", strings.Repeat("grown note ", 7))
		var full *agentmemory.FullError
		if !errors.As(err, &full) || full.FreeChars <= 0 {
			t.Fatalf("EditByPerson past the cap = %v, want a FullError that says how much to free", err)
		}

		tighter := agentmemory.Config{MaxTotalChars: 50, MaxEntryChars: 80}
		shrunk, err := svc.EditByPerson(ctx, "alice", tighter, short.ID, short.Version, "", "Lisbon")
		if err != nil || shrunk.Content != "Lisbon" {
			t.Errorf("EditByPerson that shrinks a note while the memory is over its cap = %+v, %v; want it accepted", shrunk, err)
		}

		grown, err := svc.EditByPerson(ctx, "bob", agentmemory.Config{}, mustPersonNote(t, svc, "bob").ID, 1, "", "Works in Lisbon for the finance team")
		if err != nil || grown.Content != "Works in Lisbon for the finance team" {
			t.Errorf("EditByPerson with the default limits = %+v, %v; want it accepted", grown, err)
		}
	})
}

func TestApprovingAProposalIsRefusedWhenItWouldOverfillTheAgentsKnowledge(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		limits := agentmemory.Config{MaxEntries: 1}
		var proposals []agentmemory.Entry
		for _, author := range []string{"alice", "bob"} {
			h := newHandleIn(t, svc, author, "")
			p, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the "+author+"_usage table")
			if err != nil {
				t.Fatalf("AddTo(agent) as %s: %v", author, err)
			}
			proposals = append(proposals, p)
		}
		if _, err := svc.ReviewKnowledge(ctx, "reviewer", limits, "a", proposals[0].ID, proposals[0].Version, true); err != nil {
			t.Fatalf("first approval: %v", err)
		}
		_, err := svc.ReviewKnowledge(ctx, "reviewer", limits, "a", proposals[1].ID, proposals[1].Version, true)
		var full *agentmemory.FullError
		if !errors.As(err, &full) {
			t.Fatalf("second approval over a one-note limit = %v, want a FullError", err)
		}
		if still, err := store.Get(ctx, agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "a"}, proposals[1].ID); err != nil || still.ReviewState != agentmemory.ReviewPending {
			t.Errorf("proposal after the refused approval = %+v, %v; want it still pending", still, err)
		}
		if _, err := svc.ReviewKnowledge(ctx, "reviewer", limits, "a", proposals[1].ID, proposals[1].Version, false); err != nil {
			t.Errorf("rejecting a proposal when the knowledge is full = %v, want it allowed", err)
		}
	})
}

func mustPersonNote(t *testing.T, svc *agentmemory.Service, user string) agentmemory.Entry {
	t.Helper()
	e, err := svc.AddByPerson(t.Context(), user, agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	return e
}
