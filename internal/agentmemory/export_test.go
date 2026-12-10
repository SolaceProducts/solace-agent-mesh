// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func SeedEraseStraggler(ctx context.Context, s Store, scope Scope, e NewEntry, erasedUser string, erasedAt time.Time) (Entry, error) {
	var (
		entry Entry
		err   error
	)
	switch st := s.(type) {
	case *SQLStore:
		entry = newEntryRow(scope, withReviewState(scope, e), idgen.New(), st.now())
		if insertErr := st.insert(ctx, st.db, entry); insertErr != nil {
			return Entry{}, insertErr
		}
		_, err = st.db.ExecContext(ctx, `INSERT INTO agent_memory_users (user_id, erased_at, updated_at) VALUES (?, ?, ?)
			ON CONFLICT (user_id) DO UPDATE SET erased_at = excluded.erased_at, updated_at = excluded.updated_at`,
			erasedUser, formatDBTime(erasedAt), formatDBTime(erasedAt))
	case *InMemoryStore:
		st.mu.Lock()
		entry = newEntryRow(scope, withReviewState(scope, e), idgen.New(), st.now())
		st.entries[entry.ID] = entry
		u := st.users[erasedUser]
		u.UserID, u.ErasedAt = erasedUser, erasedAt.UTC()
		st.users[erasedUser] = u
		st.mu.Unlock()
	default:
		err = fmt.Errorf("SeedEraseStraggler: unsupported store %T", s)
	}
	return entry, err
}

func withReviewState(scope Scope, e NewEntry) NewEntry {
	if scope.Kind == ScopeAgent {
		e.ReviewState = ReviewPending
	}
	return e
}

func BreakAuditTable(ctx context.Context, s Store) error {
	st, ok := s.(*SQLStore)
	if !ok {
		return fmt.Errorf("BreakAuditTable: unsupported store %T", s)
	}
	_, err := st.db.ExecContext(ctx, `DROP TABLE agent_memory_audit`)
	return err
}

func BreakUsersTable(ctx context.Context, s Store) error {
	st, ok := s.(*SQLStore)
	if !ok {
		return fmt.Errorf("BreakUsersTable: unsupported store %T", s)
	}
	_, err := st.db.ExecContext(ctx, `DROP TABLE agent_memory_users`)
	return err
}

func (s *Service) RegisteredDistillers() map[string]Distiller { return s.registeredDistillers() }

func (s *Service) SetClock(now func() time.Time) { s.now = now }

func (s *Service) SetDistillTimeout(d time.Duration) { s.distillTimeout = d }

func (s *Service) DistillTimeout() time.Duration { return s.distillTimeout }

func IndexNames(ctx context.Context, s Store) ([]string, error) {
	st, ok := s.(*SQLStore)
	if !ok {
		return nil, fmt.Errorf("IndexNames: unsupported store %T", s)
	}
	rows, err := st.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index'`)
	if err != nil {
		rows, err = st.db.QueryContext(ctx, `SELECT indexname FROM pg_indexes`)
		if err != nil {
			return nil, err
		}
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func InsertRawWatermark(ctx context.Context, s Store, sessionID, agentName, userID string) error {
	st, ok := s.(*SQLStore)
	if !ok {
		return fmt.Errorf("InsertRawWatermark: unsupported store %T", s)
	}
	_, err := st.db.ExecContext(ctx, `INSERT INTO agent_memory_watermarks (session_id, agent_name, user_id, session_user_id, last_seen_at)
		VALUES (?, ?, ?, ?, ?)`, sessionID, agentName, userID, userID, formatDBTime(time.Now()))
	return err
}

func InsertRawEntry(ctx context.Context, s Store, patch map[string]any) error {
	st, ok := s.(*SQLStore)
	if !ok {
		return fmt.Errorf("InsertRawEntry: unsupported store %T", s)
	}
	row := map[string]any{
		"id": "0192e3a4-5b6c-7d8e-9f01-23456789abcd", "scope": "user", "scope_id": "alice", "kind": "fact",
		"content": "Invoices are due in 30 days", "content_hash": "h1", "origin": "user_turn", "creator_type": "agent",
		"created_at": "2026-11-25T10:00:00.000Z", "updated_at": "2026-11-25T10:00:00.000Z", "author_id": "alice", "review_state": "none",
	}
	for k, v := range patch {
		row[k] = v
	}
	columns := make([]string, 0, len(row))
	for k := range row {
		columns = append(columns, k)
	}
	slices.Sort(columns)
	args := make([]any, len(columns))
	for i, c := range columns {
		args[i] = row[c]
	}
	_, err := st.db.ExecContext(ctx, `INSERT INTO agent_memories (`+strings.Join(columns, ", ")+`) VALUES (`+
		strings.TrimSuffix(strings.Repeat("?, ", len(columns)), ", ")+`)`, args...)
	return err
}

const (
	DistillBatch        = distillBatch
	PassageMaxChars     = passageMaxChars
	PassageHeadMaxChars = passageHeadMaxChars
	RelativeScoreCut    = relativeScoreCut
)

func (s *Service) WithoutPassageCache() { s.passages = nil }

func (c *passageCache) usage() (entries, bytes int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries), c.used
}
