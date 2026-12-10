// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

func (s *InMemoryStore) authorBlocked(e Entry) bool {
	return s.userBlocked(e.AuthorID, e.ProvenanceAt)
}

func (s *InMemoryStore) userBlocked(userID string, startedAt time.Time) bool {
	u, ok := s.users[userID]
	return ok && userID != "" && (u.Disabled || (!u.ErasedAt.IsZero() && !u.ErasedAt.Before(startedAt)))
}

func (s *InMemoryStore) Supersede(_ context.Context, scope Scope, id string, version int, e NewEntry) (Entry, error) {
	e, err := validateNew(scope, e)
	if err != nil {
		return Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.get(scope, id)
	if err != nil {
		return Entry{}, err
	}
	if old.Version != version || old.SupersededBy != "" {
		return Entry{}, ErrOptimisticLock
	}
	now := s.now().UTC()
	entry := newEntryRow(scope, e, uuid.Must(uuid.NewV7()).String(), now)
	for otherID, other := range s.entries {
		if otherID != id && other.Scope == scope && other.ContentHash == entry.ContentHash && other.SupersededBy == "" {
			return Entry{}, ErrDuplicate
		}
	}
	if s.authorBlocked(entry) {
		return Entry{}, ErrErased
	}
	old.SupersededBy, old.Version, old.UpdatedAt = entry.ID, old.Version+1, now
	s.entries[id] = old
	s.entries[entry.ID] = entry
	return entry, nil
}

func (s *InMemoryStore) List(_ context.Context, scope Scope, now time.Time) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0)
	for _, e := range s.entries {
		if e.Scope == scope && e.current(now) && e.ReviewState != ReviewRejected && !s.erasedAfterWrite(e) {
			out = append(out, e)
		}
	}
	sortNewestFirst(out)
	return out, nil
}

func sortNewestFirst(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		return cmp.Or(b.UpdatedAt.Compare(a.UpdatedAt), strings.Compare(b.ID, a.ID))
	})
}

func (s *InMemoryStore) ListByReview(_ context.Context, kind ScopeKind, state ReviewState) ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0)
	for _, e := range s.entries {
		if e.Scope.Kind == kind && e.ReviewState == state && e.SupersededBy == "" && !s.erasedAfterWrite(e) {
			out = append(out, e)
		}
	}
	if state == ReviewApproved {
		sortNewestFirst(out)
	} else {
		slices.SortFunc(out, func(a, b Entry) int {
			return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), strings.Compare(a.ID, b.ID))
		})
	}
	return out[:min(len(out), ReviewQueueLimit)], nil
}

