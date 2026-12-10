// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

func (s *SQLStore) Supersede(ctx context.Context, scope Scope, id string, version int, e NewEntry) (Entry, error) {
	e, err := validateNew(scope, e)
	if err != nil {
		return Entry{}, err
	}
	now := s.now()
	entry := newEntryRow(scope, e, uuid.Must(uuid.NewV7()).String(), now)
	err = s.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		res, updateErr := tx.ExecContext(ctx, `UPDATE agent_memories
			SET superseded_by = ?, version = version + 1, updated_at = ?
			WHERE id = ? AND scope = ? AND scope_id = ? AND version = ? AND superseded_by IS NULL`,
			entry.ID, formatDBTime(now), id, string(scope.Kind), scope.ID, version)
		if updateErr != nil {
			return fmt.Errorf("supersede agent memory: %w", updateErr)
		}
		if n, rowsErr := res.RowsAffected(); rowsErr != nil {
			return fmt.Errorf("supersede agent memory: %w", rowsErr)
		} else if n == 0 {
			if _, getErr := s.get(ctx, tx, scope, id); getErr != nil {
				return getErr
			}
			return ErrOptimisticLock
		}
		return s.insert(ctx, tx, entry)
	})
	if dbutil.IsUniqueViolation(err) {
		return Entry{}, ErrDuplicate
	}
	if err != nil {
		return Entry{}, err
	}
	return entry, nil
}

func (s *SQLStore) get(ctx context.Context, q dbutil.Querier, scope Scope, id string) (Entry, error) {
	return scanEntry(q.QueryRowContext(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE id = ? AND scope = ? AND scope_id = ?`, id, string(scope.Kind), scope.ID))
}

func (s *SQLStore) List(ctx context.Context, scope Scope, now time.Time) ([]Entry, error) {
	return s.queryEntries(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE `+currentCondition+` AND review_state <> 'rejected'
		ORDER BY updated_at DESC, id DESC`, string(scope.Kind), scope.ID, formatDBTime(now))
}

func (s *SQLStore) ListByReview(ctx context.Context, kind ScopeKind, state ReviewState) ([]Entry, error) {
	order := "created_at, id"
	if state == ReviewApproved {
		order = "updated_at DESC, id DESC"
	}
	return s.queryEntries(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE scope = ? AND review_state = ? AND superseded_by IS NULL AND `+notErasedCondition+`
		ORDER BY `+order+` LIMIT ?`, string(kind), string(state), ReviewQueueLimit)
}

const listProjectAuthorsFailed = "list project memory authors: %w"

func (s *SQLStore) PurgeProject(ctx context.Context, projectID string) (PurgeResult, error) {
	if projectID == "" {
		return PurgeResult{}, ErrNoProject
	}
	var result PurgeResult
	err := s.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT DISTINCT author_id FROM agent_memories
			WHERE scope = ? AND scope_id = ? AND author_id <> ''
			ORDER BY author_id`, string(ScopeProject), projectID)
		if err != nil {
			return fmt.Errorf(listProjectAuthorsFailed, err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var author string
			if scanErr := rows.Scan(&author); scanErr != nil {
				return fmt.Errorf(listProjectAuthorsFailed, scanErr)
			}
			result.Authors = append(result.Authors, author)
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return fmt.Errorf(listProjectAuthorsFailed, rowsErr)
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM agent_memories WHERE scope = ? AND scope_id = ?`, string(ScopeProject), projectID)
		if err != nil {
			return fmt.Errorf("purge project memory: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("purge project memory: %w", err)
		}
		result.Deleted = int(n)
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_memory_watermarks WHERE project_id = ?`, projectID); err != nil {
			return fmt.Errorf("purge project memory watermarks: %w", err)
		}
		return nil
	})
	if err != nil {
		return PurgeResult{}, err
	}
	return result, nil
}

