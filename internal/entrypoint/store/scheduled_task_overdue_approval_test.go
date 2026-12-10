// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"slices"
	"testing"
	"time"
)

func TestScheduledTaskRepo_FindOverdueExecutionsGivesBackTheTimeSpentWaitingForApprovers(t *testing.T) {
	db := newTestDB(t)
	repo := NewScheduledTaskRepo(db)
	now := int64(100_000_000)
	hour, twoHours := time.Hour.Milliseconds(), 2*time.Hour.Milliseconds()
	task := createScheduledTask(t, repo, "approval-hour", "ns1", func(st *ScheduledTask) { st.TimeoutSeconds = 3600 })
	startedAt := now - 3*hour
	running := func(slug string) string {
		run := newRun(slug, task.ID, "running", startedAt)
		run.StartedAt = &startedAt
		createRun(t, repo, run)
		return run.ID
	}
	paused := func(slug string, ms int64) {
		if _, err := db.ExecContext(t.Context(), `UPDATE scheduled_task_executions SET approval_paused_ms = ? WHERE id = ?`, ms, running(slug)); err != nil {
			t.Fatal(err)
		}
	}
	waiting := func(slug string, since int64, expires *int64) {
		if _, err := db.ExecContext(t.Context(),
			`INSERT INTO scheduled_task_approval_waits (execution_id, request_id, since_ms, approvers, expires_ms) VALUES (?, ?, ?, '[]', ?)`,
			running(slug), "req-"+slug, since, expires); err != nil {
			t.Fatal(err)
		}
	}
	paused("paused-long-enough", twoHours)
	paused("paused-too-short", twoHours-1)
	since := now - 150*time.Minute.Milliseconds()
	waiting("waiting-long-enough", since, new(since+twoHours-ApprovalWaitGraceMs))
	waiting("waiting-too-short", since, new(since+twoHours-ApprovalWaitGraceMs-1))
	waiting("waiting-without-expiry", since, nil)
	running("never-waited")

	runs, err := repo.FindOverdueExecutions(t.Context(), "ns1", now, 60_000)
	if err != nil {
		t.Fatal(err)
	}
	got := runIDs(runs)
	slices.Sort(got)
	want := []string{tid("never-waited"), tid("paused-too-short"), tid("waiting-too-short"), tid("waiting-without-expiry")}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("overdue = %v, want %v", got, want)
	}
}
