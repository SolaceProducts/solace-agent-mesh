// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memoryjobs_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory/memoryjobs"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
)

type warnRecorder struct {
	mu       sync.Mutex
	messages []string
}

func (r *warnRecorder) Enabled(_ context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn
}

func (r *warnRecorder) Handle(_ context.Context, rec slog.Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.messages = append(r.messages, rec.Message)
	return nil
}

func (r *warnRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }

func (r *warnRecorder) WithGroup(string) slog.Handler { return r }

func (r *warnRecorder) warnings() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.messages)
}

type settleFixture struct {
	svc      *agentmemory.Service
	warns    *warnRecorder
	distill  leader.Job
	platform *recordingDistiller
}

type unhostedCheckFails struct{ agentmemory.Store }

func (unhostedCheckFails) DueAgentsOutside(context.Context, []string, time.Time, time.Time) ([]string, error) {
	return nil, errors.New("store unavailable")
}

func newSettleFixture(t *testing.T) settleFixture {
	t.Helper()
	store := agentmemory.NewInMemoryStore()
	return newSettleFixtureOver(t, store, store, time.Now().Add(-2*agentmemory.DistillIdle))
}

func newSettleFixtureOver(t *testing.T, store, seed agentmemory.Store, lastSeen time.Time) settleFixture {
	t.Helper()
	warns := &warnRecorder{}
	svc := agentmemory.NewService(store, slog.New(warns))
	touch(t, seed, "due", "platform-agent", lastSeen)
	jobs := memoryjobs.New(svc)
	if err := jobs.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return settleFixture{svc: svc, warns: warns, distill: jobNamed(t, jobs.LeaderJobs(), leader.JobAgentMemoryDistill), platform: &recordingDistiller{}}
}

func TestFirstDistillPassWaitsForAgentsThatRegisterJustAfterStart(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fx := newSettleFixture(t)
		start := time.Now()
		done := make(chan error, 1)
		go func() { done <- fx.distill.Run(t.Context(), leader.Term{}) }()
		time.Sleep(20 * time.Millisecond)
		fx.svc.RegisterDistiller("platform-agent", fx.platform)

		if err := <-done; err != nil {
			t.Fatalf("distill Run = %v, want nil", err)
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Errorf("first distill pass ran after %v, want 30s", elapsed)
		}
		if diff := cmp.Diff([]string{"due"}, fx.platform.distilled()); diff != "" {
			t.Errorf("sessions distilled mismatch (-want +got):\n%s", diff)
		}
		if got := fx.warns.warnings(); len(got) != 0 {
			t.Errorf("warnings = %q, want none", got)
		}
	})
}

func TestFirstDistillPassRunsAtOnceWhenEveryDueAgentIsHosted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fx := newSettleFixture(t)
		fx.svc.RegisterDistiller("platform-agent", fx.platform)
		start := time.Now()

		if err := fx.distill.Run(t.Context(), leader.Term{}); err != nil {
			t.Fatalf("distill Run = %v, want nil", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("first distill pass with every due agent hosted ran after %v, want at once", elapsed)
		}
		if diff := cmp.Diff([]string{"due"}, fx.platform.distilled()); diff != "" {
			t.Errorf("sessions distilled mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestFirstDistillPassRunsAtOnceWhenAnUnhostedAgentHasNothingDue(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		store := agentmemory.NewInMemoryStore()
		fx := newSettleFixtureOver(t, store, store, time.Now())
		start := time.Now()

		if err := fx.distill.Run(t.Context(), leader.Term{}); err != nil {
			t.Fatalf("distill Run = %v, want nil", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("first distill pass with nothing due ran after %v, want at once", elapsed)
		}
	})
}

func TestFirstDistillPassRunsAtOnceAndWarnsWhenItCannotCheckForUnhostedAgents(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		seed := agentmemory.NewInMemoryStore()
		fx := newSettleFixtureOver(t, unhostedCheckFails{seed}, seed, time.Now().Add(-2*agentmemory.DistillIdle))
		start := time.Now()

		if err := fx.distill.Run(t.Context(), leader.Term{}); err != nil {
			t.Fatalf("distill Run = %v, want nil", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("first distill pass whose unhosted check failed ran after %v, want at once", elapsed)
		}
		want := []string{
			"agent memory could not check for due sessions of agents not started yet; distilling without waiting",
			"agent memory could not check for sessions of agents this process does not host",
		}
		if diff := cmp.Diff(want, fx.warns.warnings()); diff != "" {
			t.Errorf("warnings mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestDistillPassAfterTheSettleWindowRunsAtOnceAndWarnsAboutAgentsStillMissing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fx := newSettleFixture(t)
		time.Sleep(30 * time.Second)
		start := time.Now()

		if err := fx.distill.Run(t.Context(), leader.Term{}); err != nil {
			t.Fatalf("distill Run = %v, want nil", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("distill pass after the settle window ran after %v, want at once", elapsed)
		}
		want := []string{"agent memory sessions are due for agents this process does not host; they stay undistilled until an AWE process that hosts them leads"}
		if diff := cmp.Diff(want, fx.warns.warnings()); diff != "" {
			t.Errorf("warnings mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestFirstDistillPassEndsWithItsTermAndDistilsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		fx := newSettleFixture(t)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- fx.distill.Run(ctx, leader.Term{}) }()
		time.Sleep(time.Second)
		fx.svc.RegisterDistiller("platform-agent", fx.platform)
		time.Sleep(9 * time.Second)
		cancel()

		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("distill Run after the term ended = %v, want context.Canceled", err)
		}
		if got := fx.platform.distilled(); len(got) != 0 {
			t.Errorf("sessions distilled = %v, want none", got)
		}
	})
}