func (s *SQLStore) CountPending(ctx context.Context, agentName, authorID string) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM agent_memories
		WHERE scope = ? AND scope_id = ? AND review_state = ? AND author_id = ? AND superseded_by IS NULL`,
		string(ScopeAgent), agentName, string(ReviewPending), authorID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count pending agent memories: %w", err)
	}
	return n, nil
}

func (s *SQLStore) queryEntries(ctx context.Context, query string, args ...any) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list agent memories: %w", err)
	}
	defer func() { _ = rows.Close() }()
	entries := make([]Entry, 0)
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent memories: %w", err)
	}
	return entries, nil
}

func (s *SQLStore) SetReview(ctx context.Context, scope Scope, id string, version int, from, to ReviewState) (Entry, error) {
	if err := validateReview(scope, from, to); err != nil {
		return Entry{}, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE agent_memories
		SET review_state = ?, version = version + 1, updated_at = ?
		WHERE id = ? AND scope = ? AND scope_id = ? AND version = ? AND review_state = ?`,
		string(to), formatDBTime(s.now()), id, string(scope.Kind), scope.ID, version, string(from))
	if err != nil {
		return Entry{}, fmt.Errorf("review agent memory: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Entry{}, fmt.Errorf("review agent memory: %w", err)
	} else if n == 0 {
		if _, err := s.Get(ctx, scope, id); err != nil {
			return Entry{}, err
		}
		return Entry{}, ErrOptimisticLock
	}
	return s.Get(ctx, scope, id)
}

func (s *SQLStore) Settings(ctx context.Context, userID string) (UserSettings, error) {
	var (
		set     = UserSettings{UserID: userID}
		erased  sql.NullString
		updated string
	)
	err := s.db.QueryRowContext(ctx, `SELECT disabled, erased_at, updated_at FROM agent_memory_users WHERE user_id = ?`,
		userID).Scan(&set.Disabled, &erased, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return set, nil
	}
	if err != nil {
		return UserSettings{}, fmt.Errorf("read agent memory settings: %w", err)
	}
	set.ErasedAt, set.UpdatedAt = parseDBTime(erased.String), parseDBTime(updated)
	return set, nil
}

func (s *SQLStore) SetDisabled(ctx context.Context, userID string, disabled bool, at time.Time) error {
	stamp := formatDBTime(at)
	return s.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		if !disabled {
			if _, err := tx.ExecContext(ctx, `UPDATE agent_memory_watermarks SET distilled_through = ?, distilled_at = ?
				WHERE user_id = ? AND (distilled_through IS NULL OR distilled_through < ?)
				AND EXISTS (SELECT 1 FROM agent_memory_users WHERE user_id = ? AND disabled = ?)`,
				stamp, stamp, userID, stamp, userID, true); err != nil {
				return fmt.Errorf("skip messages written while agent memory was off: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO agent_memory_users (user_id, disabled, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET disabled = excluded.disabled, updated_at = excluded.updated_at`,
			userID, disabled, stamp); err != nil {
			return fmt.Errorf("set agent memory settings: %w", err)
		}
		return nil
	})
}

