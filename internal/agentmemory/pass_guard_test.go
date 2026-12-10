// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

var threeNotes = []agentmemory.Proposal{
	{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Uses UTC for every date"},
	{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Prefers metric units"},
	{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeUser, Kind: agentmemory.KindFact, Content: "Works from Lisbon"},
}

func TestApplyStopsAtTheFirstProposalOnceTheGuardSaysTheSessionMoved(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newHandleIn(t, newService(store), "alice", "").WithPassGuard(func(context.Context) error { return agentmemory.ErrPassSuperseded })

		res := h.Apply(ctx, threeNotes)

		if want := (agentmemory.ApplyResult{Stopped: true}); res != want {
			t.Errorf("Apply = %+v, want it stopped with nothing added, refused or failed", res)
		}
		if notes := userNotesOf(t, store); len(notes) != 0 {
			t.Errorf("notes after a stopped pass = %v, want none", notes)
		}
	})
}

func TestApplyKeepsWhatItWroteBeforeTheGuardSaidTheSessionMoved(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var calls atomic.Int32
		h := newHandleIn(t, newService(store), "alice", "").WithPassGuard(func(context.Context) error {
			if calls.Add(1) == 2 {
				return agentmemory.ErrPassSuperseded
			}
			return nil
		})

		res := h.Apply(ctx, threeNotes)

		if !res.Stopped || res.Added != 1 {
			t.Errorf("Apply = %+v, want it stopped after the one note written before the guard objected", res)
		}
		if notes := userNotesOf(t, store); len(notes) != 1 || notes[0] != "Uses UTC for every date" {
			t.Errorf("notes after the stop = %v, want only the first", notes)
		}
	})
}

func TestApplyStopsAtTheFirstGuardThatCannotTellAndCountsOneFailure(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var calls atomic.Int32
		unreadable := errors.New("database is locked")
		h := newHandleIn(t, newService(store), "alice", "").WithPassGuard(func(context.Context) error {
			calls.Add(1)
			return unreadable
		})

		res := h.Apply(ctx, threeNotes)

		if !errors.Is(res.Err, unreadable) {
			t.Errorf("Apply error = %v, want the guard's error", res.Err)
		}
		res.Err = nil
		if want := (agentmemory.ApplyResult{Failed: 1}); res != want {
			t.Errorf("Apply = %+v, want one failure and nothing else", res)
		}
		if got := calls.Load(); got != 1 {
			t.Errorf("guard calls = %d, want 1: the pass stops at the first failure instead of paying for the rest", got)
		}
		if notes := userNotesOf(t, store); len(notes) != 0 {
			t.Errorf("notes = %v, want none", notes)
		}
	})
}

func alwaysSuperseded(context.Context) error { return agentmemory.ErrPassSuperseded }

func projectHandleIn(t *testing.T, svc *agentmemory.Service, user string) *agentmemory.Handle {
	t.Helper()
	return svc.ForUser(t.Context(), user, "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s-" + user, TaskID: "t-" + user, ProjectID: "acme"})
}

func TestAGuardThatObjectsStopsAnUpdateAndLeavesTheNoteAsItWas(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		h := newHandleIn(t, newService(store), "alice", "")
		note, _, err := h.Add(t.Context(), agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}

		res := h.WithPassGuard(alwaysSuperseded).Apply(t.Context(), []agentmemory.Proposal{
			{Action: agentmemory.ProposeUpdate, ID: note.ID, OldText: "blue", Content: "red"},
		})

		if want := (agentmemory.ApplyResult{Stopped: true}); res != want {
			t.Errorf("Apply = %+v, want it stopped with nothing else counted", res)
		}
		if notes := userNotesOf(t, store); len(notes) != 1 || notes[0] != "Globex pilot uses the blue rack" {
			t.Errorf("notes = %v, want the note as it was", notes)
		}
	})
}

