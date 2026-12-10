// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"testing"
)

const liveAgentsMigration = "live_agents"

var liveAgentNewTables = []string{
	"live_agent_event_queues", "live_agent_practice_runs", "live_agent_scheduler_presence",
	"scheduled_task_approval_waits", "live_agent_threads", "live_agent_run_tool_calls", "live_agent_run_files",
}

var liveAgentAddedColumns = []struct {
	table   string
	columns []string
}{
	{table: "scheduled_tasks", columns: []string{"live_agent_id", "live_agent_held", "live_agent_catch_up_at"}},
	{table: "scheduled_task_executions", columns: []string{
		"reconnect_needed", "event_payload", "catch_up", "awaiting_approval_since", "awaiting_approvers",
		"folded_into", "last_progress_at", "thread_key", "approval_paused_ms",
	}},
}

var liveAgentSchemaProbes = []string{
	`SELECT live_agent_id, live_agent_held, live_agent_catch_up_at FROM scheduled_tasks`,
	`SELECT reconnect_needed, event_payload, catch_up, awaiting_approval_since, awaiting_approvers,
		folded_into, last_progress_at, thread_key, approval_paused_ms FROM scheduled_task_executions`,
	`SELECT subscription_id, removal_attempts, last_removal_error FROM live_agent_event_queues`,
	`SELECT id, a2a_task_id, report, input_tokens FROM live_agent_practice_runs`,
	`SELECT namespace, gateway_id, seen_at FROM live_agent_scheduler_presence`,
	`SELECT execution_id, request_id, expires_ms, answered_ms, holder_instance, action FROM scheduled_task_approval_waits`,
	`SELECT thread_id, session_id, last_run_at FROM live_agent_threads`,
	`SELECT execution_id, call_id, effect, outcome, error_class, description, arg_values, approved_by, declined_by, reason FROM live_agent_run_tool_calls`,
	`SELECT execution_id, filename, version, size_bytes, mime_type, saved_at FROM live_agent_run_files`,
}

func readableLiveAgentSchema(t *testing.T, db *DB) int {
	t.Helper()
	readable := 0
	for _, probe := range liveAgentSchemaProbes {
		rows, err := db.QueryContext(t.Context(), probe)
		if err != nil {
			continue
		}
		rows.Next()
		failed := rows.Err() != nil
		if err := rows.Close(); err != nil {
			t.Fatalf("close %q: %v", probe, err)
		}
		if !failed {
			readable++
		}
	}
	return readable
}

func leftoverLiveAgentSchema(t *testing.T, db *DB) []string {
	t.Helper()
	var left []string
	probe := func(name, query string) {
		rows, err := db.QueryContext(t.Context(), query)
		if err != nil {
			return
		}
		rows.Next()
		failed := rows.Err() != nil
		if err := rows.Close(); err != nil {
			t.Fatalf("close %q: %v", query, err)
		}
		if !failed {
			left = append(left, name)
		}
	}
	for _, table := range liveAgentNewTables {
		probe(table, `SELECT COUNT(*) FROM `+table)
	}
	for _, added := range liveAgentAddedColumns {
		for _, column := range added.columns {
			probe(added.table+"."+column, `SELECT `+column+` FROM `+added.table)
		}
	}
	return left
}

func TestLiveAgentsMigration_AddsTheWholeSchemaAndRemovesItAll(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	version := migrationVersion(t, sqliteMigrations(), liveAgentsMigration)
	if got := readableLiveAgentSchema(t, db); got != len(liveAgentSchemaProbes) {
		t.Fatalf("after up, %d of %d probes read, want all", got, len(liveAgentSchemaProbes))
	}
	wantObjects := len(liveAgentNewTables)
	for _, added := range liveAgentAddedColumns {
		wantObjects += len(added.columns)
	}
	if got := leftoverLiveAgentSchema(t, db); len(got) != wantObjects {
		t.Fatalf("after up, readable objects = %v, want all %d new tables and added columns", got, wantObjects)
	}

	if err := db.MigrateDownTo(ctx, version-1); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", version-1, err)
	}
	if got := readableLiveAgentSchema(t, db); got != 0 {
		t.Fatalf("after down, %d of %d probes read, want none", got, len(liveAgentSchemaProbes))
	}
	if got := leftoverLiveAgentSchema(t, db); len(got) != 0 {
		t.Fatalf("after down, still present: %v", got)
	}

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate back up: %v", err)
	}
	if got := readableLiveAgentSchema(t, db); got != len(liveAgentSchemaProbes) {
		t.Errorf("after re-apply, %d of %d probes read, want all", got, len(liveAgentSchemaProbes))
	}
}

