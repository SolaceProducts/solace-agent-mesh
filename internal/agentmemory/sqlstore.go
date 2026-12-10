// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

var migrations = dbutil.MigrationSet{
	FS:           migrationFS,
	VersionTable: "agent_memory_goose_version",
	SQLiteDir:    "migrations/sqlite",
	PostgresDir:  "migrations/postgres",
}

const dbTimeLayout = "2006-01-02T15:04:05.000000000Z"

const entryColumns = `id, scope, scope_id, agent_name, kind, content, content_hash, origin,
	source_session_id, source_task_id, creator_type, version, superseded_by,
	use_count, last_used_at, expires_at, created_at, updated_at, author_id, provenance_at, review_state`

const notErasedCondition = `NOT EXISTS (SELECT 1 FROM agent_memory_users u
	WHERE u.user_id = agent_memories.author_id AND u.erased_at IS NOT NULL
	AND u.erased_at > COALESCE(agent_memories.provenance_at, agent_memories.created_at))`

const currentCondition = `scope = ? AND scope_id = ? AND superseded_by IS NULL
	AND (expires_at IS NULL OR expires_at > ?) AND ` + notErasedCondition

const liveCondition = currentCondition + ` AND review_state IN ('none', 'approved')`

const authorBlocked = `EXISTS (SELECT 1 FROM agent_memory_users
	WHERE user_id = ? AND (disabled = ? OR (erased_at IS NOT NULL AND erased_at >= ?)))`

const patchFailed = "patch agent memory: %w"

type SQLStore struct {
	db  *dbutil.DB
	now func() time.Time
}

func NewSQLStore(db *dbutil.DB) *SQLStore {
	return &SQLStore{db: db, now: time.Now}
}

func (s *SQLStore) Migrate(ctx context.Context) error {
	if err := dbutil.MigrateSet(ctx, s.db, migrations); err != nil {
		return fmt.Errorf("migrate agent memory store: %w", err)
	}
	return nil
}

func (s *SQLStore) Close() error { return nil }

func (s *SQLStore) Add(ctx context.Context, scope Scope, e NewEntry) (Entry, bool, error) {
	e, err := validateNew(scope, e)
	if err != nil {
		return Entry{}, false, err
	}
	now := s.now()
	hash := contentHash(e.Content)
	existing, err := s.byHash(ctx, s.db, scope, hash)
	switch {
	case err == nil && !existing.expired(now):
		return existing, false, nil
	case err == nil:
		if _, delErr := s.db.ExecContext(ctx, `DELETE FROM agent_memories WHERE id = ? AND scope = ? AND scope_id = ?`,
			existing.ID, string(scope.Kind), scope.ID); delErr != nil {
			return Entry{}, false, fmt.Errorf("replace expired agent memory: %w", delErr)
		}
	case !errors.Is(err, ErrNotFound):
		return Entry{}, false, err
	}
	entry := newEntryRow(scope, e, uuid.Must(uuid.NewV7()).String(), now)
	err = s.insert(ctx, s.db, entry)
	if dbutil.IsUniqueViolation(err) {
		winner, getErr := s.byHash(ctx, s.db, scope, hash)
		if getErr != nil {
			return Entry{}, false, fmt.Errorf("read concurrently added agent memory: %w", getErr)
		}
		return winner, false, nil
	}
	if err != nil {
		return Entry{}, false, err
	}
	return entry, true, nil
}

func newEntryRow(scope Scope, e NewEntry, id string, now time.Time) Entry {
	return Entry{
		ID: id, Scope: scope, AgentName: e.AgentName, Kind: e.Kind,
		Content: e.Content, ContentHash: contentHash(e.Content), Origin: e.Origin, SourceSessionID: e.SourceSessionID,
		SourceTaskID: e.SourceTaskID, CreatorType: e.CreatorType, Version: 1, ExpiresAt: e.ExpiresAt,
		AuthorID: e.AuthorID, ProvenanceAt: cmp.Or(e.ProvenanceAt, now).UTC(),
		ReviewState: cmp.Or(e.ReviewState, ReviewNone), CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
	}
}

