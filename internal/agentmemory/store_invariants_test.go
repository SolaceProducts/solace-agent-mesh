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

func validNewEntry() agentmemory.NewEntry {
	return agentmemory.NewEntry{
		AgentName: "billing", Kind: agentmemory.KindFact, Content: "Invoices are due in 30 days",
		Origin: agentmemory.OriginUserTurn, CreatorType: agentmemory.CreatorAgent, AuthorID: "alice",
	}
}

func TestTheStoreRefusesANoteThatBreaksTheReviewRule(t *testing.T) {
	t.Parallel()
	agentScope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "billing"}
	userScope := agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}
	cases := []struct {
		name      string
		scope     agentmemory.Scope
		field     string
		value     string
		wantError bool
		wantState agentmemory.ReviewState
	}{
		{"an agent note with no state waits for review", agentScope, "", "", false, agentmemory.ReviewPending},
		{"an agent note cannot arrive approved", agentScope, "reviewState", "approved", true, ""},
		{"an agent note cannot arrive as none", agentScope, "reviewState", "none", true, ""},
		{"an agent note cannot arrive rejected", agentScope, "reviewState", "rejected", true, ""},
		{"a user note with no state is live", userScope, "", "", false, agentmemory.ReviewNone},
		{"a user note cannot wait for review", userScope, "reviewState", "pending", true, ""},
		{"a user note cannot arrive approved", userScope, "reviewState", "approved", true, ""},
		{"a note needs an author", userScope, "authorID", "", true, ""},
		{"a note needs a creator", userScope, "creatorType", "", true, ""},
		{"a note needs a known creator", userScope, "creatorType", "system", true, ""},
		{"a note needs a known origin", userScope, "origin", "guess", true, ""},
		{"a note needs a known kind", userScope, "kind", "rumour", true, ""},
		{"a note needs a known scope", agentmemory.Scope{Kind: "team", ID: "x"}, "", "", true, ""},
		{"a note needs a scope id", agentmemory.Scope{Kind: agentmemory.ScopeUser}, "", "", true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			stores(t, func(t *testing.T, store agentmemory.Store) {
				entry := validNewEntry()
				switch tc.field {
				case "reviewState":
					entry.ReviewState = agentmemory.ReviewState(tc.value)
				case "authorID":
					entry.AuthorID = tc.value
				case "creatorType":
					entry.CreatorType = agentmemory.CreatorType(tc.value)
				case "origin":
					entry.Origin = agentmemory.Origin(tc.value)
				case "kind":
					entry.Kind = agentmemory.Kind(tc.value)
				}
				got, _, err := store.Add(t.Context(), tc.scope, entry)
				if tc.wantError {
					if !errors.Is(err, agentmemory.ErrInvalidEntry) {
						t.Fatalf("Add = %+v, %v; want ErrInvalidEntry", got, err)
					}
					return
				}
				if err != nil || got.ReviewState != tc.wantState {
					t.Fatalf("Add = %+v, %v; want review state %q", got, err, tc.wantState)
				}
			})
		})
	}
}

func TestTheStoreHoldsASupersedingNoteToTheSameRules(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		scope := agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}
		old, _, err := store.Add(ctx, scope, validNewEntry())
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		next := validNewEntry()
		next.Content = "Invoices are due in 45 days"
		next.ReviewState = agentmemory.ReviewApproved
		if _, err := store.Supersede(ctx, scope, old.ID, old.Version, next); !errors.Is(err, agentmemory.ErrInvalidEntry) {
			t.Errorf("Supersede with an approved state on a user note = %v, want ErrInvalidEntry", err)
		}
		if live, err := store.Get(ctx, scope, old.ID); err != nil || live.SupersededBy != "" {
			t.Errorf("note after a refused supersede = %+v, %v; want it untouched", live, err)
		}
	})
}

