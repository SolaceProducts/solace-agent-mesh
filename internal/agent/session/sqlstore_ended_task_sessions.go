// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"database/sql"
	"time"
)

const sessionHeldClause = `EXISTS (SELECT 1 FROM task_checkpoints c WHERE c.app_name = sessions.app_name AND c.session_id = sessions.session_id)
	OR EXISTS (SELECT 1 FROM session_running_tasks r WHERE r.app_name = sessions.app_name AND r.user_id = sessions.user_id AND r.session_id = CAST(sessions.session_id AS TEXT))`

func (s *SQLStore) DeleteEndedTaskSessions(ctx context.Context, after SessionCursor, idleBefore time.Time, pageSize int) (SessionCursor, int, error) {
	page, next, err := s.sessionPage(ctx, after, idleBefore, pageSize)
	if err != nil {
		return after, 0, err
	}
	removed := 0
	for _, c := range page {
		idle, err := s.noMessageSince(ctx, c, idleBefore)
		if err != nil {
			return after, removed, err
		}
		if !idle {
			continue
		}
		res, err := s.db.ExecContext(ctx,
			`DELETE FROM sessions WHERE app_name = ? AND user_id = ? AND session_id = ? AND NOT (`+sessionHeldClause+`)`,
			c.appName, c.userID, c.sessionID)
		if err != nil {
			return after, removed, err
		}
		if n, err := res.RowsAffected(); err == nil && n > 0 {
			s.msgCache.evict(c)
			removed++
		}
	}
	return next, removed, nil
}

func (s *SQLStore) sessionPage(ctx context.Context, after SessionCursor, idleBefore time.Time, pageSize int) ([]msgKey, SessionCursor, error) {
	query := `SELECT app_name, user_id, session_id, updated_at, CASE WHEN metadata LIKE ? THEN 1 ELSE 0 END FROM sessions`
	args := []any{`%"` + EndsWithTaskMetadataKey + `":true%`}
	if !after.AtStart() {
		query += ` WHERE (app_name, user_id, session_id) > (?, ?, ?)`
		args = append(args, after.AppName, after.UserID, after.SessionID)
	}
	query += ` ORDER BY app_name, user_id, session_id LIMIT ?`
	args = append(args, pageSize)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, after, err
	}
	defer func() { _ = rows.Close() }()
	var idle []msgKey
	var last SessionCursor
	seen := 0
	for rows.Next() {
		var c msgKey
		var updated string
		var marked int
		if scanErr := rows.Scan(&c.appName, &c.userID, &c.sessionID, &updated, &marked); scanErr != nil {
			return nil, after, scanErr
		}
		seen++
		last = SessionCursor{AppName: c.appName, UserID: c.userID, SessionID: c.sessionID}
		if at, parseErr := time.Parse(time.RFC3339Nano, updated); marked == 1 && parseErr == nil && at.Before(idleBefore) {
			idle = append(idle, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, after, err
	}
	if seen < pageSize {
		return idle, SessionCursor{}, nil
	}
	return idle, last, nil
}

func (s *SQLStore) noMessageSince(ctx context.Context, c msgKey, idleBefore time.Time) (bool, error) {
	var newest sql.NullString
	err := s.db.QueryRowContext(ctx,
		`SELECT MAX(created_at) FROM session_messages WHERE app_name = ? AND user_id = ? AND session_id = ?`,
		c.appName, c.userID, c.sessionID).Scan(&newest)
	if err != nil {
		return false, err
	}
	if !newest.Valid {
		return true, nil
	}
	at, err := time.Parse(time.RFC3339Nano, newest.String)
	return err == nil && at.Before(idleBefore), nil
}