func (s *InMemoryStore) PurgeProject(_ context.Context, projectID string) (PurgeResult, error) {
	if projectID == "" {
		return PurgeResult{}, ErrNoProject
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var result PurgeResult
	authors := map[string]bool{}
	for id, e := range s.entries {
		if e.Scope == (Scope{Kind: ScopeProject, ID: projectID}) {
			delete(s.entries, id)
			result.Deleted++
			if e.AuthorID != "" {
				authors[e.AuthorID] = true
			}
		}
	}
	result.Authors = slices.Sorted(maps.Keys(authors))
	for key, w := range s.watermarks {
		if w.ProjectID == projectID {
			delete(s.watermarks, key)
		}
	}
	return result, nil
}

func (s *InMemoryStore) CountPending(_ context.Context, agentName, authorID string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, e := range s.entries {
		if e.Scope == (Scope{Kind: ScopeAgent, ID: agentName}) && e.ReviewState == ReviewPending &&
			e.AuthorID == authorID && e.SupersededBy == "" {
			n++
		}
	}
	return n, nil
}

func (s *InMemoryStore) SetReview(_ context.Context, scope Scope, id string, version int, from, to ReviewState) (Entry, error) {
	if err := validateReview(scope, from, to); err != nil {
		return Entry{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	e, err := s.get(scope, id)
	if err != nil {
		return Entry{}, err
	}
	if e.Version != version || e.ReviewState != from {
		return Entry{}, ErrOptimisticLock
	}
	e.ReviewState, e.Version, e.UpdatedAt = to, e.Version+1, s.now().UTC()
	s.entries[id] = e
	return e, nil
}

func (s *InMemoryStore) Settings(_ context.Context, userID string) (UserSettings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return UserSettings{UserID: userID}, nil
	}
	return u, nil
}

func (s *InMemoryStore) SetDisabled(_ context.Context, userID string, disabled bool, at time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[userID]
	if u.Disabled && !disabled {
		for k, w := range s.watermarks {
			if w.UserID == userID && w.DistilledThrough.Before(at) {
				w.DistilledThrough, w.DistilledAt = at.UTC(), at.UTC()
				s.watermarks[k] = w
			}
		}
	}
	u.UserID, u.Disabled, u.UpdatedAt = userID, disabled, at.UTC()
	s.users[userID] = u
	return nil
}

func (s *InMemoryStore) Erase(_ context.Context, userID string, at time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u := s.users[userID]
	u.UserID, u.UpdatedAt = userID, at.UTC()
	if u.ErasedAt.Before(at) {
		u.ErasedAt = at.UTC()
	}
	s.users[userID] = u
	n := 0
	for id, e := range s.entries {
		if (e.Scope == Scope{Kind: ScopeUser, ID: userID}) || e.AuthorID == userID {
			delete(s.entries, id)
			n++
		}
	}
	for k, w := range s.watermarks {
		if w.UserID == userID {
			delete(s.watermarks, k)
		}
	}
	s.audit = append(s.audit, AuditEvent{
		ID: uuid.Must(uuid.NewV7()).String(), At: at.UTC(), ActorType: ActorHuman, ActorID: userID,
		Action: AuditErase, SubjectUserID: userID,
	})
	return n, nil
}

func (s *InMemoryStore) Sweep(_ context.Context, now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for id, e := range s.entries {
		stale := e.expired(now) ||
			(e.SupersededBy != "" && !e.UpdatedAt.After(now.Add(-SupersededRetention))) ||
			(e.ReviewState == ReviewRejected && !e.UpdatedAt.After(now.Add(-RejectedRetention))) ||
			s.erasedAfterWrite(e) ||
			s.userScopeErased(e)
		if stale {
			delete(s.entries, id)
			n++
		}
	}
	kept := s.audit[:0]
	for _, ev := range s.audit {
		if ev.At.After(now.Add(-AuditRetention)) {
			kept = append(kept, ev)
		} else {
			n++
		}
	}
	s.audit = kept
	for k, w := range s.watermarks {
		if !w.LastSeenAt.After(now.Add(-WatermarkRetention)) || s.watermarkErased(w) {
			delete(s.watermarks, k)
			n++
		}
	}
	return n, nil
}

func (s *InMemoryStore) userScopeErased(e Entry) bool {
	if e.Scope.Kind != ScopeUser {
		return false
	}
	u, ok := s.users[e.Scope.ID]
	if !ok || u.ErasedAt.IsZero() {
		return false
	}
	written := e.ProvenanceAt
	if written.IsZero() {
		written = e.CreatedAt
	}
	return u.ErasedAt.After(written)
}

func (s *InMemoryStore) watermarkErased(w Watermark) bool {
	u, ok := s.users[w.UserID]
	return ok && !u.ErasedAt.IsZero() && !u.ErasedAt.Before(w.LastSeenAt)
}

func (s *InMemoryStore) DeleteWatermark(_ context.Context, key WatermarkKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.watermarks, key)
	return nil
}

func (s *InMemoryStore) RecordAudit(_ context.Context, ev AuditEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev.ID == "" {
		ev.ID = uuid.Must(uuid.NewV7()).String()
	}
	s.audit = append(s.audit, ev)
	return nil
}

func (s *InMemoryStore) ListAudit(_ context.Context, subjectUserID string, limit int) ([]AuditEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEvent, 0)
	for _, ev := range slices.Backward(s.audit) {
		if ev.SubjectUserID == subjectUserID && len(out) < limit {
			out = append(out, ev)
		}
	}
	return out, nil
}

