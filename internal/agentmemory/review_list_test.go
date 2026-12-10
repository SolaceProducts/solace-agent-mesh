// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestTheReviewListKeepsTheMostRecentlyApprovedNotesAndTheOldestProposals(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		scope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "billing"}
		add := func(state agentmemory.ReviewState, n int) agentmemory.Entry {
			t.Helper()
			e, _, err := store.Add(ctx, scope, agentmemory.NewEntry{
				AgentName: "billing", Kind: agentmemory.KindProcedure, Content: fmt.Sprintf("%s procedure number %d", state, n),
				Origin: agentmemory.OriginUserTurn, CreatorType: agentmemory.CreatorAgent, AuthorID: fmt.Sprintf("author-%d", n),
			})
			if err != nil {
				t.Fatalf("Add %s %d: %v", state, n, err)
			}
			if state == agentmemory.ReviewApproved {
				if e, err = store.SetReview(ctx, scope, e.ID, e.Version, agentmemory.ReviewPending, state); err != nil {
					t.Fatalf("approve %d: %v", n, err)
				}
			}
			return e
		}
		oldestApproved := add(agentmemory.ReviewApproved, 0)
		oldestPending := add(agentmemory.ReviewPending, 0)
		waitingLongest := add(agentmemory.ReviewPending, 1000)
		time.Sleep(5 * time.Millisecond)
		for i := 1; i <= 500; i++ {
			add(agentmemory.ReviewApproved, i)
			add(agentmemory.ReviewPending, i)
		}
		time.Sleep(5 * time.Millisecond)
		newestPending := add(agentmemory.ReviewPending, 501)
		time.Sleep(5 * time.Millisecond)
		justApproved, err := store.SetReview(ctx, scope, waitingLongest.ID, waitingLongest.Version, agentmemory.ReviewPending, agentmemory.ReviewApproved)
		if err != nil {
			t.Fatalf("approve the proposal that waited longest: %v", err)
		}

		approved, err := store.ListByReview(ctx, agentmemory.ScopeAgent, agentmemory.ReviewApproved)
		if err != nil || len(approved) != 500 {
			t.Fatalf("approved list = %d, %v; want 500", len(approved), err)
		}
		if approved[0].ID != justApproved.ID {
			t.Errorf("first approved note = %q, want the one approved last, so a reviewer can always revoke what was just approved", approved[0].Content)
		}
		for _, e := range approved {
			if e.ID == oldestApproved.ID {
				t.Error("the note approved first is listed beyond the 500 cap")
			}
		}

		pending, err := store.ListByReview(ctx, agentmemory.ScopeAgent, agentmemory.ReviewPending)
		if err != nil || len(pending) != 500 {
			t.Fatalf("pending list = %d, %v; want 500", len(pending), err)
		}
		if pending[0].ID != oldestPending.ID {
			t.Errorf("first pending proposal = %q, want the oldest, the one waiting longest", pending[0].Content)
		}
		for _, e := range pending {
			if e.ID == newestPending.ID {
				t.Error("the newest proposal is listed beyond the 500 cap")
			}
		}
	})
}
