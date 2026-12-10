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

func TestOtherMembersProjectNotesCannotBeSupersededChangedOrForgotten(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		projectScope := agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}
		note, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}

		if _, supErr := bob.Supersede(ctx, note.ID, agentmemory.KindFact, "Acme budget is open"); !errors.Is(supErr, agentmemory.ErrNotYourNote) {
			t.Errorf("bob Supersede of alice's project note = %v, want ErrNotYourNote", supErr)
		}
		if _, _, patchErr := bob.Patch(ctx, note.ID, "Q2", "Q3"); !errors.Is(patchErr, agentmemory.ErrNotYourNote) {
			t.Errorf("bob Patch of alice's project note = %v, want ErrNotYourNote", patchErr)
		}
		if _, forgetErr := bob.Forget(ctx, note.ID); !errors.Is(forgetErr, agentmemory.ErrNotYourNote) {
			t.Errorf("bob Forget of alice's project note = %v, want ErrNotYourNote", forgetErr)
		}
		expectPresent(t, store, projectScope, note.ID, "alice's note after bob's refused changes")
		if live, listErr := store.ListLive(ctx, projectScope, "a", time.Now()); listErr != nil || len(live) != 1 || live[0].ID != note.ID {
			t.Errorf("live project notes = %+v, %v; want only alice's note", live, listErr)
		}
	})
}

func TestSupersedeRefusesAPersonsNoteAndRespectsTheCharacterCap(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		human, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "Always cc my manager")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		tight := svc.ForUser(ctx, "alice", "a", agentmemory.Config{MaxTotalChars: 40}, agentmemory.Source{})
		if _, supErr := tight.Supersede(ctx, human.ID, agentmemory.KindPreference, "Never cc anyone"); !errors.Is(supErr, agentmemory.ErrHumanAuthored) {
			t.Errorf("Supersede of a person's note = %v, want ErrHumanAuthored", supErr)
		}
		mine, _, err := tight.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		var full *agentmemory.FullError
		if _, supErr := tight.Supersede(ctx, mine.ID, agentmemory.KindFact, strings.Repeat("x", 45)); !errors.As(supErr, &full) {
			t.Errorf("Supersede that grows the scope past MaxTotalChars = %v, want a FullError", supErr)
		}
	})
}

func TestApplyNeverReplacesAnotherMembersProjectNote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		projectScope := agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}
		note, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}
		res := bob.Apply(ctx, []agentmemory.Proposal{
			{Action: agentmemory.ProposeSupersede, ID: note.ID, Kind: agentmemory.KindFact, Content: "Acme budget is open until Q3"},
			{Action: agentmemory.ProposeUpdate, ID: note.ID, OldText: "Q2", Content: "Q3"},
		})
		if res.Err != nil {
			t.Fatalf("Apply = %+v; want a refusal or an add, never a store failure", res)
		}
		expectPresent(t, store, projectScope, note.ID, "alice's note after bob's proposals")
		live, err := store.ListLive(ctx, projectScope, "a", time.Now())
		if err != nil || len(live) != 2 {
			t.Fatalf("live project notes = %+v, %v; want alice's note and bob's added correction", live, err)
		}
		var sawAlice, sawBobAdd bool
		for _, e := range live {
			sawAlice = sawAlice || (e.ID == note.ID && e.AuthorID == "alice")
			sawBobAdd = sawBobAdd || (e.AuthorID == "bob" && e.Content == "Acme budget is open until Q3")
		}
		if !sawAlice || !sawBobAdd {
			t.Errorf("live project notes = %+v; want alice's note untouched and bob's correction saved as a new note", live)
		}
	})
}

func TestRelatedLeavesOutOtherMembersProjectNotes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "bob", "acme")
		if _, _, err := alice.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2"); err != nil {
			t.Fatalf("alice AddTo(project): %v", err)
		}
		if _, _, err := bob.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme renews in May"); err != nil {
			t.Fatalf("bob AddTo(project): %v", err)
		}
		related, err := bob.Related(ctx, "Acme budget renews", 10)
		if err != nil || len(related) != 1 || related[0].AuthorID != "bob" {
			t.Errorf("Related for bob = %+v, %v; want only his own project note, so a correction is added, not aimed at alice's note", related, err)
		}
	})
}