func (s *SQLStore) insert(ctx context.Context, q dbutil.Querier, entry Entry) error {
	res, err := q.ExecContext(ctx, `INSERT INTO agent_memories (`+entryColumns+`)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, NULL, 0, NULL, ?, ?, ?, ?, ?, ?
		WHERE NOT `+authorBlocked,
		entry.ID, string(entry.Scope.Kind), entry.Scope.ID, nullString(entry.AgentName), string(entry.Kind), entry.Content,
		entry.ContentHash, string(entry.Origin), entry.SourceSessionID, entry.SourceTaskID, string(entry.CreatorType),
		nullTime(entry.ExpiresAt), formatDBTime(entry.CreatedAt), formatDBTime(entry.UpdatedAt),
		entry.AuthorID, formatDBTime(entry.ProvenanceAt), string(entry.ReviewState),
		entry.AuthorID, true, formatDBTime(entry.ProvenanceAt))
	if err != nil {
		return fmt.Errorf("insert agent memory: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("insert agent memory: %w", err)
	} else if n == 0 {
		return ErrErased
	}
	return nil
}

func (s *SQLStore) Get(ctx context.Context, scope Scope, id string) (Entry, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE id = ? AND scope = ? AND scope_id = ?`, id, string(scope.Kind), scope.ID)
	return scanEntry(row)
}

func (s *SQLStore) byHash(ctx context.Context, q dbutil.Querier, scope Scope, hash string) (Entry, error) {
	row := q.QueryRowContext(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE scope = ? AND scope_id = ? AND content_hash = ? AND superseded_by IS NULL`,
		string(scope.Kind), scope.ID, hash)
	return scanEntry(row)
}

func (s *SQLStore) Patch(ctx context.Context, scope Scope, id string, version int, content string, by PatchWriter) (Entry, error) {
	if by.AuthorID == "" {
		return Entry{}, ErrInvalidEntry
	}
	now := s.now()
	res, err := s.db.ExecContext(ctx, `UPDATE agent_memories
		SET content = ?, content_hash = ?, version = version + 1, updated_at = ?,
			origin = CASE WHEN ? THEN 'tool_result' ELSE origin END
		WHERE id = ? AND scope = ? AND scope_id = ? AND version = ? AND NOT `+authorBlocked,
		content, contentHash(content), formatDBTime(now), by.Origin == OriginToolResult,
		id, string(scope.Kind), scope.ID, version,
		by.AuthorID, true, formatDBTime(by.StartedAt))
	if dbutil.IsUniqueViolation(err) {
		return Entry{}, ErrDuplicate
	}
	if err != nil {
		return Entry{}, fmt.Errorf(patchFailed, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return Entry{}, fmt.Errorf(patchFailed, err)
	} else if n == 0 {
		if _, err := s.Get(ctx, scope, id); err != nil {
			return Entry{}, err
		}
		var blocked int
		if err := s.db.QueryRowContext(ctx, `SELECT CASE WHEN `+authorBlocked+` THEN 1 ELSE 0 END`,
			by.AuthorID, true, formatDBTime(by.StartedAt)).Scan(&blocked); err != nil {
			return Entry{}, fmt.Errorf(patchFailed, err)
		}
		if blocked == 1 {
			return Entry{}, ErrErased
		}
		return Entry{}, ErrOptimisticLock
	}
	return s.Get(ctx, scope, id)
}

func (s *SQLStore) Delete(ctx context.Context, scope Scope, id string) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE chain(id) AS (
			SELECT id FROM agent_memories WHERE id = ? AND scope = ? AND scope_id = ? AND superseded_by IS NULL
			UNION ALL
			SELECT m.id FROM agent_memories m JOIN chain c ON m.superseded_by = c.id
		) DELETE FROM agent_memories WHERE id IN (SELECT id FROM chain) RETURNING `+entryColumns,
		id, string(scope.Kind), scope.ID)
	if err != nil {
		return nil, fmt.Errorf("delete agent memory: %w", err)
	}
	defer func() { _ = rows.Close() }()
	removed := make([]Entry, 0, 1)
	for rows.Next() {
		e, scanErr := scanEntry(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("delete agent memory (the rows may already be gone): %w", scanErr)
		}
		removed = append(removed, e)
	}
	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("delete agent memory (the rows may already be gone): %w", err)
	}
	if len(removed) == 0 {
		if _, getErr := s.Get(ctx, scope, id); getErr == nil {
			return nil, ErrOptimisticLock
		}
		return nil, ErrNotFound
	}
	return removed, nil
}

func (s *SQLStore) ListLive(ctx context.Context, scope Scope, agentName string, now time.Time) ([]Entry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+entryColumns+` FROM agent_memories
		WHERE `+liveCondition+` AND (agent_name IS NULL OR agent_name = ?)
		ORDER BY updated_at DESC, id DESC`,
		string(scope.Kind), scope.ID, formatDBTime(now), agentName)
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

func (s *SQLStore) Usage(ctx context.Context, scope Scope, now time.Time) (Usage, error) {
	var u Usage
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(LENGTH(content)), 0) FROM agent_memories
		WHERE `+liveCondition, string(scope.Kind), scope.ID, formatDBTime(now)).Scan(&u.Entries, &u.Chars)
	if err != nil {
		return Usage{}, fmt.Errorf("count agent memories: %w", err)
	}
	return u, nil
}

