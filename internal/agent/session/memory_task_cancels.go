// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package session

import (
	"context"
	"time"
)

func (s *MemoryStore) RecordTaskCancel(_ context.Context, cancel TaskCancel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.taskCancels[cancel.TaskID]; !ok {
		s.taskCancels[cancel.TaskID] = cancel
	}
	return nil
}

func (s *MemoryStore) ListTaskCancels(_ context.Context, since time.Time) ([]TaskCancel, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cancels []TaskCancel
	for _, c := range s.taskCancels {
		if !c.RequestedAt.Before(since) {
			cancels = append(cancels, c)
		}
	}
	return cancels, nil
}

func (s *MemoryStore) TaskCancelled(_ context.Context, taskID string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, stored := s.taskCancels[taskID]
	return stored, nil
}

func (s *MemoryStore) PurgeTaskCancels(_ context.Context, before time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, c := range s.taskCancels {
		if c.RequestedAt.Before(before) {
			delete(s.taskCancels, id)
			removed++
		}
	}
	return removed, nil
}
