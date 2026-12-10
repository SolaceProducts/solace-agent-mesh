// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"testing"
	"time"
)

func TestTaskRestartsCountUpUntilClearedOrPurged(t *testing.T) {
	eachRunningTaskStore(t, func(t *testing.T, store Store) {
		ctx := context.Background()
		old := time.Now().Add(-2 * time.Hour).UTC()
		recent := time.Now().UTC()

		for want := 1; want <= 3; want++ {
			got, err := store.RecordTaskRestart(ctx, "looping", "agent-a", recent)
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Fatalf("restart %d recorded as %d", want, got)
			}
		}
		if got, err := store.RecordTaskRestart(ctx, "stale", "agent-a", old); err != nil || got != 1 {
			t.Fatalf("first restart of another task = %d, %v; want 1", got, err)
		}

		if err := store.ClearTaskRestarts(ctx, "looping"); err != nil {
			t.Fatal(err)
		}
		if got, err := store.RecordTaskRestart(ctx, "looping", "agent-a", recent); err != nil || got != 1 {
			t.Fatalf("restart after a clear = %d, %v; want a new count of 1", got, err)
		}

		removed, err := store.PurgeTaskRestarts(ctx, recent.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if removed != 1 {
			t.Fatalf("PurgeTaskRestarts removed %d, want only the stale task", removed)
		}
		if got, err := store.RecordTaskRestart(ctx, "stale", "agent-a", recent); err != nil || got != 1 {
			t.Fatalf("restart of a purged task = %d, %v; want 1", got, err)
		}
		if got, err := store.RecordTaskRestart(ctx, "looping", "agent-a", recent); err != nil || got != 2 {
			t.Fatalf("restart of a kept task = %d, %v; want 2", got, err)
		}
	})
}

func TestTheRestartPurgeAgeRunsFromTheLastRestart(t *testing.T) {
	eachRunningTaskStore(t, func(t *testing.T, store Store) {
		ctx := context.Background()
		now := time.Now().UTC()
		if _, err := store.RecordTaskRestart(ctx, "slow-loop", "agent-a", now.Add(-30*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := store.RecordTaskRestart(ctx, "slow-loop", "agent-a", now.Add(-time.Minute)); err != nil {
			t.Fatal(err)
		}

		removed, err := store.PurgeTaskRestarts(ctx, now.Add(-24*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if removed != 0 {
			t.Fatalf("PurgeTaskRestarts removed %d, want the count of a task restarted a minute ago kept", removed)
		}
		if got, err := store.RecordTaskRestart(ctx, "slow-loop", "agent-a", now); err != nil || got != 3 {
			t.Fatalf("next restart = %d, %v; want 3", got, err)
		}
	})
}

func TestTaskRestartStoreErrorsOnClosedDatabase(t *testing.T) {
	store := newTestSQLStore(t)
	_ = store.db.Close()
	ctx := context.Background()
	if _, err := store.RecordTaskRestart(ctx, "t", "a", time.Now()); err == nil {
		t.Error("RecordTaskRestart on a closed database must fail")
	}
	if err := store.ClearTaskRestarts(ctx, "t"); err == nil {
		t.Error("ClearTaskRestarts on a closed database must fail")
	}
	if _, err := store.PurgeTaskRestarts(ctx, time.Now()); err == nil {
		t.Error("PurgeTaskRestarts on a closed database must fail")
	}
}
