// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"path/filepath"
	"testing"
)

func TestTaskRecordsOpenRequestIDsMigration(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, err := Open("sqlite:///"+filepath.Join(t.TempDir(), "task_records_open_request_ids.db"), nil)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	version := migrationVersion(t, sqliteMigrations(), "task_records_open_request_ids")
	if err = db.MigrateUpTo(ctx, version-1); err != nil {
		t.Fatalf("migrate up: %v", err)
	}
	const id = "10000000-0000-0000-0000-0000000000c1"
	if _, err = db.ExecContext(ctx,
		`INSERT INTO task_records (task_id, gateway_id, agent_name, user_id, last_seen_at, created_at, waiting_request_id)
		 VALUES (?, 'webui', 'agent-a', 'u1', 1, 1, 'req-before')`, id); err != nil {
		t.Fatalf("seed: %v", err)
	}

	if err = db.MigrateUpTo(ctx, version); err != nil {
		t.Fatalf("migrate up to %d: %v", version, err)
	}
	var rec TaskRecord
	if err = db.QueryRowContext(ctx, `SELECT waiting_request_id, open_request_ids FROM task_records WHERE task_id = ?`, id).
		Scan(&rec.WaitingRequestID, &rec.OpenRequestIDs); err != nil {
		t.Fatal(err)
	}
	if rec.OpenRequestIDs != nil || rec.WaitingOn() != "req-before" {
		t.Fatalf("a row from before the migration keeps its one open question: list %v, open %q", rec.OpenRequestIDs, rec.WaitingOn())
	}
	if _, err = db.ExecContext(ctx,
		`UPDATE task_records SET waiting_request_id = 'req-previous' WHERE task_id = ?`, id); err != nil {
		t.Fatalf("the previous release's write must still work after the migration: %v", err)
	}

	if err = db.MigrateDownTo(ctx, version-1); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if _, err = db.ExecContext(ctx, `SELECT open_request_ids FROM task_records`); err == nil {
		t.Fatal("open_request_ids survived the down migration")
	}
}
