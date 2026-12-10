// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type failingDistiller struct{}

func (failingDistiller) DistillSession(context.Context, agentmemory.Watermark) error {
	return errors.New("extraction failed")
}

func TestAFailedDistillationBacksOffTheRowOfTheUserItWasRunFor(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
		idle := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
		for _, user := range []string{"alice", "mallory"} {
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: "s1", AgentName: "support", UserID: user,
				SessionUserID: "mallory", DistilledThrough: idle, LastSeenAt: idle}); err != nil {
				t.Fatalf("TouchSession(%s): %v", user, err)
			}
		}
		svc.RegisterDistiller("support", failingDistiller{})

		if _, err := svc.DistillDue(ctx); err == nil {
			t.Fatal("a pass in which every session failed returned no error")
		}

		for user, wantAttempts := range map[string]int{"alice": 1, "mallory": 1} {
			w, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "support", UserID: user})
			if err != nil || w.Attempts != wantAttempts || w.NextAttemptAt.IsZero() {
				t.Errorf("row of %s after the failed pass = %+v, %v; want one attempt recorded and a backoff", user, w, err)
			}
		}
	})
}