func (s *InMemoryStore) TouchSession(_ context.Context, w Watermark) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := w.Key()
	if old, ok := s.watermarks[key]; ok {
		w.DistilledThrough, w.DistilledAt = old.DistilledThrough, old.DistilledAt
	} else {
		w.DistilledAt = time.Time{}
	}
	w.Attempts, w.LastAttemptAt, w.NextAttemptAt = 0, time.Time{}, time.Time{}
	s.watermarks[key] = w
	return nil
}

func (s *InMemoryStore) DueAgentsOutside(_ context.Context, agentNames []string, idleBefore, now time.Time) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seen := map[string]bool{}
	for _, w := range s.watermarks {
		if !slices.Contains(agentNames, w.AgentName) && w.LastSeenAt.Before(idleBefore) && w.Attempts < MaxDistillAttempts && !w.NextAttemptAt.After(now) &&
			(w.DistilledAt.IsZero() || w.DistilledAt.Before(w.LastSeenAt)) {
			seen[w.AgentName] = true
		}
	}
	return slices.Sorted(maps.Keys(seen))[:min(len(seen), dueAgentsLimit)], nil
}

func (s *InMemoryStore) DueSessions(_ context.Context, agentNames []string, idleBefore, now time.Time, limit int) ([]Watermark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	due := make([]Watermark, 0)
	for _, w := range s.watermarks {
		if slices.Contains(agentNames, w.AgentName) && w.LastSeenAt.Before(idleBefore) && w.Attempts < MaxDistillAttempts && !w.NextAttemptAt.After(now) &&
			(w.DistilledAt.IsZero() || w.DistilledAt.Before(w.LastSeenAt)) {
			due = append(due, w)
		}
	}
	slices.SortFunc(due, func(a, b Watermark) int {
		return cmp.Or(attemptOrder(a).Compare(attemptOrder(b)), strings.Compare(a.SessionID, b.SessionID))
	})
	return due[:min(len(due), limit)], nil
}

func attemptOrder(w Watermark) time.Time {
	if w.LastAttemptAt.IsZero() {
		return w.LastSeenAt
	}
	return w.LastAttemptAt
}

func (s *InMemoryStore) RecordDistillAttempt(_ context.Context, key WatermarkKey, attempts int, at, next time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watermarks[key]
	if !ok {
		return nil
	}
	w.Attempts, w.LastAttemptAt, w.NextAttemptAt = attempts, at.UTC(), next.UTC()
	s.watermarks[key] = w
	return nil
}

func (s *InMemoryStore) UserSessions(_ context.Context, q SessionQuery) ([]Watermark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sessions := make([]Watermark, 0)
	for _, w := range s.watermarks {
		if w.AgentName == q.AgentName && w.UserID == q.UserID && w.SessionUserID == w.UserID && (q.AnyProject || w.ProjectID == q.ProjectID) && w.SessionID != q.ExcludeSessionID {
			sessions = append(sessions, w)
		}
	}
	slices.SortFunc(sessions, func(a, b Watermark) int {
		return cmp.Or(b.LastSeenAt.Compare(a.LastSeenAt), strings.Compare(a.SessionID, b.SessionID))
	})
	return sessions[:min(len(sessions), max(q.Limit, 0))], nil
}

func (s *InMemoryStore) AdvanceWatermark(_ context.Context, key WatermarkKey, from, to, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watermarks[key]
	if !ok || !w.DistilledThrough.Equal(from) {
		return false, nil
	}
	w.DistilledThrough, w.DistilledAt = to, at
	w.Attempts, w.LastAttemptAt, w.NextAttemptAt = 0, time.Time{}, time.Time{}
	s.watermarks[key] = w
	return true, nil
}

func (s *InMemoryStore) SkipSessionThrough(_ context.Context, sessionID, userID string, through time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	through = through.UTC()
	moved := false
	for key, w := range s.watermarks {
		if key.SessionID == sessionID && key.UserID == userID && w.DistilledThrough.Before(through) {
			w.DistilledThrough, w.DistilledAt = through, through
			s.watermarks[key] = w
			moved = true
		}
	}
	return moved, nil
}

func (s *InMemoryStore) GetWatermark(_ context.Context, key WatermarkKey) (Watermark, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watermarks[key]
	if !ok {
		return Watermark{}, ErrNotFound
	}
	return w, nil
}
