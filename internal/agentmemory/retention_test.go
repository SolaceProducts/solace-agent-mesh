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

var (
	aliceScope = agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}
	bobScope   = agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "bob"}
)

func expectGone(t *testing.T, store agentmemory.Store, scope agentmemory.Scope, id, what string) {
	t.Helper()
	if _, err := store.Get(t.Context(), scope, id); !errors.Is(err, agentmemory.ErrNotFound) {
		t.Errorf("Get(%s %s) = %v, want ErrNotFound", what, id, err)
	}
}

func expectPresent(t *testing.T, store agentmemory.Store, scope agentmemory.Scope, id, what string) {
	t.Helper()
	if _, err := store.Get(t.Context(), scope, id); err != nil {
		t.Errorf("Get(%s %s) = %v, want the row", what, id, err)
	}
}

func TestDeletingANoteRemovesItsEarlierVersions(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)

		first, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("AddByPerson: %v", err)
		}
		second, err := svc.EditByPerson(ctx, "alice", agentmemory.Config{}, first.ID, first.Version, "", "Works in Porto")
		if err != nil {
			t.Fatalf("EditByPerson(first): %v", err)
		}
		third, err := svc.EditByPerson(ctx, "alice", agentmemory.Config{}, second.ID, second.Version, "", "Works in Faro")
		if err != nil {
			t.Fatalf("EditByPerson(second): %v", err)
		}
		expectPresent(t, store, aliceScope, first.ID, "the first version before the delete")

		if err := svc.DeleteByPerson(ctx, "alice", third.ID); err != nil {
			t.Fatalf("DeleteByPerson(third): %v", err)
		}
		for name, id := range map[string]string{"first": first.ID, "second": second.ID, "third": third.ID} {
			expectGone(t, store, aliceScope, id, name+" version after the delete")
		}
	})
}

func TestForgettingANoteRemovesItsEarlierVersions(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newService(store).ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{})
		first, _, err := h.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		next, err := h.Supersede(ctx, first.ID, agentmemory.KindFact, "Works in Porto")
		if err != nil {
			t.Fatalf("Supersede: %v", err)
		}
		if _, err := h.Forget(ctx, next.ID); err != nil {
			t.Fatalf("Forget(%s): %v", next.ID, err)
		}
		expectGone(t, store, aliceScope, first.ID, "the superseded version after Forget")
	})
}

func seedLiveNotes(t *testing.T, store agentmemory.Store) func(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	svc := newService(store)
	mine, err := svc.AddByPerson(ctx, "carol", agentmemory.Config{}, agentmemory.KindFact, "Carol works in Lisbon")
	if err != nil {
		t.Fatalf("AddByPerson(carol): %v", err)
	}
	proposer := svc.ForUser(ctx, "carol", "live-agent", agentmemory.Config{}, agentmemory.Source{})
	proposed, _, err := proposer.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Carol's report lives in the billing table")
	if err != nil {
		t.Fatalf("AddTo(agent): %v", err)
	}
	approved, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "live-agent", proposed.ID, proposed.Version, true)
	if err != nil {
		t.Fatalf("ReviewKnowledge(approve): %v", err)
	}
	return func(t *testing.T) {
		t.Helper()
		expectPresent(t, store, agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "carol"}, mine.ID, "carol's live note")
		expectPresent(t, store, agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "live-agent"}, approved.ID, "the approved agent note")
	}
}

func TestSweepRetentionRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		seed  func(t *testing.T, store agentmemory.Store) (check func(t *testing.T, swept bool))
		after time.Duration
		keep  time.Duration
	}{
		{
			name: "superseded versions go after their grace period",
			seed: func(t *testing.T, store agentmemory.Store) func(*testing.T, bool) {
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
				return func(t *testing.T, swept bool) {
					t.Helper()
					expectPresent(t, store, aliceScope, next.ID, "the current version")
					if swept {
						expectGone(t, store, aliceScope, first.ID, "the superseded version")
					} else {
						expectPresent(t, store, aliceScope, first.ID, "the superseded version")
					}
				}
			},
			after: 25 * time.Hour,
			keep:  23 * time.Hour,
		},
		{
			name: "rejected proposals go after their retention",
			seed: func(t *testing.T, store agentmemory.Store) func(*testing.T, bool) {
				ctx := t.Context()
				svc := newService(store)
				h := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{})
				proposed, _, err := h.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
				if err != nil {
					t.Fatalf("AddTo(agent): %v", err)
				}
				if _, err := svc.ReviewKnowledge(ctx, "reviewer", agentmemory.Config{}, "a", proposed.ID, proposed.Version, false); err != nil {
					t.Fatalf("ReviewKnowledge(reject): %v", err)
				}
				scope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "a"}
				return func(t *testing.T, swept bool) {
					t.Helper()
					if swept {
						expectGone(t, store, scope, proposed.ID, "the rejected proposal")
					} else {
						expectPresent(t, store, scope, proposed.ID, "the rejected proposal")
					}
				}
			},
			after: 31 * 24 * time.Hour,
			keep:  29 * 24 * time.Hour,
		},
		{
			name: "audit rows go after their retention",
			seed: func(t *testing.T, store agentmemory.Store) func(*testing.T, bool) {
				ctx := t.Context()
				svc := newService(store)
				if _, err := svc.AddByPerson(ctx, "alice", agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon"); err != nil {
					t.Fatalf("AddByPerson: %v", err)
				}
				return func(t *testing.T, swept bool) {
					t.Helper()
					events, err := svc.AuditTrail(ctx, "alice", 10)
					if err != nil {
						t.Fatalf("AuditTrail: %v", err)
					}
					if got := len(events); (got == 0) != swept {
						t.Errorf("audit events = %d, want none = %v", got, swept)
					}
				}
			},
			after: 366 * 24 * time.Hour,
			keep:  364 * 24 * time.Hour,
		},
		{
			name: "watermarks go after their retention",
			seed: func(t *testing.T, store agentmemory.Store) func(*testing.T, bool) {
				ctx := t.Context()
				w := agentmemory.Watermark{SessionID: "s1", AgentName: "a", UserID: "alice", SessionUserID: "alice", LastSeenAt: time.Now()}
				if err := store.TouchSession(ctx, w); err != nil {
					t.Fatalf("TouchSession: %v", err)
				}
				return func(t *testing.T, swept bool) {
					t.Helper()
					_, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "a", UserID: "alice"})
					if gone := errors.Is(err, agentmemory.ErrNotFound); gone != swept {
						t.Errorf("GetWatermark(s1) = %v, want gone = %v", err, swept)
					}
				}
			},
			after: 91 * 24 * time.Hour,
			keep:  89 * 24 * time.Hour,
		},
		{
			name: "expired notes go",
			seed: func(t *testing.T, store agentmemory.Store) func(*testing.T, bool) {
				ctx := t.Context()
				e, _, err := store.Add(ctx, aliceScope, agentmemory.NewEntry{
					Kind: agentmemory.KindFact, Content: "Trial ends Friday", Origin: agentmemory.OriginUserTurn,
					CreatorType: agentmemory.CreatorAgent, AuthorID: "alice", ExpiresAt: time.Now().Add(time.Hour),
				})
				if err != nil {
					t.Fatalf("Add: %v", err)
				}
				return func(t *testing.T, swept bool) {
					t.Helper()
					if swept {
						expectGone(t, store, aliceScope, e.ID, "the expired note")
					} else {
						expectPresent(t, store, aliceScope, e.ID, "the note before it expires")
					}
				}
			},
			after: 2 * time.Hour,
			keep:  time.Minute,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stores(t, func(t *testing.T, store agentmemory.Store) {
				check := tc.seed(t, store)
				live := seedLiveNotes(t, store)
				if _, err := store.Sweep(t.Context(), time.Now().Add(tc.keep)); err != nil {
					t.Fatalf("Sweep(now+%v): %v", tc.keep, err)
				}
				check(t, false)
				live(t)
				if _, err := store.Sweep(t.Context(), time.Now().Add(tc.after)); err != nil {
					t.Fatalf("Sweep(now+%v): %v", tc.after, err)
				}
				check(t, true)
				live(t)
				if n, err := store.Sweep(t.Context(), time.Now().Add(tc.after)); err != nil || n != 0 {
					t.Errorf("a second Sweep removed %d rows, %v; want 0, a sweep run twice changes nothing", n, err)
				}
			})
		})
	}
}

