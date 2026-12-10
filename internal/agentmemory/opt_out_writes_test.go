// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestOptingOutStopsChangesToExistingNotesInATaskAlreadyRunning(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		h := newHandleIn(t, svc, "alice", "")
		note, _, err := h.Add(ctx, agentmemory.KindFact, "Works in Lisbon")
		if err != nil {
			t.Fatalf("Add: %v", err)
		}
		if offErr := svc.SetEnabled(ctx, "alice", false); offErr != nil {
			t.Fatalf("SetEnabled(false): %v", offErr)
		}
		if _, _, patchErr := h.Patch(ctx, note.ID, "Lisbon", "Porto"); !errors.Is(patchErr, agentmemory.ErrErased) {
			t.Errorf("Patch after the opt-out = %v, want ErrErased", patchErr)
		}
		if _, supErr := h.Supersede(ctx, note.ID, agentmemory.KindFact, "Works in Porto"); !errors.Is(supErr, agentmemory.ErrErased) {
			t.Errorf("Supersede after the opt-out = %v, want ErrErased", supErr)
		}
		if _, forgetErr := h.Forget(ctx, note.ID); !errors.Is(forgetErr, agentmemory.ErrErased) {
			t.Errorf("Forget after the opt-out = %v, want ErrErased", forgetErr)
		}
		got, err := store.Get(ctx, aliceScope, note.ID)
		if err != nil || got.Content != "Works in Lisbon" || got.Version != note.Version {
			t.Errorf("note after refused changes = %+v, %v; want it untouched", got, err)
		}
	})
}

func TestUnreadableSettingsFailReadsClosed(t *testing.T) {
	t.Parallel()
	flaky := &settingsFlipStore{Store: agentmemory.NewInMemoryStore()}
	h := newService(flaky).ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Lisbon"); err != nil {
		t.Fatalf("Add: %v", err)
	}
	flaky.broken = true
	if hits, err := h.Search(t.Context(), "Lisbon", "", 5); err == nil || len(hits) != 0 {
		t.Errorf("Search with unreadable settings = %d hits, %v; want an error and no hits", len(hits), err)
	}
	if d, err := h.BuildDigest(t.Context()); err == nil || d.Text != "" {
		t.Errorf("BuildDigest with unreadable settings = %q, %v; want an error and no digest", d.Text, err)
	}
	if hits, err := h.Recall(t.Context(), "Lisbon", nil); err == nil || len(hits) != 0 {
		t.Errorf("Recall with unreadable settings = %d hits, %v; want an error and no hits", len(hits), err)
	}
}

type failingListStore struct {
	agentmemory.Store
}

func (failingListStore) ListLive(context.Context, agentmemory.Scope, string, time.Time) ([]agentmemory.Entry, error) {
	return nil, errors.New("list unavailable")
}

func TestAFailedLookupBehindAFullMemoryIsAStoreFailureNotAFullError(t *testing.T) {
	t.Parallel()
	svc := newService(failingListStore{agentmemory.NewInMemoryStore()})
	h := svc.ForUser(t.Context(), "alice", "a", agentmemory.Config{MaxEntries: 1}, agentmemory.Source{})
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Lisbon"); err != nil {
		t.Fatalf("first Add: %v", err)
	}
	_, _, err := h.Add(t.Context(), agentmemory.KindFact, "Works in Porto")
	var full *agentmemory.FullError
	if err == nil || errors.As(err, &full) {
		t.Errorf("Add past the cap when the duplicate lookup fails = %v; want the store error, not a FullError the caller reads as a refusal", err)
	}
}
