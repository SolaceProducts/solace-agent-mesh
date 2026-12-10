// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func TestTaskRecordRepo_SetWaitUntilRecordsAndClearsTheWaitAndAReRegisterKeepsIt(t *testing.T) {
	db := newTestDB(t)
	repo := NewTaskRecordRepo(db, "gw-test")
	ctx := context.Background()
	id := idgen.New()
	if _, err := repo.Upsert(ctx, &TaskRecord{TaskID: id, AgentName: "workflow_a", UserID: "u1"}); err != nil {
		t.Fatal(err)
	}

	until := int64(1_900_000_000_000)
	if err := repo.SetWaitUntil(ctx, id, &until); err != nil {
		t.Fatal(err)
	}
	again, err := repo.Upsert(ctx, &TaskRecord{TaskID: id, AgentName: "workflow_a", UserID: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if again.WaitUntil == nil || *again.WaitUntil != until {
		t.Fatalf("wait_until after a re-register = %v, want %d", again.WaitUntil, until)
	}

	if err = repo.SetWaitUntil(ctx, id, nil); err != nil {
		t.Fatal(err)
	}
	rec, err := repo.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.WaitUntil != nil {
		t.Errorf("wait_until after clearing = %d, want none", *rec.WaitUntil)
	}
}

func TestTaskRecordRepo_SetWaitUntilIfHeldWritesOnlyRowsThisInstanceOrNoInstanceHolds(t *testing.T) {
	db := newTestDB(t)
	repo := NewTaskRecordRepo(db, "gw-test")
	before, after := int64(1_800_000_000_000), int64(1_900_000_000_000)

	for _, tc := range []struct {
		name       string
		owner      string
		instanceID string
		until      *int64
		missing    bool
		wantWrote  bool
		wantUntil  *int64
	}{
		{name: "held by no instance", owner: "", instanceID: "gw-a", until: &after, wantWrote: true, wantUntil: &after},
		{name: "held by this instance", owner: "gw-a", instanceID: "gw-a", until: &after, wantWrote: true, wantUntil: &after},
		{name: "held by another instance", owner: "gw-b", instanceID: "gw-a", until: &after, wantUntil: &before},
		{name: "no instance id leaves a held row", owner: "gw-b", instanceID: "", until: &after, wantUntil: &before},
		{name: "no instance id writes an unheld row", owner: "", instanceID: "", until: &after, wantWrote: true, wantUntil: &after},
		{name: "nil clears the wait", owner: "gw-a", instanceID: "gw-a", until: nil, wantWrote: true, wantUntil: nil},
		{name: "no such row", instanceID: "gw-a", until: &after, missing: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			id := idgen.New()
			if !tc.missing {
				if _, err := repo.Upsert(ctx, &TaskRecord{TaskID: id, AgentName: "workflow_a", UserID: "u1", GatewayInstanceID: tc.owner}); err != nil {
					t.Fatal(err)
				}
				if err := repo.SetWaitUntil(ctx, id, &before); err != nil {
					t.Fatal(err)
				}
			}

			wrote, err := repo.SetWaitUntilIfHeld(ctx, id, tc.instanceID, tc.until)
			if err != nil {
				t.Fatalf("SetWaitUntilIfHeld: %v", err)
			}
			if wrote != tc.wantWrote {
				t.Errorf("wrote = %v, want %v", wrote, tc.wantWrote)
			}
			if tc.missing {
				return
			}
			rec, err := repo.Get(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.wantUntil == nil && rec.WaitUntil != nil:
				t.Errorf("wait_until = %d, want none", *rec.WaitUntil)
			case tc.wantUntil != nil && (rec.WaitUntil == nil || *rec.WaitUntil != *tc.wantUntil):
				t.Errorf("wait_until = %v, want %d", rec.WaitUntil, *tc.wantUntil)
			}
		})
	}
}

func TestTaskRecordsWaitUntilMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open("sqlite:///"+filepath.Join(t.TempDir(), "task_records_wait_until.db"), nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	version := migrationVersion(t, sqliteMigrations(), "task_records_wait_until")
	if err = db.MigrateUpTo(ctx, version-1); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	const id = "10000000-0000-0000-0000-0000000000d1"
	if _, err = db.ExecContext(ctx,
		`INSERT INTO task_records (task_id, gateway_id, agent_name, user_id, last_seen_at, created_at)
		 VALUES (?, 'webui', 'workflow_a', 'u1', 1, 1)`, id); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err = db.MigrateUpTo(ctx, version); err != nil {
		t.Fatalf("migrate up to %d: %v", version, err)
	}
	rec, err := NewTaskRecordRepo(db, "webui").Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if rec.WaitUntil != nil {
		t.Fatalf("a row from before the migration must have no wait, got %d", *rec.WaitUntil)
	}
	if _, err = db.ExecContext(ctx,
		`UPDATE task_records SET waiting_request_id = 'req-previous' WHERE task_id = ?`, id); err != nil {
		t.Fatalf("the previous release's write must still work after the migration: %v", err)
	}

	if err = db.MigrateDownTo(ctx, version-1); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if _, err = db.ExecContext(ctx, `SELECT wait_until FROM task_records`); err == nil {
		t.Fatal("wait_until survived the down migration")
	}
}
