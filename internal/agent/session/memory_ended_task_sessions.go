// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"cmp"
	"context"
	"slices"
	"time"
)

func (s *MemoryStore) DeleteEndedTaskSessions(_ context.Context, after SessionCursor, idleBefore time.Time, pageSize int) (SessionCursor, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]SessionCursor, 0, len(s.sessions))
	for _, sess := range s.sessions {
		key := SessionCursor{AppName: sess.AppName, UserID: sess.UserID, SessionID: sess.SessionID}
		if after.AtStart() || compareCursors(key, after) > 0 {
			keys = append(keys, key)
		}
	}
	slices.SortFunc(keys, compareCursors)
	next := SessionCursor{}
	if len(keys) >= pageSize {
		keys = keys[:pageSize]
		next = keys[pageSize-1]
	}
	removed := 0
	for _, key := range keys {
		sess := s.sessions[sessionKey(key.AppName, key.UserID, key.SessionID)]
		if !endsWithTask(sess) || !sess.UpdatedAt.Before(idleBefore) || s.sessionHeldLocked(sess) {
			continue
		}
		delete(s.sessions, sessionKey(key.AppName, key.UserID, key.SessionID))
		removed++
	}
	return next, removed, nil
}

func compareCursors(a, b SessionCursor) int {
	return cmp.Or(cmp.Compare(a.AppName, b.AppName), cmp.Compare(a.UserID, b.UserID), cmp.Compare(a.SessionID, b.SessionID))
}

func (s *MemoryStore) sessionHeldLocked(sess *Session) bool {
	for _, cp := range s.checkpoints {
		if cp.AppName == sess.AppName && cp.SessionID == sess.SessionID {
			return true
		}
	}
	for _, row := range s.runningTasks {
		if row.AppName == sess.AppName && row.UserID == sess.UserID && row.SessionID == sess.SessionID {
			return true
		}
	}
	return false
}
