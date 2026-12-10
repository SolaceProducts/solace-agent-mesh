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

func TestAnApprovalWithNoKnownLimitsApprovesNothing(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		proposer := svc.ForUser(ctx, "alice", "owner", agentmemory.Config{}, agentmemory.Source{})
		proposal, _, err := proposer.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
		if err != nil {
			t.Fatalf("AddTo: %v", err)
		}

		_, err = svc.ReviewHostedKnowledge(ctx, "rita", "owner", proposal.ID, proposal.Version, true)

		if !errors.Is(err, agentmemory.ErrLimitsUnknown) {
			t.Fatalf("approval with no registered limits = %v, want ErrLimitsUnknown", err)
		}
		pending, err := svc.PendingKnowledge(ctx)
		if err != nil || len(pending) != 1 || pending[0].ReviewState != agentmemory.ReviewPending {
			t.Errorf("proposals after the refused approval = %+v, %v; want it still pending", pending, err)
		}
	})
}

func TestARejectionNeedsNoKnownLimits(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		proposer := svc.ForUser(ctx, "alice", "owner", agentmemory.Config{}, agentmemory.Source{})
		proposal, _, err := proposer.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, "Usage data lives in the billing table")
		if err != nil {
			t.Fatalf("AddTo: %v", err)
		}

		rejected, err := svc.ReviewHostedKnowledge(ctx, "rita", "owner", proposal.ID, proposal.Version, false)

		if err != nil || rejected.ReviewState != agentmemory.ReviewRejected {
			t.Errorf("rejection with no registered limits = %+v, %v; want it rejected", rejected, err)
		}
	})
}

func TestACharacterCapHoldsForARegisteredAgent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		svc.RegisterLimits("owner", agentmemory.Config{MaxTotalChars: 60}, "owner-agent")
		var proposals []agentmemory.Entry
		for _, text := range []string{"Usage data lives in the billing_usage table", "Refunds are issued through the finance desk"} {
			p, _, err := svc.ForUser(ctx, "alice", "owner", agentmemory.Config{}, agentmemory.Source{}).AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, text)
			if err != nil {
				t.Fatalf("AddTo: %v", err)
			}
			proposals = append(proposals, p)
		}

		if _, err := svc.ReviewHostedKnowledge(ctx, "rita", "owner", proposals[0].ID, proposals[0].Version, true); err != nil {
			t.Fatalf("first approval: %v", err)
		}
		_, err := svc.ReviewHostedKnowledge(ctx, "rita", "owner", proposals[1].ID, proposals[1].Version, true)

		var full *agentmemory.FullError
		if !errors.As(err, &full) {
			t.Errorf("second approval past the character cap = %v, want a full-memory refusal", err)
		}
	})
}

func TestReregisteringAnAgentReplacesItsLimitsAndOnlyTheOwnerWithdrawsThem(t *testing.T) {
	t.Parallel()
	svc := newService(agentmemory.NewInMemoryStore())
	first, second := new(int), new(int)
	svc.RegisterLimits("owner", agentmemory.Config{MaxEntries: 1}, first)
	svc.RegisterLimits("owner", agentmemory.Config{MaxEntries: 9}, second)
	if got, known := svc.LimitsFor("owner"); !known || got.MaxEntries != 9 {
		t.Errorf("limits after re-registering = %+v, %v; want the replacement", got, known)
	}

	svc.UnregisterLimits("owner", first)

	if _, known := svc.LimitsFor("owner"); !known {
		t.Error("a replaced owner withdrew the limits of the agent that replaced it")
	}
	svc.UnregisterLimits("owner", second)
	if _, known := svc.LimitsFor("owner"); known {
		t.Error("the current owner could not withdraw its limits")
	}
}