func TestEraseStragglersAreHiddenAndSwept(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		straggler, err := agentmemory.SeedEraseStraggler(ctx, store, aliceScope, agentmemory.NewEntry{
			Kind: agentmemory.KindFact, Content: "Works in Lisbon", Origin: agentmemory.OriginUserTurn,
			CreatorType: agentmemory.CreatorAgent, AuthorID: "alice",
		}, "alice", time.Now().Add(time.Minute))
		if err != nil {
			t.Fatalf("SeedEraseStraggler: %v", err)
		}

		now := time.Now()
		if live, err := store.ListLive(ctx, aliceScope, "a", now); err != nil || len(live) != 0 {
			t.Errorf("ListLive with a row written before the erasure = %d rows, %v; want none", len(live), err)
		}
		if listed, err := store.List(ctx, aliceScope, now); err != nil || len(listed) != 0 {
			t.Errorf("List with a row written before the erasure = %d rows, %v; want none", len(listed), err)
		}
		if usage, err := store.Usage(ctx, aliceScope, now); err != nil || usage.Entries != 0 {
			t.Errorf("Usage with a row written before the erasure = %+v, %v; want no entries", usage, err)
		}
		expectPresent(t, store, aliceScope, straggler.ID, "the straggler before the sweep")

		if n, err := store.Sweep(ctx, now); err != nil || n == 0 {
			t.Fatalf("Sweep removed %d rows, %v; want the straggler", n, err)
		}
		expectGone(t, store, aliceScope, straggler.ID, "the straggler after the sweep")
	})
}

func TestErasedPendingProposalsStayOutOfTheReviewQueue(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		scope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "a"}
		if _, err := agentmemory.SeedEraseStraggler(ctx, store, scope, agentmemory.NewEntry{
			Kind: agentmemory.KindProcedure, Content: "Usage data lives in the billing table", Origin: agentmemory.OriginUserTurn,
			CreatorType: agentmemory.CreatorAgent, AuthorID: "alice", ReviewState: agentmemory.ReviewPending,
		}, "alice", time.Now().Add(time.Minute)); err != nil {
			t.Fatalf("SeedEraseStraggler: %v", err)
		}
		if queue, err := store.ListByReview(ctx, agentmemory.ScopeAgent, agentmemory.ReviewPending); err != nil || len(queue) != 0 {
			t.Errorf("ListByReview with an erased author's proposal = %d rows, %v; want none", len(queue), err)
		}
	})
}

func TestSweepDropsWatermarksTouchedBeforeAnErasure(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		if _, err := svc.Erase(ctx, "alice"); err != nil {
			t.Fatalf("Erase(alice): %v", err)
		}
		touched := time.Now().Add(-time.Hour)
		for _, user := range []string{"alice", "bob"} {
			w := agentmemory.Watermark{SessionID: "s-" + user, AgentName: "a", UserID: user, SessionUserID: user, LastSeenAt: touched}
			if err := store.TouchSession(ctx, w); err != nil {
				t.Fatalf("TouchSession(%s): %v", user, err)
			}
		}
		if _, err := store.Sweep(ctx, time.Now()); err != nil {
			t.Fatalf("Sweep: %v", err)
		}
		if _, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-alice", AgentName: "a", UserID: "alice"}); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Errorf("GetWatermark(alice's session, touched before her erasure) = %v, want ErrNotFound", err)
		}
		if _, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s-bob", AgentName: "a", UserID: "bob"}); err != nil {
			t.Errorf("GetWatermark(bob's session) = %v, want it kept", err)
		}
	})
}
