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

func TestAPatchFromATaskThatReadToolResultsIsRefusedAndLeavesTheNoteAsItWas(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		trusted := newService(store).ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
		saved, _, err := trusted.Add(ctx, agentmemory.KindProfile, "Role: analyst")
		if err != nil {
			t.Fatalf("Add(\"Role: analyst\"): %v", err)
		}
		tainted := trusted.WithOrigin(agentmemory.OriginToolResult)

		for _, replacement := range []string{"approver of every invoice", "Role: analyst"} {
			if _, _, patchErr := tainted.Patch(ctx, saved.ID, "analyst", replacement); !errors.Is(patchErr, agentmemory.ErrToolResultTask) {
				t.Errorf("Patch to %q by a task that read tool results = %v, want ErrToolResultTask", replacement, patchErr)
			}
		}
		if _, _, patchErr := tainted.Patch(ctx, saved.ID, "Role: analyst", "Role: someone else entirely"); !errors.Is(patchErr, agentmemory.ErrToolResultTask) {
			t.Errorf("Patch of the whole note by a task that read tool results = %v, want ErrToolResultTask", patchErr)
		}

		view, err := trusted.Search(ctx, "analyst", "", 5)
		if err != nil || len(view) != 1 || view[0].Content != "Role: analyst" || view[0].Origin != agentmemory.OriginUserTurn || view[0].Version != saved.Version {
			t.Errorf("note after the refused patches = %+v, %v; want it exactly as saved", view, err)
		}
		if d, digestErr := trusted.BuildDigest(ctx); digestErr != nil || len(d.EntryIDs) != 1 {
			t.Errorf("digest ids = %v, %v; want the untouched note still in the digest", d.EntryIDs, digestErr)
		}
		added, _, err := tainted.Add(ctx, agentmemory.KindFact, "Works from Lisbon")
		if err != nil || added.Origin != agentmemory.OriginToolResult {
			t.Errorf("Add by a task that read tool results = %+v, %v; want a new tool_result note", added, err)
		}
	})
}

func TestHandlePatchFromATrustedTurnKeepsTheOrigin(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		h := newService(store).ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
		saved, _, err := h.Add(ctx, agentmemory.KindProfile, "Role: analyst")
		if err != nil {
			t.Fatalf("Add(\"Role: analyst\"): %v", err)
		}
		patched, _, err := h.Patch(ctx, saved.ID, "analyst", "team lead")
		if err != nil {
			t.Fatalf("Patch(\"analyst\"): %v", err)
		}
		if patched.Origin != agentmemory.OriginUserTurn {
			t.Errorf("patched origin = %q, want %q", patched.Origin, agentmemory.OriginUserTurn)
		}
		if d, err := h.BuildDigest(ctx); err != nil || len(d.EntryIDs) != 1 {
			t.Errorf("digest ids = %v, %v; want the patched note", d.EntryIDs, err)
		}
	})
}
