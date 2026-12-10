// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestSweepRemovesEraseStragglersOfEveryScopeAndAuthor(t *testing.T) {
	t.Parallel()
	projectScope := agentmemory.Scope{Kind: agentmemory.ScopeProject, ID: "acme"}
	agentScope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "a"}
	cases := []struct {
		name   string
		scope  agentmemory.Scope
		author string
	}{
		{"a project note the erased user authored", projectScope, "alice"},
		{"an agent note the erased user authored", agentScope, "alice"},
		{"a note in the erased user's own scope that another author wrote", aliceScope, "someone-else"},
		{"a note in the erased user's own scope with no author", aliceScope, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stores(t, func(t *testing.T, store agentmemory.Store) {
				ctx := t.Context()
				straggler, err := agentmemory.SeedEraseStraggler(ctx, store, tc.scope, agentmemory.NewEntry{
					Kind: agentmemory.KindFact, Content: "Works in Lisbon", Origin: agentmemory.OriginUserTurn,
					CreatorType: agentmemory.CreatorAgent, AuthorID: tc.author,
				}, "alice", time.Now().Add(time.Minute))
				if err != nil {
					t.Fatalf("SeedEraseStraggler: %v", err)
				}
				bystanderScope := tc.scope
				if bystanderScope == aliceScope {
					bystanderScope = bobScope
				}
				bystander, _, err := store.Add(ctx, bystanderScope, agentmemory.NewEntry{
					Kind: agentmemory.KindFact, Content: "Reports to the CFO", Origin: agentmemory.OriginUserTurn,
					CreatorType: agentmemory.CreatorAgent, AuthorID: "bob",
				})
				if err != nil {
					t.Fatalf("Add(bystander): %v", err)
				}
				if _, err := store.Sweep(ctx, time.Now()); err != nil {
					t.Fatalf("Sweep: %v", err)
				}
				expectGone(t, store, tc.scope, straggler.ID, "the straggler")
				expectPresent(t, store, bystanderScope, bystander.ID, "bob's note")
			})
		})
	}
}

func TestDeletingANoteLeavesOtherUsersHistoriesAlone(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		editChain := func(user string) (first, current agentmemory.Entry) {
			first, err := svc.AddByPerson(ctx, user, agentmemory.Config{}, agentmemory.KindFact, user+" works in Lisbon")
			if err != nil {
				t.Fatalf("AddByPerson(%s): %v", user, err)
			}
			current, err = svc.EditByPerson(ctx, user, agentmemory.Config{}, first.ID, first.Version, "", user+" works in Porto")
			if err != nil {
				t.Fatalf("EditByPerson(%s): %v", user, err)
			}
			return first, current
		}
		aliceFirst, aliceCurrent := editChain("alice")
		bobFirst, bobCurrent := editChain("bob")

		if err := svc.DeleteByPerson(ctx, "alice", aliceCurrent.ID); err != nil {
			t.Fatalf("DeleteByPerson(alice): %v", err)
		}
		expectGone(t, store, aliceScope, aliceFirst.ID, "alice's earlier version")
		expectPresent(t, store, bobScope, bobFirst.ID, "bob's earlier version after alice's delete")
		expectPresent(t, store, bobScope, bobCurrent.ID, "bob's current note after alice's delete")
	})
}

func TestForgettingANoteLeavesOtherUsersHistoriesAlone(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		supersede := func(user string) (first, next agentmemory.Entry) {
			h := newHandleIn(t, svc, user, "")
			first, _, err := h.Add(ctx, agentmemory.KindFact, user+" works in Lisbon")
			if err != nil {
				t.Fatalf("Add(%s): %v", user, err)
			}
			next, err = h.Supersede(ctx, first.ID, agentmemory.KindFact, user+" works in Porto")
			if err != nil {
				t.Fatalf("Supersede(%s): %v", user, err)
			}
			return first, next
		}
		_, aliceNext := supersede("alice")
		bobFirst, _ := supersede("bob")

		if _, err := newHandleIn(t, svc, "alice", "").Forget(ctx, aliceNext.ID); err != nil {
			t.Fatalf("Forget(alice's note): %v", err)
		}
		expectPresent(t, store, bobScope, bobFirst.ID, "bob's earlier version after alice's forget")
	})
}

func TestAnEraseThatCannotRecordItsAuditEventRollsBack(t *testing.T) {
	t.Parallel()
	store := newSQLStore(t)
	ctx := t.Context()
	svc := newService(store)
	note, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	touchAt(t, store, "s1", time.Now().Add(-time.Hour))
	if err := agentmemory.BreakAuditTable(ctx, store); err != nil {
		t.Fatalf("BreakAuditTable: %v", err)
	}

	if _, err := svc.Erase(ctx, "alice"); err == nil {
		t.Fatal("Erase with the audit table gone = nil, want the error")
	}
	if _, err := store.Get(ctx, aliceScope, note.ID); errors.Is(err, agentmemory.ErrNotFound) {
		t.Error("a failed erase deleted the note anyway: the delete must roll back with the audit insert")
	}
	if _, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "a", UserID: "alice"}); errors.Is(err, agentmemory.ErrNotFound) {
		t.Error("a failed erase deleted the watermark anyway")
	}
	if settings, err := store.Settings(ctx, "alice"); err != nil || settings.ErasedAt.IsZero() {
		t.Errorf("Settings after a failed erase = %+v, %v; want the erase marker kept so no write from before it lands", settings, err)
	}
}

func TestTheMigrationIndexesEraseAndOptInLookupsByUser(t *testing.T) {
	t.Parallel()
	names, err := agentmemory.IndexNames(t.Context(), newSQLStore(t))
	if err != nil {
		t.Fatalf("IndexNames: %v", err)
	}
	for _, want := range []string{"agent_memories_author_idx", "agent_memory_watermarks_user_only_idx", "agent_memories_review_idx", "agent_memory_audit_at_idx"} {
		if !slices.Contains(names, want) {
			t.Errorf("index %s is missing from the migrated schema %v", want, names)
		}
	}
}
