// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

func contentHash(content string) string {
	normalized := strings.Join(strings.Fields(strings.ToLower(withoutJoiners(content))), " ")
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:])
}

func (e Entry) expired(now time.Time) bool {
	return !e.ExpiresAt.IsZero() && !e.ExpiresAt.After(now)
}

func (e Entry) current(now time.Time) bool { return e.SupersededBy == "" && !e.expired(now) }

func (e Entry) live(now time.Time) bool { return e.current(now) && e.ReviewState.readable() }

func (e Entry) AutomaticContext() bool {
	return e.Origin != OriginToolResult && e.ReviewState.readable()
}

func (e Entry) readableBy(agentName string) bool {
	return e.AgentName == "" || e.AgentName == agentName
}

type InMemoryStore struct {
	now func() time.Time

	mu         sync.Mutex
	entries    map[string]Entry
	users      map[string]UserSettings
	audit      []AuditEvent
	watermarks map[WatermarkKey]Watermark
}

func NewInMemoryStore() *InMemoryStore {
	return &InMemoryStore{
		now: time.Now, entries: map[string]Entry{}, users: map[string]UserSettings{},
		watermarks: map[WatermarkKey]Watermark{},
	}
}

func (s *InMemoryStore) Add(_ context.Context, scope Scope, e NewEntry) (Entry, bool, error) {
	e, err := validateNew(scope, e)
	if err != nil {
		return Entry{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().UTC()
	hash := contentHash(e.Content)
	for id, existing := range s.entries {
		if existing.Scope != scope || existing.ContentHash != hash || existing.SupersededBy != "" {
			continue
		}
		if !existing.expired(now) {
			return existing, false, nil
		}
		delete(s.entries, id)
	}
	entry := newEntryRow(scope, e, uuid.Must(uuid.NewV7()).String(), now)
	if s.authorBlocked(entry) {
		return Entry{}, false, ErrErased
	}
	s.entries[entry.ID] = entry
	return entry, true, nil
}

func (s *InMemoryStore) Get(_ context.Context, scope Scope, id string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(scope, id)
}

func (s *InMemoryStore) get(scope Scope, id string) (Entry, error) {
	e, ok := s.entries[id]
	if !ok || e.Scope != scope {
		return Entry{}, ErrNotFound
	}
	return e, nil
}

func (s *InMemoryStore) Patch(_ context.Context, scope Scope, id string, version int, content string, by PatchWriter) (Entry, error) {
	if by.AuthorID == "" {
		return Entry{}, ErrInvalidEntry
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.get(scope, id)
	if err != nil {
		return Entry{}, err
	}
	if e.Version != version {
		return Entry{}, ErrOptimisticLock
	}
	if s.userBlocked(by.AuthorID, by.StartedAt) {
		return Entry{}, ErrErased
	}
	hash := contentHash(content)
	for otherID, other := range s.entries {
		if otherID != id && other.Scope == scope && other.ContentHash == hash && other.SupersededBy == "" {
			return Entry{}, ErrDuplicate
		}
	}
	e.Content, e.ContentHash, e.Version, e.UpdatedAt = content, hash, e.Version+1, s.now().UTC()
	if by.Origin == OriginToolResult {
		e.Origin = OriginToolResult
	}
	s.entries[id] = e
	return e, nil
}

func (s *InMemoryStore) Delete(_ context.Context, scope Scope, id string) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.get(scope, id)
	if err != nil {
		return nil, err
	}
	if e.SupersededBy != "" {
		return nil, ErrOptimisticLock
	}
	return s.deleteChain(id, nil), nil
}

func (s *InMemoryStore) deleteChain(id string, removed []Entry) []Entry {
	removed = append(removed, s.entries[id])
	delete(s.entries, id)
	for earlierID, e := range s.entries {
		if e.SupersededBy == id {
			removed = s.deleteChain(earlierID, removed)
		}
	}
	return removed
}

func (s *InMemoryStore) erasedAfterWrite(e Entry) bool {
	u, ok := s.users[e.AuthorID]
	if !ok || e.AuthorID == "" || u.ErasedAt.IsZero() {
		return false
	}
	written := e.ProvenanceAt
	if written.IsZero() {
		written = e.CreatedAt
	}
	return u.ErasedAt.After(written)
}

func (s *InMemoryStore) ListLive(_ context.Context, scope Scope, agentName string, now time.Time) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0)
	for _, e := range s.entries {
		if e.Scope == scope && e.live(now) && e.readableBy(agentName) && !s.erasedAfterWrite(e) {
			out = append(out, e)
		}
	}
	sortNewestFirst(out)
	return out, nil
}

func (s *InMemoryStore) Usage(_ context.Context, scope Scope, now time.Time) (Usage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var u Usage
	for _, e := range s.entries {
		if e.Scope == scope && e.live(now) && !s.erasedAfterWrite(e) {
			u.Entries++
			u.Chars += len([]rune(e.Content))
		}
	}
	return u, nil
}

func (s *InMemoryStore) MarkUsed(_ context.Context, scope Scope, ids []string, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range ids {
		if e, err := s.get(scope, id); err == nil {
			e.UseCount++
			e.LastUsedAt = at.UTC()
			s.entries[id] = e
		}
	}
	return nil
}

func (s *InMemoryStore) Close() error { return nil }

var _ Store = (*InMemoryStore)(nil)