func (s *SQLStore) MarkUsed(ctx context.Context, scope Scope, ids []string, at time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	args := []any{formatDBTime(at), string(scope.Kind), scope.ID}
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE agent_memories SET use_count = use_count + 1, last_used_at = ?
		WHERE scope = ? AND scope_id = ? AND id IN (`+placeholders(len(ids))+`)`, args...)
	if err != nil {
		return fmt.Errorf("mark agent memories used: %w", err)
	}
	return nil
}

type rowScanner interface{ Scan(dest ...any) error }

func scanEntry(row rowScanner) (Entry, error) {
	var (
		e                             Entry
		scope, kind, origin, creator  string
		agentName, supersededBy       sql.NullString
		lastUsed, expires, provenance sql.NullString
		created, updated, review      string
	)
	err := row.Scan(&e.ID, &scope, &e.Scope.ID, &agentName, &kind, &e.Content, &e.ContentHash, &origin,
		&e.SourceSessionID, &e.SourceTaskID, &creator, &e.Version, &supersededBy,
		&e.UseCount, &lastUsed, &expires, &created, &updated, &e.AuthorID, &provenance, &review)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, ErrNotFound
	}
	if err != nil {
		return Entry{}, fmt.Errorf("scan agent memory: %w", err)
	}
	e.Scope.Kind, e.Kind, e.Origin, e.CreatorType = ScopeKind(scope), Kind(kind), Origin(origin), CreatorType(creator)
	e.AgentName, e.SupersededBy = agentName.String, supersededBy.String
	e.LastUsedAt, e.ExpiresAt = parseDBTime(lastUsed.String), parseDBTime(expires.String)
	e.CreatedAt, e.UpdatedAt = parseDBTime(created), parseDBTime(updated)
	e.ProvenanceAt, e.ReviewState = parseDBTime(provenance.String), ReviewState(review)
	return e, nil
}

func formatDBTime(t time.Time) string { return t.UTC().Format(dbTimeLayout) }

func parseDBTime(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func nullString(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

func nullTime(t time.Time) sql.NullString {
	if t.IsZero() {
		return sql.NullString{}
	}
	return sql.NullString{String: formatDBTime(t), Valid: true}
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

var _ Store = (*SQLStore)(nil)