func (s *SQLStore) Erase(ctx context.Context, userID string, at time.Time) (int, error) {
	if _, err := s.db.ExecContext(ctx, `INSERT INTO agent_memory_users (user_id, erased_at, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET
			erased_at = CASE WHEN agent_memory_users.erased_at IS NULL OR agent_memory_users.erased_at < excluded.erased_at THEN excluded.erased_at ELSE agent_memory_users.erased_at END,
			updated_at = excluded.updated_at`,
		userID, formatDBTime(at), formatDBTime(at)); err != nil {
		return 0, fmt.Errorf("record agent memory erasure: %w", err)
	}
	var deleted int
	err := s.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM agent_memories
			WHERE (scope = ? AND scope_id = ?) OR author_id = ?`, string(ScopeUser), userID, userID)
		if err != nil {
			return fmt.Errorf("erase agent memories: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("erase agent memories: %w", err)
		}
		deleted = int(n)
		if _, err := tx.ExecContext(ctx, `DELETE FROM agent_memory_watermarks WHERE user_id = ?`, userID); err != nil {
			return fmt.Errorf("erase agent memory watermarks: %w", err)
		}
		return s.insertAudit(ctx, tx, AuditEvent{
			At: at, ActorType: ActorHuman, ActorID: userID, Action: AuditErase, SubjectUserID: userID,
		})
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

func (s *SQLStore) Sweep(ctx context.Context, now time.Time) (int, error) {
	total := 0
	for _, step := range []struct {
		what  string
		query string
		args  []any
	}{
		{"agent memories", `DELETE FROM agent_memories
			WHERE (expires_at IS NOT NULL AND expires_at <= ?)
			OR (superseded_by IS NOT NULL AND updated_at <= ?)
			OR (review_state = ? AND updated_at <= ?)
			OR EXISTS (SELECT 1 FROM agent_memory_users u WHERE u.erased_at IS NOT NULL
				AND u.erased_at > COALESCE(agent_memories.provenance_at, agent_memories.created_at)
				AND (u.user_id = agent_memories.author_id
					OR (agent_memories.scope = ? AND agent_memories.scope_id = u.user_id)))`,
			[]any{formatDBTime(now), formatDBTime(now.Add(-SupersededRetention)),
				string(ReviewRejected), formatDBTime(now.Add(-RejectedRetention)), string(ScopeUser)}},
		{"agent memory audit", `DELETE FROM agent_memory_audit WHERE at <= ?`,
			[]any{formatDBTime(now.Add(-AuditRetention))}},
		{"agent memory watermarks", `DELETE FROM agent_memory_watermarks
			WHERE last_seen_at <= ?
			OR EXISTS (SELECT 1 FROM agent_memory_users u WHERE u.user_id = agent_memory_watermarks.user_id
				AND u.erased_at IS NOT NULL AND u.erased_at >= agent_memory_watermarks.last_seen_at)`,
			[]any{formatDBTime(now.Add(-WatermarkRetention))}},
	} {
		res, err := s.db.ExecContext(ctx, step.query, step.args...)
		if err != nil {
			return total, fmt.Errorf("sweep %s: %w", step.what, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return total, fmt.Errorf("sweep %s: %w", step.what, err)
		}
		total += int(n)
	}
	return total, nil
}

func (s *SQLStore) DeleteWatermark(ctx context.Context, key WatermarkKey) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM agent_memory_watermarks WHERE session_id = ? AND agent_name = ? AND user_id = ?`,
		key.SessionID, key.AgentName, key.UserID); err != nil {
		return fmt.Errorf("delete agent memory watermark: %w", err)
	}
	return nil
}

const auditColumns = `id, at, actor_type, actor_id, action, entry_id, scope, scope_id, subject_user_id, origin, source_task_id`

func (s *SQLStore) RecordAudit(ctx context.Context, ev AuditEvent) error {
	return s.insertAudit(ctx, s.db, ev)
}

func (s *SQLStore) insertAudit(ctx context.Context, q dbutil.Querier, ev AuditEvent) error {
	if ev.ID == "" {
		ev.ID = uuid.Must(uuid.NewV7()).String()
	}
	_, err := q.ExecContext(ctx, `INSERT INTO agent_memory_audit (`+auditColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.ID, formatDBTime(ev.At), string(ev.ActorType), ev.ActorID, string(ev.Action), ev.EntryID,
		string(ev.Scope.Kind), ev.Scope.ID, ev.SubjectUserID, string(ev.Origin), ev.SourceTaskID)
	if err != nil {
		return fmt.Errorf("record agent memory audit: %w", err)
	}
	return nil
}

