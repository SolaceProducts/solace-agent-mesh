// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type selectiveDistiller struct {
	store agentmemory.Store

	mu    sync.Mutex
	tried []string
}

func (d *selectiveDistiller) DistillSession(ctx context.Context, w agentmemory.Watermark) error {
	d.mu.Lock()
	d.tried = append(d.tried, w.SessionID)
	d.mu.Unlock()
	switch {
	case strings.HasPrefix(w.SessionID, "bad-"):
		return errors.New("model rejected the session")
	case strings.HasPrefix(w.SessionID, "budget-"):
		return fmt.Errorf("extraction call: %w", agentmemory.ErrDistillDeferred)
	}
	_, err := d.store.AdvanceWatermark(ctx, w.Key(), w.DistilledThrough, w.DistilledThrough, time.Now())
	return err
}

func (d *selectiveDistiller) attempts(sessionID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, id := range d.tried {
		if id == sessionID {
			n++
		}
	}
	return n
}

func touchAt(t *testing.T, store agentmemory.Store, sessionID string, seen time.Time) {
	t.Helper()
	w := agentmemory.Watermark{SessionID: sessionID, AgentName: "a", UserID: "alice", SessionUserID: "alice", DistilledThrough: seen, LastSeenAt: seen}
	if err := store.TouchSession(t.Context(), w); err != nil {
		t.Fatalf("TouchSession(%s): %v", sessionID, err)
	}
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func newClock() *fakeClock { return &fakeClock{now: time.Now()} }

func TestSessionsThatAlwaysFailDoNotStarveTheQueue(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		for i := range 21 {
			touchAt(t, store, fmt.Sprintf("bad-%02d", i), time.Now().Add(-5*time.Hour+time.Duration(i)*time.Minute))
		}
		touchAt(t, store, "healthy", time.Now().Add(-time.Hour))

		for run := 1; run <= 2; run++ {
			if _, err := svc.DistillDue(ctx); err == nil && run == 1 {
				t.Errorf("DistillDue run 1 with every session in the batch failing = nil, want an error")
			}
		}
		if got := d.attempts("healthy"); got != 1 {
			t.Errorf("the healthy newer session was distilled %d times over two runs, want once: failing sessions must rotate to the back", got)
		}
	})
}

func TestAFailedSessionWaitsOutAGrowingBackoffBeforeItIsRetried(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		clock := newClock()
		svc := newService(store)
		svc.SetClock(clock.Now)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		touchAt(t, store, "bad-1", clock.Now().Add(-3*time.Hour))

		_, _ = svc.DistillDue(ctx)
		clock.Advance(5 * time.Minute)
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("bad-1"); got != 1 {
			t.Fatalf("attempts after a retry 5 minutes later = %d, want 1: the first backoff is longer", got)
		}
		clock.Advance(time.Hour)
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("bad-1"); got != 2 {
			t.Fatalf("attempts after the first backoff passed = %d, want 2", got)
		}
		clock.Advance(15 * time.Minute)
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("bad-1"); got != 2 {
			t.Errorf("attempts 15 minutes after the second failure = %d, want 2: each backoff is longer than the last", got)
		}
	})
}

func TestASessionGivenUpOnIsSkippedAndRetriedWhenItIsUsedAgain(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		clock := newClock()
		svc := agentmemory.NewService(store, logger)
		svc.SetClock(clock.Now)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		touchAt(t, store, "bad-1", clock.Now().Add(-3*time.Hour))

		for range agentmemory.MaxDistillAttempts + 3 {
			_, _ = svc.DistillDue(ctx)
			clock.Advance(7 * 24 * time.Hour)
		}
		if got := d.attempts("bad-1"); got != agentmemory.MaxDistillAttempts {
			t.Errorf("attempts on a session that always fails = %d, want the cap %d", got, agentmemory.MaxDistillAttempts)
		}
		if !strings.Contains(logs.String(), `"level":"ERROR"`) {
			t.Errorf("giving up on a session was not logged at Error: %s", logs.String())
		}

		touchAt(t, store, "bad-1", clock.Now().Add(-2*time.Hour))
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("bad-1"); got != agentmemory.MaxDistillAttempts+1 {
			t.Errorf("attempts after the session was used again = %d, want %d", got, agentmemory.MaxDistillAttempts+1)
		}
	})
}

func TestADeferredSessionIsNeverGivenUpOnAndNeverLoggedAsAnError(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		var logs bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		clock := newClock()
		svc := agentmemory.NewService(store, logger)
		svc.SetClock(clock.Now)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		touchAt(t, store, "budget-1", clock.Now().Add(-3*time.Hour))

		runs := agentmemory.MaxDistillAttempts + 4
		for range runs {
			if _, err := svc.DistillDue(ctx); err != nil {
				t.Fatalf("DistillDue with only a budget-deferred session = %v, want no error", err)
			}
			clock.Advance(24 * time.Hour)
		}
		if got := d.attempts("budget-1"); got != runs {
			t.Errorf("attempts on a session refused only because the user is over budget = %d, want %d: it is never given up on", got, runs)
		}
		if strings.Contains(logs.String(), `"level":"ERROR"`) {
			t.Errorf("an expected budget refusal was logged at Error: %s", logs.String())
		}
	})
}

func TestATouchBetweenReadingAndFinishingLeavesTheSessionDue(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		old := time.Now().Add(-3 * time.Hour)
		touchAt(t, store, "s1", old)
		w, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "a", UserID: "alice"})
		if err != nil {
			t.Fatalf("GetWatermark: %v", err)
		}
		touchAt(t, store, "s1", time.Now().Add(-time.Hour))
		if _, advErr := store.AdvanceWatermark(ctx, agentmemory.WatermarkKey{SessionID: "s1", AgentName: "a", UserID: "alice"}, w.DistilledThrough, w.DistilledThrough, w.LastSeenAt); advErr != nil {
			t.Fatalf("AdvanceWatermark: %v", advErr)
		}
		due, err := store.DueSessions(ctx, []string{"a"}, time.Now(), time.Now(), 10)
		if err != nil || len(due) != 1 {
			t.Errorf("DueSessions after a touch landed mid-pass = %d sessions, %v; want the session still due", len(due), err)
		}
	})
}

func TestDueSessionsHonourTheIdleWindow(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		touchAt(t, store, "active", time.Now().Add(-10*time.Minute))
		touchAt(t, store, "idle", time.Now().Add(-2*time.Hour))
		now := time.Now()
		due, err := store.DueSessions(ctx, []string{"a"}, now.Add(-agentmemory.DistillIdle), now, 10)
		if err != nil || len(due) != 1 || due[0].SessionID != "idle" {
			t.Errorf("DueSessions with a 30 minute idle window = %+v, %v; want only the idle session", due, err)
		}
	})
}

func TestDistillDueSucceedsWhenOnlySomeSessionsFail(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)
		svc.RegisterDistiller("a", &selectiveDistiller{store: store})
		touchAt(t, store, "bad-1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "healthy", time.Now().Add(-2*time.Hour))
		if handled, err := svc.DistillDue(t.Context()); err != nil || handled != 2 {
			t.Errorf("DistillDue with one failing and one healthy session = %d, %v; want 2 handled and no error", handled, err)
		}
	})
}
