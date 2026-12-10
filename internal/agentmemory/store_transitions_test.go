// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestAReviewDecisionOnlyMovesAProposalAlongItsAllowedPath(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		scope := agentmemory.Scope{Kind: agentmemory.ScopeAgent, ID: "billing"}
		proposed, _, err := store.Add(ctx, scope, validNewEntry())
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		approved, err := store.SetReview(ctx, scope, proposed.ID, proposed.Version, agentmemory.ReviewPending, agentmemory.ReviewApproved)
		if err != nil {
			t.Fatalf("pending to approved: %v", err)
		}
		if _, err = store.SetReview(ctx, scope, proposed.ID, approved.Version, agentmemory.ReviewApproved, agentmemory.ReviewPending); !errors.Is(err, agentmemory.ErrInvalidEntry) {
			t.Errorf("approved back to pending = %v, want ErrInvalidEntry", err)
		}
		rejected, err := store.SetReview(ctx, scope, proposed.ID, approved.Version, agentmemory.ReviewApproved, agentmemory.ReviewRejected)
		if err != nil {
			t.Fatalf("approved to rejected: %v", err)
		}
		for _, to := range []agentmemory.ReviewState{agentmemory.ReviewApproved, agentmemory.ReviewRejected} {
			if _, err = store.SetReview(ctx, scope, proposed.ID, rejected.Version, agentmemory.ReviewRejected, to); !errors.Is(err, agentmemory.ErrInvalidEntry) {
				t.Errorf("a rejected note to %s = %v, want ErrInvalidEntry: nothing resurrects a rejected note", to, err)
			}
		}
		if _, err = store.SetReview(ctx, scope, proposed.ID, rejected.Version, agentmemory.ReviewPending, agentmemory.ReviewApproved); !errors.Is(err, agentmemory.ErrOptimisticLock) {
			t.Errorf("a decision that names the wrong prior state = %v, want ErrOptimisticLock", err)
		}
		if live, err := store.Get(ctx, scope, proposed.ID); err != nil || live.ReviewState != agentmemory.ReviewRejected {
			t.Errorf("note after the refused decisions = %+v, %v; want it still rejected", live, err)
		}
	})
}

func TestPurgingAnEmptyProjectIdIsRefusedAndTouchesNothing(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		seen := time.Now().Add(-time.Hour).UTC().Truncate(time.Millisecond)
		if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "plain", AgentName: "a", UserID: "bob",
			SessionUserID: "bob", DistilledThrough: seen, LastSeenAt: seen}); err != nil {
			t.Fatalf("TouchSession: %v", err)
		}
		if _, err := store.PurgeProject(ctx, ""); !errors.Is(err, agentmemory.ErrNoProject) {
			t.Errorf("the store's PurgeProject with no project id = %v, want ErrNoProject", err)
		}
		if _, err := newService(store).PurgeProject(ctx, "alice", ""); !errors.Is(err, agentmemory.ErrNoProject) {
			t.Errorf("the service's PurgeProject with no project id = %v, want ErrNoProject", err)
		}
		if _, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "plain", AgentName: "a", UserID: "bob"}); err != nil {
			t.Errorf("a watermark outside any project after the refused purge = %v, want it kept", err)
		}
	})
}

func TestTheServiceHandsOutOnlyTheWatermarkSideOfTheStore(t *testing.T) {
	t.Parallel()
	if _, has := reflect.TypeFor[*agentmemory.Service]().MethodByName("Store"); has {
		t.Error("Service.Store hands the whole store to callers, who could then bypass review and audit")
	}
	method, has := reflect.TypeFor[*agentmemory.Service]().MethodByName("Watermarks")
	if !has || method.Type.NumOut() != 1 || method.Type.Out(0) != reflect.TypeFor[agentmemory.WatermarkStore]() {
		t.Errorf("Service.Watermarks = %v, want it to return the WatermarkStore interface", method.Type)
	}
	for _, banned := range []string{"SetReview", "Add", "Erase", "Delete", "PurgeProject", "Supersede"} {
		if _, found := reflect.TypeFor[agentmemory.WatermarkStore]().MethodByName(banned); found {
			t.Errorf("WatermarkStore carries %s", banned)
		}
	}
}
