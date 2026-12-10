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

func TestATaskStartedBeforeAnEraseCannotPatchANoteSavedAfterIt(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		oldTask := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{StartedAt: time.Now().Add(-time.Minute)})
		if _, err := svc.Erase(ctx, "alice"); err != nil {
			t.Fatalf("Erase(alice): %v", err)
		}
		newTask := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{StartedAt: time.Now().Add(time.Second)})
		note, _, err := newTask.Add(ctx, agentmemory.KindFact, "Works from Lisbon")
		if err != nil {
			t.Fatalf("write from a task started after the erasure: %v", err)
		}

		if _, _, patchErr := oldTask.Patch(ctx, note.ID, "Lisbon", "Porto"); !errors.Is(patchErr, agentmemory.ErrErased) {
			t.Fatalf("patch from a task started before the erasure = %v, want ErrErased", patchErr)
		}
		got, err := newTask.Search(ctx, "Works from", "", 5)
		if err != nil || len(got) != 1 || got[0].Content != "Works from Lisbon" {
			t.Errorf("the note after the refused patch = %+v, %v; want it unchanged", got, err)
		}
		if _, _, patchErr := newTask.Patch(ctx, note.ID, "Lisbon", "Porto"); patchErr != nil {
			t.Errorf("patch from a task started after the erasure = %v, want it to apply", patchErr)
		}
	})
}
