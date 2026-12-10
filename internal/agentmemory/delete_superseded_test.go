// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestDeletingANoteByTheIdOfAnEarlierVersionIsRefusedAndLeavesTheLiveNoteAlone(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		limits := agentmemory.Config{}
		first, err := svc.AddByPerson(ctx, "alice", limits, agentmemory.KindPreference, "Likes tea")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		if _, err = svc.EditByPerson(ctx, "alice", limits, first.ID, first.Version, "", "Likes green tea"); err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		auditBefore, err := svc.AuditTrail(ctx, "alice", 50)
		if err != nil {
			t.Fatalf("AuditTrail: %v", err)
		}

		if err = svc.DeleteByPerson(ctx, "alice", first.ID); !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Errorf("DeleteByPerson of a superseded version = %v, want ErrOptimisticLock", err)
		}

		view, err := svc.UserMemory(ctx, "alice", limits)
		if err != nil || len(view.Entries) != 1 || view.Entries[0].Content != "Likes green tea" {
			t.Errorf("notes after the refused delete = %+v, %v; want the live note kept", view.Entries, err)
		}
		auditAfter, err := svc.AuditTrail(ctx, "alice", 50)
		if err != nil || len(auditAfter) != len(auditBefore) {
			t.Errorf("audit rows after the refused delete = %d, %v; want %d, none added for a delete that did nothing", len(auditAfter), err, len(auditBefore))
		}
		if err = svc.DeleteByPerson(ctx, "alice", view.Entries[0].ID); err != nil {
			t.Errorf("DeleteByPerson of the live note = %v, want it deleted", err)
		}
	})
}

func TestDeletingAProjectNoteByTheIdOfAnEarlierVersionIsRefusedAndLeavesTheLiveNoteAlone(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		acme := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1", ProjectID: "acme"})
		first, _, err := acme.AddTo(ctx, agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
		if err != nil {
			t.Fatalf("AddTo: %v", err)
		}
		if _, err = acme.Supersede(ctx, first.ID, agentmemory.KindFact, "Acme budget is frozen to Q3"); err != nil {
			t.Fatalf("Supersede: %v", err)
		}

		auditBefore, err := svc.AuditTrail(ctx, "alice", 50)
		if err != nil {
			t.Fatalf("AuditTrail: %v", err)
		}
		if err = svc.DeleteProjectEntry(ctx, "olga", "acme", first.ID); !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Errorf("DeleteProjectEntry of a superseded version = %v, want ErrOptimisticLock", err)
		}

		if auditAfter, auditErr := svc.AuditTrail(ctx, "alice", 50); auditErr != nil || len(auditAfter) != len(auditBefore) {
			t.Errorf("audit rows after the refused project delete = %d, %v; want %d", len(auditAfter), auditErr, len(auditBefore))
		}
		live, err := svc.ProjectMemory(ctx, "acme")
		if err != nil || len(live) != 1 || live[0].Content != "Acme budget is frozen to Q3" {
			t.Errorf("project notes after the refused delete = %+v, %v; want the live note kept", live, err)
		}
		if err = svc.DeleteProjectEntry(ctx, "olga", "acme", live[0].ID); err != nil {
			t.Errorf("DeleteProjectEntry of the live note = %v, want it deleted", err)
		}
	})
}

func TestASecondEraseNeverMovesTheFenceBackwards(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		first := time.Now().UTC().Truncate(time.Millisecond)
		if _, err := store.Erase(ctx, "alice", first); err != nil {
			t.Fatalf("Erase: %v", err)
		}
		if _, err := store.Erase(ctx, "alice", first.Add(-3*time.Second)); err != nil {
			t.Fatalf("second Erase: %v", err)
		}
		settings, err := store.Settings(ctx, "alice")
		if err != nil || !settings.ErasedAt.Equal(first) {
			t.Errorf("erasedAt after an earlier second erase = %v, %v; want it kept at %v", settings.ErasedAt, err, first)
		}
		later := first.Add(5 * time.Second)
		if _, err = store.Erase(ctx, "alice", later); err != nil {
			t.Fatalf("third Erase: %v", err)
		}
		if settings, err = store.Settings(ctx, "alice"); err != nil || !settings.ErasedAt.Equal(later) {
			t.Errorf("erasedAt after a later erase = %v, %v; want it moved to %v", settings.ErasedAt, err, later)
		}
	})
}

func TestTheStoreItselfRefusesToDeleteASupersededNoteAndKeepsItsSuccessor(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		first, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "Likes tea")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		next, err := svc.EditByPerson(ctx, "alice", agentmemory.Config{}, first.ID, first.Version, "", "Likes green tea")
		if err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}
		scope := agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}

		if _, err = store.Delete(ctx, scope, first.ID); !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Errorf("Store.Delete of a superseded id = %v, want ErrOptimisticLock so the check and the act are one step", err)
		}
		if _, err = store.Delete(ctx, scope, "0199a000-0000-7000-8000-00000000ffff"); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Errorf("Store.Delete of an id that never existed = %v, want ErrNotFound", err)
		}
		if got, err := store.Get(ctx, scope, next.ID); err != nil || got.Content != "Likes green tea" {
			t.Errorf("successor after the refused delete = %+v, %v; want it kept", got, err)
		}
	})
}

func TestTheFirstEraseOfAUserWhoOptedOutEarlierStillSetsTheFence(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		optedOut := time.Now().UTC().Truncate(time.Millisecond).Add(-time.Minute)
		if err := store.SetDisabled(ctx, "alice", true, optedOut); err != nil {
			t.Fatalf("SetDisabled: %v", err)
		}
		erasedAt := optedOut.Add(time.Minute)

		if _, err := store.Erase(ctx, "alice", erasedAt); err != nil {
			t.Fatalf("Erase: %v", err)
		}

		settings, err := store.Settings(ctx, "alice")
		if err != nil || !settings.ErasedAt.Equal(erasedAt) {
			t.Errorf("erasedAt after an erase by a user who had opted out = %v, %v; want %v: without it a task started before the erase can still write", settings.ErasedAt, err, erasedAt)
		}
		if !settings.Disabled {
			t.Error("the erase switched memory back on")
		}
	})
}

func TestEditingByTheIdOfAnEarlierVersionIsAConflictLikeDeletingIt(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		first, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindPreference, "Likes tea")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		if _, err = svc.EditByPerson(ctx, "alice", agentmemory.Config{}, first.ID, first.Version, "", "Likes green tea"); err != nil {
			t.Fatalf("EditByPerson: %v", err)
		}

		_, err = svc.EditByPerson(ctx, "alice", agentmemory.Config{}, first.ID, first.Version, "", "Likes black tea")

		if !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Errorf("EditByPerson of a superseded version = %v, want ErrOptimisticLock, the answer a delete of it gets", err)
		}
		if view, viewErr := svc.UserMemory(ctx, "alice", agentmemory.Config{}); viewErr != nil || len(view.Entries) != 1 || view.Entries[0].Content != "Likes green tea" {
			t.Errorf("notes after the refused edit = %+v, %v; want only the successor", view.Entries, viewErr)
		}
	})
}