func TestLiveAgentsMigration_DownStopsAtTheLiveAgentsMigration(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	version := migrationVersion(t, sqliteMigrations(), liveAgentsMigration)

	if err := db.MigrateDownTo(ctx, version-1); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", version-1, err)
	}
	var current int64
	if err := db.QueryRowContext(ctx, `SELECT MAX(version_id) FROM gateway_goose_version`).Scan(&current); err != nil {
		t.Fatalf("read the schema version: %v", err)
	}
	if current != version-1 {
		t.Errorf("schema version after down = %d, want %d", current, version-1)
	}
}

func TestLiveAgentsMigration_ColumnsTakeTheirDefaultsWhenOmitted(t *testing.T) {
	db := newTestDB(t)
	ctx := t.Context()
	taskID, execID := "01abcdef-2345-7890-abcd-ef0123456701", "01abcdef-2345-7890-abcd-ef0123456702"
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO scheduled_tasks (id, name, namespace, created_by, schedule_type, schedule_expression, target_agent_name, task_message, source, created_at, updated_at)
			VALUES ($1, 'task', 'ns', 'alice', 'cron', '* * * * *', 'agent', 'msg', 'ui', 1, 1)`, []any{taskID}},
		{`INSERT INTO scheduled_task_executions (id, scheduled_task_id, status, scheduled_for) VALUES ($1, $2, 'completed', 1)`, []any{execID, taskID}},
		{`INSERT INTO live_agent_event_queues (subscription_id, namespace, gateway_id, live_agent_id, queue_name, created_at) VALUES ('sub-1', 'ns', 'gw', 'la-1', 'q', 1)`, nil},
	} {
		if _, err := db.ExecContext(ctx, stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %q: %v", stmt.sql, err)
		}
	}

	var held int
	if err := db.QueryRowContext(ctx, `SELECT live_agent_held FROM scheduled_tasks WHERE id = $1`, taskID).Scan(&held); err != nil {
		t.Fatalf("read the scheduled task default: %v", err)
	}
	if held != 0 {
		t.Errorf("scheduled task live_agent_held = %d, want 0", held)
	}
	var pausedMs int
	if err := db.QueryRowContext(ctx, `SELECT approval_paused_ms FROM scheduled_task_executions WHERE id = $1`, execID).Scan(&pausedMs); err != nil {
		t.Fatalf("read the execution default: %v", err)
	}
	if pausedMs != 0 {
		t.Errorf("execution approval_paused_ms = %d, want 0", pausedMs)
	}

	for _, nullable := range []struct{ table, id, column string }{
		{"scheduled_tasks", taskID, "live_agent_id"},
		{"scheduled_tasks", taskID, "live_agent_catch_up_at"},
		{"scheduled_task_executions", execID, "reconnect_needed"},
		{"scheduled_task_executions", execID, "event_payload"},
		{"scheduled_task_executions", execID, "catch_up"},
		{"scheduled_task_executions", execID, "awaiting_approval_since"},
		{"scheduled_task_executions", execID, "awaiting_approvers"},
		{"scheduled_task_executions", execID, "folded_into"},
		{"scheduled_task_executions", execID, "last_progress_at"},
		{"scheduled_task_executions", execID, "thread_key"},
	} {
		var isNull bool
		if err := db.QueryRowContext(ctx, `SELECT `+nullable.column+` IS NULL FROM `+nullable.table+` WHERE id = $1`, nullable.id).Scan(&isNull); err != nil {
			t.Fatalf("read %s.%s: %v", nullable.table, nullable.column, err)
		}
		if !isNull {
			t.Errorf("%s.%s was not NULL by default", nullable.table, nullable.column)
		}
	}

	var attempts int
	if err := db.QueryRowContext(ctx, `SELECT removal_attempts FROM live_agent_event_queues WHERE subscription_id = 'sub-1'`).Scan(&attempts); err != nil {
		t.Fatalf("read the event queue default: %v", err)
	}
	if attempts != 0 {
		t.Errorf("event queue removal_attempts = %d, want 0", attempts)
	}
}
