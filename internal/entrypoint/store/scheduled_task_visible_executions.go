// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type ExecutionQuery struct {
	Namespace       string
	UserID          string
	OwnOnly         bool
	TaskID          *string
	A2ATaskID       *string
	ScheduledAfter  *int64
	ScheduledBefore *int64
	Ascending       bool
	Limit           int
	Offset          int
}

func (q ExecutionQuery) where() (string, []any) {
	owner := "(st.user_id = ? OR st.user_id IS NULL)"
	if q.OwnOnly {
		owner = "st.user_id = ?"
	}
	where := "WHERE st.namespace = ? AND st.deleted_at IS NULL AND " + owner
	args := []any{q.Namespace, q.UserID}
	if q.TaskID != nil {
		where += " AND e.scheduled_task_id = ?"
		args = append(args, *q.TaskID)
	}
	if q.A2ATaskID != nil {
		where += " AND e.a2a_task_id = ?"
		args = append(args, *q.A2ATaskID)
	}
	if q.ScheduledAfter != nil {
		where += " AND e.scheduled_for >= ?"
		args = append(args, *q.ScheduledAfter)
	}
	if q.ScheduledBefore != nil {
		where += " AND e.scheduled_for <= ?"
		args = append(args, *q.ScheduledBefore)
	}
	return where, args
}

func (r *ScheduledTaskRepo) FindVisibleExecutions(ctx context.Context, q ExecutionQuery) ([]*ScheduledTaskExecution, error) {
	where, args := q.where()
	order := "DESC"
	if q.Ascending {
		order = "ASC"
	}
	return dbutil.QueryRowPtrs[ScheduledTaskExecution](ctx, r.db,
		`SELECT `+prefixedExecutionColumns+`
		 FROM scheduled_task_executions e
		 JOIN scheduled_tasks st ON st.id = e.scheduled_task_id `+where+
			` ORDER BY e.scheduled_for `+order+`, e.id `+order+` LIMIT ? OFFSET ?`,
		append(args, q.Limit, q.Offset)...)
}

func (r *ScheduledTaskRepo) CountVisibleExecutions(ctx context.Context, q ExecutionQuery) (int, error) {
	where, args := q.where()
	return dbutil.QueryVal[int](ctx, r.db,
		`SELECT COUNT(*) FROM scheduled_task_executions e
		 JOIN scheduled_tasks st ON st.id = e.scheduled_task_id `+where, args...)
}
