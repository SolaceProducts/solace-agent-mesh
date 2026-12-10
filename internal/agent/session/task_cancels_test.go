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

func TestTaskCancelIsKeptOnceAndListedUntilPurged(t *testing.T) {
	eachRunningTaskStore(t, func(t *testing.T, store Store) {
		ctx := context.Background()
		first := time.Now().Add(-2 * time.Hour).UTC()
		recent := time.Now().UTC()

		if err := store.RecordTaskCancel(ctx, TaskCancel{TaskID: "old", AppName: "a", RequestedAt: first}); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordTaskCancel(ctx, TaskCancel{TaskID: "new", AppName: "b", RequestedAt: recent}); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordTaskCancel(ctx, TaskCancel{TaskID: "new", AppName: "other", RequestedAt: recent.Add(time.Minute)}); err != nil {
			t.Fatalf("a second cancel for the same task must be ignored, got %v", err)
		}

		got, err := store.ListTaskCancels(ctx, recent.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].TaskID != "new" || got[0].AppName != "b" {
			t.Fatalf("ListTaskCancels = %+v, want only the first cancel of task new", got)
		}
		if got[0].RequestedAt.Sub(recent).Abs() > time.Microsecond {
			t.Fatalf("RequestedAt = %v, want %v", got[0].RequestedAt, recent)
		}

		removed, err := store.PurgeTaskCancels(ctx, recent.Add(-time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if removed != 1 {
			t.Fatalf("PurgeTaskCancels removed %d, want 1", removed)
		}
		all, err := store.ListTaskCancels(ctx, time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != 1 || all[0].TaskID != "new" {
			t.Fatalf("after purge = %+v, want only task new", all)
		}
	})
}

func TestTaskCancelStoreErrorsOnClosedDatabase(t *testing.T) {
	store := newTestSQLStore(t)
	_ = store.db.Close()
	ctx := context.Background()
	if err := store.RecordTaskCancel(ctx, TaskCancel{TaskID: "t", AppName: "a", RequestedAt: time.Now()}); err == nil {
		t.Error("RecordTaskCancel on a closed database must fail")
	}
	if _, err := store.ListTaskCancels(ctx, time.Time{}); err == nil {
		t.Error("ListTaskCancels on a closed database must fail")
	}
	if _, err := store.PurgeTaskCancels(ctx, time.Now()); err == nil {
		t.Error("PurgeTaskCancels on a closed database must fail")
	}
}
