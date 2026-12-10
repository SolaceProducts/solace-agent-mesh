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

func TestAPersonWhoAddsWhatAnAgentSavedTakesTheNoteOver(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		agent := newHandleIn(t, svc, "alice", "").WithOrigin(agentmemory.OriginToolResult)
		saved, _, err := agent.Add(ctx, agentmemory.KindPreference, "Prefers metric units")
		if err != nil {
			t.Fatalf("agent Add: %v", err)
		}

		mine, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "prefers  Metric units")
		if err != nil {
			t.Fatalf("AddByPerson of text the agent already saved: %v", err)
		}
		if mine.CreatorType != agentmemory.CreatorHuman || mine.Origin != agentmemory.OriginHumanEdit || mine.ID == saved.ID {
			t.Errorf("note after the person added it = %+v; want a new note the person wrote, replacing the agent's %s", mine, saved.ID)
		}
		if _, forgetErr := agent.Forget(ctx, mine.ID); !errors.Is(forgetErr, agentmemory.ErrHumanAuthored) {
			t.Errorf("an agent forgetting the note the person added = %v, want ErrHumanAuthored", forgetErr)
		}
		view, err := svc.UserMemory(ctx, "alice", agentmemory.Config{})
		if err != nil || len(view.Entries) != 1 || view.Entries[0].ID != mine.ID {
			t.Errorf("notes after the person added a duplicate = %+v, %v; want only the person's", view.Entries, err)
		}
		trail, err := svc.AuditTrail(ctx, "alice", 10)
		if err != nil || len(trail) != 3 {
			t.Fatalf("audit events = %d, %v; want the agent's add, then the supersede and the person's add", len(trail), err)
		}
		type step struct {
			action  agentmemory.AuditAction
			entryID string
		}
		got := []step{{trail[0].Action, trail[0].EntryID}, {trail[1].Action, trail[1].EntryID}, {trail[2].Action, trail[2].EntryID}}
		want := []step{{agentmemory.AuditAdd, mine.ID}, {agentmemory.AuditSupersede, saved.ID}, {agentmemory.AuditAdd, saved.ID}}
		if got[0] != want[0] || got[1] != want[1] || got[2].action != agentmemory.AuditAdd || got[2].entryID != saved.ID {
			t.Errorf("audit trail (newest first) = %v, want the person's add of %s, the supersede of %s, then the agent's add", got, mine.ID, saved.ID)
		}
	})
}

func TestAPersonWhoEditsANoteAuditsTheSupersedeOfTheOldOneThenTheAddOfTheNewOne(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		first, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		next, err := svc.EditByPerson(ctx, "alice", agentmemory.Config{}, first.ID, first.Version, "", "Works in Porto")
		if err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		trail, err := svc.AuditTrail(ctx, "alice", 10)
		if err != nil || len(trail) != 3 {
			t.Fatalf("audit events = %d, %v; want the add, the supersede and the add", len(trail), err)
		}
		if trail[0].Action != agentmemory.AuditAdd || trail[0].EntryID != next.ID || trail[1].Action != agentmemory.AuditSupersede || trail[1].EntryID != first.ID {
			t.Errorf("newest audit events = %s %s, %s %s; want the add of %s and the supersede of %s", trail[0].Action, trail[0].EntryID, trail[1].Action, trail[1].EntryID, next.ID, first.ID)
		}
	})
}

func TestAPersonWhoAddsTheirOwnNoteAgainChangesNothing(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		first, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "Always cc my manager")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		second, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "always cc my  manager")
		if err != nil || second.ID != first.ID {
			t.Fatalf("second AddByPerson = %+v, %v; want the note already there", second, err)
		}
		trail, err := svc.AuditTrail(ctx, "alice", 10)
		if err != nil || len(trail) != 1 {
			t.Errorf("audit events = %d, %v; want only the first add", len(trail), err)
		}
	})
}
