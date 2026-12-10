// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestOptingOutStopsPastSessionsInATaskAlreadyRunning(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		touchAt(t, store, "earlier", time.Now().Add(-time.Hour))
		h := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
		if sessions, err := h.PastSessions(ctx); err != nil || len(sessions) != 1 {
			t.Fatalf("PastSessions before the opt-out = %d sessions, %v; want the earlier session", len(sessions), err)
		}
		if err := svc.SetEnabled(ctx, "alice", false); err != nil {
			t.Fatalf("SetEnabled(false): %v", err)
		}
		if sessions, err := h.PastSessions(ctx); err != nil || len(sessions) != 0 {
			t.Errorf("PastSessions after the opt-out = %d sessions, %v; want none", len(sessions), err)
		}
	})
}

type settingsFlipStore struct {
	agentmemory.Store
	broken bool
}

func (s *settingsFlipStore) Settings(ctx context.Context, userID string) (agentmemory.UserSettings, error) {
	if s.broken {
		return agentmemory.UserSettings{}, errors.New("settings table unavailable")
	}
	return s.Store.Settings(ctx, userID)
}

func TestUnreadableSettingsFailPastSessionsClosed(t *testing.T) {
	t.Parallel()
	flaky := &settingsFlipStore{Store: agentmemory.NewInMemoryStore()}
	touchAt(t, flaky, "earlier", time.Now().Add(-time.Hour))
	h := newService(flaky).ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "now"})
	flaky.broken = true
	if sessions, err := h.PastSessions(t.Context()); err == nil || len(sessions) != 0 {
		t.Errorf("PastSessions with unreadable settings = %d sessions, %v; want an error and no sessions", len(sessions), err)
	}
}
