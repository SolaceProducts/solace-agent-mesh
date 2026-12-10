// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"time"
)

type memTaskRestarts struct {
	restarts  int
	updatedAt time.Time
}

func (s *MemoryStore) RecordTaskRestart(_ context.Context, taskID, _ string, at time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry := s.taskRestarts[taskID]
	entry.restarts++
	entry.updatedAt = at
	s.taskRestarts[taskID] = entry
	return entry.restarts, nil
}

func (s *MemoryStore) ClearTaskRestarts(_ context.Context, taskID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.taskRestarts, taskID)
	return nil
}

func (s *MemoryStore) PurgeTaskRestarts(_ context.Context, before time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, entry := range s.taskRestarts {
		if entry.updatedAt.Before(before) {
			delete(s.taskRestarts, id)
			removed++
		}
	}
	return removed, nil
}