func TestAReviewDecisionIsApprovedOrRejectedOnAnAgentNoteOnly(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		agentScope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "billing"}
		userScope := agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}
		proposed, _, err := store.Add(ctx, agentScope, validNewEntry())
		if err != nil {
			t.Fatalf("Add(agent): %v", err)
		}
		mine, _, err := store.Add(ctx, userScope, validNewEntry())
		if err != nil {
			t.Fatalf("Add(user): %v", err)
		}
		for _, to := range []agentmemory.ReviewState{agentmemory.ReviewNone, agentmemory.ReviewPending, "", "maybe"} {
			if _, reviewErr := store.SetReview(ctx, agentScope, proposed.ID, proposed.Version, agentmemory.ReviewPending, to); !errors.Is(reviewErr, agentmemory.ErrInvalidEntry) {
				t.Errorf("SetReview(pending to %q) = %v, want ErrInvalidEntry", to, reviewErr)
			}
		}
		if _, userErr := store.SetReview(ctx, userScope, mine.ID, mine.Version, agentmemory.ReviewNone, agentmemory.ReviewApproved); !errors.Is(userErr, agentmemory.ErrInvalidEntry) {
			t.Errorf("SetReview on a user note = %v, want ErrInvalidEntry", userErr)
		}
		approved, err := store.SetReview(ctx, agentScope, proposed.ID, proposed.Version, agentmemory.ReviewPending, agentmemory.ReviewApproved)
		if err != nil || approved.ReviewState != agentmemory.ReviewApproved {
			t.Errorf("SetReview(approved) = %+v, %v", approved, err)
		}
		rejected, err := store.SetReview(ctx, agentScope, proposed.ID, approved.Version, agentmemory.ReviewApproved, agentmemory.ReviewRejected)
		if err != nil || rejected.ReviewState != agentmemory.ReviewRejected {
			t.Errorf("SetReview(rejected) = %+v, %v", rejected, err)
		}
	})
}

func TestTheDatabaseItselfRefusesARowThatBreaksTheRules(t *testing.T) {
	t.Parallel()
	rows := []struct {
		name  string
		patch map[string]any
	}{
		{"an unknown scope", map[string]any{"scope": "team"}},
		{"an unknown kind", map[string]any{"kind": "rumour"}},
		{"an unknown origin", map[string]any{"origin": "guess"}},
		{"an unknown creator", map[string]any{"creator_type": "system"}},
		{"an unknown review state", map[string]any{"scope": "agent", "review_state": "maybe"}},
		{"an agent note that is not under review", map[string]any{"scope": "agent", "review_state": "none"}},
		{"a user note under review", map[string]any{"scope": "user", "review_state": "pending"}},
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := newSQLStore(t)
			if err := agentmemory.InsertRawEntry(t.Context(), store, tc.patch); err == nil {
				t.Errorf("the database accepted %s", tc.name)
			}
		})
	}
	t.Run("a valid row", func(t *testing.T) {
		t.Parallel()
		if err := agentmemory.InsertRawEntry(t.Context(), newSQLStore(t), nil); err != nil {
			t.Errorf("the database refused a valid row: %v", err)
		}
	})
}

func TestTheDatabaseLeavesRoomForAnotherScopeThatIsReviewed(t *testing.T) {
	t.Parallel()
	accepted := []map[string]any{
		{"scope": "agent", "review_state": "pending"},
		{"scope": "agent", "review_state": "approved"},
		{"scope": "agent", "review_state": "rejected"},
		{"scope": "workspace", "review_state": "pending"},
		{"scope": "workspace", "review_state": "approved"},
		{"scope": "workspace", "review_state": "rejected"},
	}
	for _, patch := range accepted {
		if err := agentmemory.InsertRawEntry(t.Context(), newSQLStore(t), patch); err != nil {
			t.Errorf("the database refused %v: a scope other than user and project may carry a review state: %v", patch, err)
		}
	}
	for _, patch := range []map[string]any{
		{"scope": "workspace", "review_state": "none"},
		{"scope": "user", "review_state": "approved"},
		{"scope": "project", "review_state": "pending"},
	} {
		if err := agentmemory.InsertRawEntry(t.Context(), newSQLStore(t), patch); err == nil {
			t.Errorf("the database accepted %v", patch)
		}
	}
}
