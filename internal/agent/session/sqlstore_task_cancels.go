// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"time"
)

func (s *SQLStore) RecordTaskCancel(ctx context.Context, cancel TaskCancel) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO task_cancels (task_id, app_name, requested_at) VALUES (?, ?, ?)
		 ON CONFLICT (task_id) DO NOTHING`,
		cancel.TaskID, cancel.AppName, formatDBTime(cancel.RequestedAt))
	return err
}

func (s *SQLStore) ListTaskCancels(ctx context.Context, since time.Time) ([]TaskCancel, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT task_id, app_name, requested_at FROM task_cancels WHERE requested_at >= ?`,
		formatDBTime(since))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var cancels []TaskCancel
	for rows.Next() {
		var c TaskCancel
		var at string
		if err := rows.Scan(&c.TaskID, &c.AppName, &at); err != nil {
			return cancels, err
		}
		c.RequestedAt, _ = time.Parse(dbTimeLayout, at)
		cancels = append(cancels, c)
	}
	return cancels, rows.Err()
}

func (s *SQLStore) TaskCancelled(ctx context.Context, taskID string) (bool, error) {
	var stored bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM task_cancels WHERE task_id = ?)`, taskID).Scan(&stored)
	return stored, err
}

func (s *SQLStore) PurgeTaskCancels(ctx context.Context, before time.Time) (int, error) {
	result, err := s.db.ExecContext(ctx,
		`DELETE FROM task_cancels WHERE requested_at < ?`, formatDBTime(before))
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	return int(affected), err
}