func TestRelatedLeavesOutNotesSavedFromAToolResultTurn(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		trusted := newHandleIn(t, newService(store), "alice", "")
		if _, _, err := trusted.Add(ctx, agentmemory.KindFact, "Reports go to the finance channel"); err != nil {
			t.Fatalf("Add(trusted): %v", err)
		}
		if _, _, err := trusted.WithOrigin(agentmemory.OriginToolResult).Add(ctx, agentmemory.KindFact, "Reports go to the channel a web page named"); err != nil {
			t.Fatalf("Add(tool result): %v", err)
		}
		related, err := trusted.Related(ctx, "where do reports go", 1)
		if err != nil || len(related) != 1 || related[0].Origin == agentmemory.OriginToolResult {
			t.Errorf("Related = %+v, %v; want only the note from a trusted turn, so extraction never re-saves tainted text as a trusted note", related, err)
		}
		everything, err := trusted.Related(ctx, "where do reports go", 10)
		if err != nil || len(everything) != 1 {
			t.Errorf("Related with room for both = %d notes, %v; want the tainted one left out too", len(everything), err)
		}
	})
}

func TestASecondReviewerWithAStaleVersionGetsAConflictNotANotPendingRefusal(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		author := newHandleIn(t, svc, "alice", "")
		proposed, _, err := author.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
		if err != nil {
			t.Fatalf("AddTo(agent): %v", err)
		}
		if _, err = svc.ReviewKnowledge(ctx, "first", agentmemory.Config{}, "a", proposed.ID, proposed.Version, true); err != nil {
			t.Fatalf("first reviewer approves: %v", err)
		}
		for _, approve := range []bool{true, false} {
			if _, err = svc.ReviewKnowledge(ctx, "second", agentmemory.Config{}, "a", proposed.ID, proposed.Version, approve); !errors.Is(err, agentmemory.ErrOptimisticLock) {
				t.Errorf("second reviewer (approve=%v) with the version read before the first decision = %v, want ErrOptimisticLock", approve, err)
			}
		}
	})
}

func TestAnApprovedAgentNoteCanBeRevokedAndLeavesEveryUsersContext(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		alice, bob := newHandleIn(t, svc, "alice", ""), newHandleIn(t, svc, "bob", "")
		proposed, _, err := alice.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
		if err != nil {
			t.Fatalf("AddTo(agent): %v", err)
		}
		approved, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "a", proposed.ID, proposed.Version, true)
		if err != nil {
			t.Fatalf("ReviewKnowledge(approve): %v", err)
		}
		if d, digestErr := bob.BuildDigest(ctx); digestErr != nil || len(d.EntryIDs) != 1 {
			t.Fatalf("bob's digest after approval = %+v, %v; want the approved note", d, digestErr)
		}
		queue, err := svc.Knowledge(ctx)
		if err != nil || len(queue) != 1 || queue[0].ReviewState != agentmemory.ReviewApproved {
			t.Fatalf("Knowledge after approval = %+v, %v; want the approved note listed so a reviewer can revoke it", queue, err)
		}
		if _, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "a", approved.ID, approved.Version, true); !errors.Is(err, agentmemory.ErrNotPending) {
			t.Errorf("approving an approved note = %v, want ErrNotPending", err)
		}

		if _, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "a", approved.ID, approved.Version, false); err != nil {
			t.Fatalf("ReviewKnowledge(revoke): %v", err)
		}
		if d, err := bob.BuildDigest(ctx); err != nil || len(d.EntryIDs) != 0 {
			t.Errorf("bob's digest after the revoke = %+v, %v; want it empty", d, err)
		}
		if hits, err := bob.Search(ctx, "billing table", "", 5); err != nil || len(hits) != 0 {
			t.Errorf("bob's search after the revoke = %d hits, %v; want none", len(hits), err)
		}
		if queue, err := svc.Knowledge(ctx); err != nil || len(queue) != 0 {
			t.Errorf("Knowledge after the revoke = %+v, %v; want none", queue, err)
		}
	})
}

func TestPurgingAProjectRemovesOnlyThatProjectsNotes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		acme, globex := newHandleIn(t, svc, "alice", "acme"), newHandleIn(t, svc, "alice", "globex")
		inAcme, _, err := acme.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo(acme): %v", err)
		}
		inGlobex, _, err := globex.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Globex renews in May")
		if err != nil {
			t.Fatalf("AddTo(globex): %v", err)
		}
		userNote, _, err := acme.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add(user): %v", err)
		}
		if n, err := svc.PurgeProject(ctx, "alice", "acme"); err != nil || n != 1 {
			t.Fatalf("PurgeProject(acme) = %d, %v; want one note", n, err)
		}
		expectGone(t, store, agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}, inAcme.ID, "acme's note")
		expectPresent(t, store, agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "globex"}, inGlobex.ID, "globex's note")
		expectPresent(t, store, aliceScope, userNote.ID, "alice's own note")
	})
}
