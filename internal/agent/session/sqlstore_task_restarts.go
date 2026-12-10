// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"time"
)

func (s *SQLStore) RecordTaskRestart(ctx context.Context, taskID, appName string, at time.Time) (int, error) {
	var restarts int
	err := s.db.QueryRowContext(ctx,
		`INSERT INTO task_restarts (task_id, app_name, restarts, updated_at) VALUES (?, ?, 1, ?)
		 ON CONFLICT (task_id) DO UPDATE SET restarts = task_restarts.restarts + 1, updated_at = excluded.updated_at
		 RETURNING restarts`,
		taskID, appName, formatDBTime(at)).Scan(&restarts)
	return restarts, err
}

func (s *SQLStore) ClearTaskRestarts(ctx context.Context, taskID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM task_restarts WHERE task_id = ?`, taskID)
	return err
}

func (s *SQLStore) PurgeTaskRestarts(ctx context.Context, before time.Time) (int, error) {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM task_restarts WHERE updated_at < ?`, formatDBTime(before))
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	return int(affected), err
}
