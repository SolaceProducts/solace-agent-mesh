// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestReProposingARejectedNoteIsRefusedAndNeverCountedAsAdded(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		author := newHandleIn(t, svc, "alice", "")
		const text = "Usage data lives in the billing_usage table"
		proposed, _, err := author.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, text)
		if err != nil {
			t.Fatalf("AddTo(agent): %v", err)
		}
		if _, err := svc.ReviewKnowledge(ctx, "rita", agentmemory.Config{}, "a", proposed.ID, proposed.Version, false); err != nil {
			t.Fatalf("reject: %v", err)
		}
		if _, _, err := author.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, text); !errors.Is(err, agentmemory.ErrRejectedBefore) {
			t.Fatalf("AddTo of a rejected note = %v, want ErrRejectedBefore", err)
		}
		res := author.Apply(ctx, []agentmemory.Proposal{{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeAgent, Kind: agentmemory.KindProcedure, Content: text}})
		if res.Refused != 1 || res.Added != 0 || res.Failed != 0 {
			t.Errorf("Apply of a rejected note = %+v, want one refusal and nothing added", res)
		}
	})
}

func TestApplyCountsOnlyTheNotesItCreated(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		h := newHandleIn(t, newService(store), "alice", "")
		same := agentmemory.Proposal{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Works in Lisbon"}
		res := h.Apply(t.Context(), []agentmemory.Proposal{same, same})
		if res.Added != 1 {
			t.Errorf("Apply of the same note twice = %+v, want Added 1: the second created nothing", res)
		}
	})
}

func TestAnAddThatCreatedNothingLeavesNoAuditEvent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "")
		for range 2 {
			if _, _, err := h.Add(ctx, agentmemory.KindFact, "Works in Lisbon"); err != nil {
				t.Fatalf("Add: %v", err)
			}
		}
		trail, err := svc.AuditTrail(ctx, "alice", 10)
		if err != nil || len(trail) != 1 {
			t.Errorf("audit events after saving the same note twice = %d, %v; want the one that created it", len(trail), err)
		}
	})
}

func TestTheSupersedeFallbackCountsAnAddOnlyWhenItCreatedANote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		alicesNote, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo(project) as alice: %v", err)
		}
		if _, _, bobErr := bob.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q3"); bobErr != nil {
			t.Fatalf("AddTo(project) as bob: %v", bobErr)
		}
		res := bob.Apply(ctx, []agentmemory.Proposal{{
			Action: agentmemory.ProposeSupersede, Scope: agentmemory.ScopeProject, Kind: agentmemory.KindFact,
			ID: alicesNote.ID, Content: "Acme budget is frozen to Q3",
		}})
		if res.Added != 0 || res.Superseded != 0 || res.Failed != 0 {
			t.Errorf("Apply whose fallback note already existed = %+v, want nothing counted", res)
		}
	})
}