func TestAGuardThatObjectsStopsASupersedeAndLeavesTheNoteAsItWas(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		h := newHandleIn(t, newService(store), "alice", "")
		note, _, err := h.Add(t.Context(), agentmemory.KindFact, "Globex pilot uses the blue rack")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}

		res := h.WithPassGuard(alwaysSuperseded).Apply(t.Context(), []agentmemory.Proposal{
			{Action: agentmemory.ProposeSupersede, ID: note.ID, Kind: agentmemory.KindFact, Content: "Globex pilot uses the red rack"},
		})

		if want := (agentmemory.ApplyResult{Stopped: true}); res != want {
			t.Errorf("Apply = %+v, want it stopped with nothing else counted", res)
		}
		if notes := userNotesOf(t, store); len(notes) != 1 || notes[0] != "Globex pilot uses the blue rack" {
			t.Errorf("notes = %v, want the note as it was", notes)
		}
	})
}

func TestAGuardThatObjectsStopsAProjectNote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)

		res := projectHandleIn(t, svc, "alice").WithPassGuard(alwaysSuperseded).Apply(t.Context(), []agentmemory.Proposal{
			{Action: agentmemory.ProposeAdd, Scope: agentmemory.ScopeProject, Kind: agentmemory.KindFact, Content: "Acme budget is frozen to Q2"},
		})

		if want := (agentmemory.ApplyResult{Stopped: true}); res != want {
			t.Errorf("Apply = %+v, want it stopped with nothing else counted", res)
		}
		if notes, err := svc.ProjectMemory(t.Context(), "acme"); err != nil || len(notes) != 0 {
			t.Errorf("project notes = %v, %v; want none", notes, err)
		}
	})
}

func supersedeAnotherMembersProjectNote(t *testing.T, svc *agentmemory.Service, guard func(context.Context) error) agentmemory.ApplyResult {
	t.Helper()
	theirs, _, err := projectHandleIn(t, svc, "bob").AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
	if err != nil {
		t.Fatalf("AddTo: %v", err)
	}
	h := projectHandleIn(t, svc, "alice")
	if guard != nil {
		h = h.WithPassGuard(guard)
	}
	return h.Apply(t.Context(), []agentmemory.Proposal{
		{Action: agentmemory.ProposeSupersede, ID: theirs.ID, Kind: agentmemory.KindFact, Content: "Acme budget is frozen to Q3"},
	})
}

func TestAProposalToReplaceAnotherMembersNoteBecomesANewProjectNote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)

		res := supersedeAnotherMembersProjectNote(t, svc, nil)

		if want := (agentmemory.ApplyResult{Added: 1}); res != want {
			t.Errorf("Apply = %+v, want the replacement added as a new note of her own", res)
		}
	})
}

func TestAGuardThatObjectsStopsTheNewNoteThatTakesThePlaceOfAnotherMembersNote(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)

		res := supersedeAnotherMembersProjectNote(t, svc, alwaysSuperseded)

		if want := (agentmemory.ApplyResult{Stopped: true}); res != want {
			t.Errorf("Apply = %+v, want it stopped with nothing else counted", res)
		}
		if notes, err := svc.ProjectMemory(t.Context(), "acme"); err != nil || len(notes) != 1 || notes[0].AuthorID != "bob" {
			t.Errorf("project notes = %+v, %v; want only the other member's note", notes, err)
		}
	})
}

func TestAHandleWithoutAGuardAppliesEveryProposal(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		h := newHandleIn(t, newService(store), "alice", "")

		res := h.Apply(t.Context(), threeNotes)

		if res.Stopped || res.Added != 3 {
			t.Errorf("Apply = %+v, want all three added", res)
		}
	})
}

func userNotesOf(t *testing.T, store agentmemory.Store) []string {
	t.Helper()
	view, err := newService(store).UserMemory(t.Context(), "alice", agentmemory.Config{})
	if err != nil {
		t.Fatalf("UserMemory: %v", err)
	}
	notes := make([]string, 0, len(view.Entries))
	for _, e := range view.Entries {
		notes = append(notes, e.Content)
	}
	return notes
}
