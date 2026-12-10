// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func wide(n int) string { return strings.Repeat("é", n) }

func TestCapacityIsCountedInCharactersNotBytes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)

		t.Run("a handle that adds", func(t *testing.T) {
			h := svc.ForUser(ctx, "alice", "a", agentmemory.Config{MaxTotalChars: 40}, agentmemory.Source{})
			_, capacity, err := h.Add(ctx, agentmemory.KindFact, wide(30))
			if err != nil {
				t.Fatalf("Add of 30 characters into a 40-character memory = %v, want it accepted", err)
			}
			if capacity.CharsLeft != 10 {
				t.Errorf("characters left = %d, want 10", capacity.CharsLeft)
			}
		})

		t.Run("a handle that patches", func(t *testing.T) {
			h := svc.ForUser(ctx, "bob", "a", agentmemory.Config{MaxTotalChars: 35}, agentmemory.Source{})
			note, _, err := h.Add(ctx, agentmemory.KindFact, "abcdefghij"+wide(10))
			if err != nil {
				t.Fatalf("Add: %v", err)
			}
			_, capacity, err := h.Patch(ctx, note.ID, "abcdefghij", wide(20))
			if err != nil {
				t.Fatalf("Patch that grows the note by 10 characters in a memory with 15 to spare = %v, want it accepted", err)
			}
			if capacity.CharsLeft != 5 {
				t.Errorf("characters left after the patch = %d, want 5", capacity.CharsLeft)
			}
		})

		t.Run("a person who adds a note", func(t *testing.T) {
			if _, err := svc.AddByPerson(ctx, "carol", agentmemory.Config{MaxTotalChars: 40}, agentmemory.KindFact, wide(30)); err != nil {
				t.Errorf("AddByPerson of 30 characters into a 40-character memory = %v, want it accepted", err)
			}
		})

		t.Run("a reviewer who approves agent knowledge", func(t *testing.T) {
			author := newHandleIn(t, svc, "dave", "")
			proposal, _, err := author.AddTo(ctx, agentmemory.ScopeAgent, agentmemory.KindProcedure, wide(30))
			if err != nil {
				t.Fatalf("AddTo(agent): %v", err)
			}
			if _, err := svc.ReviewKnowledge(ctx, "rita", agentmemory.Config{MaxTotalChars: 40}, "a", proposal.ID, proposal.Version, true); err != nil {
				t.Errorf("approving 30 characters into 40 characters of agent knowledge = %v, want it accepted", err)
			}
		})
	})
}

func TestTheDigestBudgetIsCountedInCharactersNotBytes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newService(store).ForUser(ctx, "alice", "a", agentmemory.Config{DigestMaxChars: 70}, agentmemory.Source{})
		for _, suffix := range []string{"a", "b", "c"} {
			if _, _, err := h.Add(ctx, agentmemory.KindFact, wide(19)+suffix); err != nil {
				t.Fatalf("Add: %v", err)
			}
		}
		digest, err := h.BuildDigest(ctx)
		if err != nil {
			t.Fatalf("BuildDigest: %v", err)
		}
		if len(digest.EntryIDs) != 2 || digest.Omitted != 1 {
			t.Errorf("digest holds %d notes and omits %d, want 2 and 1: two 30-character lines fit a 70-character budget", len(digest.EntryIDs), digest.Omitted)
		}
	})
}