func (s *SQLStore) ListAudit(ctx context.Context, subjectUserID string, limit int) ([]AuditEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+auditColumns+` FROM agent_memory_audit
		WHERE subject_user_id = ? ORDER BY at DESC, id DESC LIMIT ?`, subjectUserID, limit)
	if err != nil {
		return nil, fmt.Errorf("list agent memory audit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	events := make([]AuditEvent, 0)
	for rows.Next() {
		var (
			ev                                   AuditEvent
			at, actorType, action, scope, origin string
		)
		if err := rows.Scan(&ev.ID, &at, &actorType, &ev.ActorID, &action, &ev.EntryID, &scope, &ev.Scope.ID,
			&ev.SubjectUserID, &origin, &ev.SourceTaskID); err != nil {
			return nil, fmt.Errorf("scan agent memory audit: %w", err)
		}
		ev.At, ev.ActorType, ev.Action = parseDBTime(at), ActorType(actorType), AuditAction(action)
		ev.Scope.Kind, ev.Origin = ScopeKind(scope), Origin(origin)
		events = append(events, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agent memory audit: %w", err)
	}
	return events, nil
}

const watermarkColumns = `session_id, agent_name, user_id, session_user_id, project_id,
	distilled_through, last_seen_at, distilled_at, user_uuid`

const watermarkSelect = watermarkColumns + `, attempts, last_attempt_at, next_attempt_at`

func (s *SQLStore) TouchSession(ctx context.Context, w Watermark) error {
	seen := formatDBTime(w.LastSeenAt)
	_, err := s.db.ExecContext(ctx, `INSERT INTO agent_memory_watermarks (`+watermarkColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, NULL, ?)
		ON CONFLICT (session_id, agent_name, user_id) DO UPDATE SET
			session_user_id = excluded.session_user_id,
			project_id = excluded.project_id,
			user_uuid = excluded.user_uuid,
			attempts = 0,
			last_attempt_at = NULL,
			next_attempt_at = NULL,
			last_seen_at = excluded.last_seen_at`,
		w.SessionID, w.AgentName, w.UserID, w.SessionUserID, w.ProjectID, nullTime(w.DistilledThrough), seen, w.UserUUID)
	if err != nil {
		return fmt.Errorf("touch agent memory session: %w", err)
	}
	return nil
}

const dueAgentsLimit = 20

func (s *SQLStore) DueAgentsOutside(ctx context.Context, agentNames []string, idleBefore, now time.Time) ([]string, error) {
	args := []any{formatDBTime(idleBefore), MaxDistillAttempts, formatDBTime(now)}
	outside := ""
	if len(agentNames) > 0 {
		outside = " AND agent_name NOT IN (" + placeholders(len(agentNames)) + ")"
		for _, name := range agentNames {
			args = append(args, name)
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT agent_name FROM agent_memory_watermarks
		WHERE last_seen_at < ? AND (distilled_at IS NULL OR distilled_at < last_seen_at) AND attempts < ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)`+outside+`
		ORDER BY agent_name LIMIT ?`, append(args, dueAgentsLimit)...)
	if err != nil {
		return nil, fmt.Errorf("list agents with due agent memory sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan agent with due agent memory sessions: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list agents with due agent memory sessions: %w", err)
	}
	return names, nil
}

func (s *SQLStore) DueSessions(ctx context.Context, agentNames []string, idleBefore, now time.Time, limit int) ([]Watermark, error) {
	if len(agentNames) == 0 {
		return []Watermark{}, nil
	}
	args := []any{formatDBTime(idleBefore), MaxDistillAttempts, formatDBTime(now)}
	for _, name := range agentNames {
		args = append(args, name)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+watermarkSelect+` FROM agent_memory_watermarks
		WHERE last_seen_at < ? AND (distilled_at IS NULL OR distilled_at < last_seen_at) AND attempts < ? AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
		AND agent_name IN (`+placeholders(len(agentNames))+`)
		ORDER BY COALESCE(last_attempt_at, last_seen_at), session_id LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("list due agent memory sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	due := make([]Watermark, 0)
	for rows.Next() {
		w, err := scanWatermark(rows)
		if err != nil {
			return nil, err
		}
		due = append(due, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list due agent memory sessions: %w", err)
	}
	return due, nil
}

func (s *SQLStore) UserSessions(ctx context.Context, q SessionQuery) ([]Watermark, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+watermarkSelect+` FROM agent_memory_watermarks
		WHERE agent_name = ? AND user_id = ? AND session_user_id = user_id AND (? OR project_id = ?) AND session_id <> ?
		ORDER BY last_seen_at DESC, session_id LIMIT ?`,
		q.AgentName, q.UserID, q.AnyProject, q.ProjectID, q.ExcludeSessionID, q.Limit)
	if err != nil {
		return nil, fmt.Errorf("list user agent memory sessions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	sessions := make([]Watermark, 0)
	for rows.Next() {
		w, err := scanWatermark(rows)
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, w)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list user agent memory sessions: %w", err)
	}
	return sessions, nil
}

func (s *SQLStore) AdvanceWatermark(ctx context.Context, key WatermarkKey, from, to, at time.Time) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE agent_memory_watermarks SET distilled_through = ?, distilled_at = ?, attempts = 0, last_attempt_at = NULL, next_attempt_at = NULL
		WHERE session_id = ? AND agent_name = ? AND user_id = ? AND COALESCE(distilled_through, '') = ?`,
		nullTime(to), nullTime(at), key.SessionID, key.AgentName, key.UserID, nullTime(from).String)
	if err != nil {
		return false, fmt.Errorf("advance agent memory watermark: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("advance agent memory watermark: %w", err)
	}
	return n == 1, nil
}

func (s *SQLStore) SkipSessionThrough(ctx context.Context, sessionID, userID string, through time.Time) (bool, error) {
	stamp := formatDBTime(through)
	res, err := s.db.ExecContext(ctx, `UPDATE agent_memory_watermarks SET distilled_through = ?, distilled_at = ?
		WHERE session_id = ? AND user_id = ? AND (distilled_through IS NULL OR distilled_through < ?)`,
		stamp, stamp, sessionID, userID, stamp)
	if err != nil {
		return false, fmt.Errorf("skip the rest of an agent memory session: %w", err)
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("skip the rest of an agent memory session: %w", err)
	}
	return rows > 0, nil
}

func (s *SQLStore) RecordDistillAttempt(ctx context.Context, key WatermarkKey, attempts int, at, next time.Time) error {
	if _, err := s.db.ExecContext(ctx, `UPDATE agent_memory_watermarks SET attempts = ?, last_attempt_at = ?, next_attempt_at = ?
		WHERE session_id = ? AND agent_name = ? AND user_id = ?`, attempts, formatDBTime(at), formatDBTime(next), key.SessionID, key.AgentName, key.UserID); err != nil {
		return fmt.Errorf("record agent memory distill attempt: %w", err)
	}
	return nil
}

func (s *SQLStore) GetWatermark(ctx context.Context, key WatermarkKey) (Watermark, error) {
	return scanWatermark(s.db.QueryRowContext(ctx, `SELECT `+watermarkSelect+` FROM agent_memory_watermarks
		WHERE session_id = ? AND agent_name = ? AND user_id = ?`, key.SessionID, key.AgentName, key.UserID))
}

func scanWatermark(row rowScanner) (Watermark, error) {
	var (
		w                        Watermark
		through, distilledAt     sql.NullString
		lastAttempt, nextAttempt sql.NullString
		seen                     string
	)
	err := row.Scan(&w.SessionID, &w.AgentName, &w.UserID, &w.SessionUserID, &w.ProjectID, &through, &seen, &distilledAt,
		&w.UserUUID, &w.Attempts, &lastAttempt, &nextAttempt)
	if errors.Is(err, sql.ErrNoRows) {
		return Watermark{}, ErrNotFound
	}
	if err != nil {
		return Watermark{}, fmt.Errorf("scan agent memory watermark: %w", err)
	}
	w.DistilledThrough, w.LastSeenAt, w.DistilledAt = parseDBTime(through.String), parseDBTime(seen), parseDBTime(distilledAt.String)
	w.LastAttemptAt, w.NextAttemptAt = parseDBTime(lastAttempt.String), parseDBTime(nextAttempt.String)
	return w, nil
}
