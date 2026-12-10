// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memoryjobs_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory/memoryjobs"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
)

type recordingDistiller struct {
	mu       sync.Mutex
	sessions []string
	err      error
}

func (d *recordingDistiller) DistillSession(_ context.Context, w agentmemory.Watermark) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions = append(d.sessions, w.SessionID)
	return d.err
}

func (d *recordingDistiller) distilled() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.sessions...)
}

func jobNamed(t *testing.T, jobs []leader.Job, name leader.JobName) leader.Job {
	t.Helper()
	for _, j := range jobs {
		if j.Name == name {
			return j
		}
	}
	t.Fatalf("no %s job in %+v", name, jobs)
	return leader.Job{}
}

func touch(t *testing.T, store agentmemory.Store, sessionID, agentName string, lastSeen time.Time) {
	t.Helper()
	if err := store.TouchSession(t.Context(), agentmemory.Watermark{
		SessionID: sessionID, AgentName: agentName, UserID: "alice", SessionUserID: "alice",
		DistilledThrough: lastSeen, LastSeenAt: lastSeen,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDistillJobHandsIdleSessionsToTheirAgent(t *testing.T) {
	t.Parallel()
	store := agentmemory.NewInMemoryStore()
	svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	support := &recordingDistiller{}
	svc.RegisterDistiller("support", support)

	idle := time.Now().Add(-2 * agentmemory.DistillIdle)
	touch(t, store, "quiet", "support", idle)
	touch(t, store, "active", "support", time.Now())
	touch(t, store, "elsewhere", "sales", idle)

	jobs := memoryjobs.New(svc).LeaderJobs()
	if err := jobNamed(t, jobs, leader.JobAgentMemoryDistill).Run(t.Context(), leader.Term{}); err != nil {
		t.Fatal(err)
	}
	if got := support.distilled(); len(got) != 1 || got[0] != "quiet" {
		t.Fatalf("distilled %v, want only the idle session of a hosted agent", got)
	}
}

func TestDistillJobTriesEverySessionAndFailsOnlyWhenAllFail(t *testing.T) {
	t.Parallel()
	store := agentmemory.NewInMemoryStore()
	svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	failing := &recordingDistiller{err: errors.New("model unavailable")}
	svc.RegisterDistiller("support", failing)
	idle := time.Now().Add(-2 * agentmemory.DistillIdle)
	touch(t, store, "s1", "support", idle)
	touch(t, store, "s2", "support", idle)

	if err := jobNamed(t, memoryjobs.New(svc).LeaderJobs(), leader.JobAgentMemoryDistill).Run(t.Context(), leader.Term{}); err == nil {
		t.Fatal("distill job with every due session failing = nil, want an error so the failure is visible")
	}
	if got := failing.distilled(); len(got) != 2 {
		t.Fatalf("distilled %v, want both sessions tried", got)
	}
}

type advancingDistiller struct {
	recordingDistiller
	store agentmemory.Store
}

func (d *advancingDistiller) DistillSession(ctx context.Context, w agentmemory.Watermark) error {
	if err := d.recordingDistiller.DistillSession(ctx, w); err != nil {
		return err
	}
	_, err := d.store.AdvanceWatermark(ctx, w.Key(), w.DistilledThrough, w.DistilledThrough, time.Now())
	return err
}

func TestDistillJobRunTwiceHandsEachSessionOnce(t *testing.T) {
	t.Parallel()
	store := agentmemory.NewInMemoryStore()
	svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	support := &advancingDistiller{store: store}
	svc.RegisterDistiller("support", support)
	touch(t, store, "quiet", "support", time.Now().Add(-2*agentmemory.DistillIdle))

	job := jobNamed(t, memoryjobs.New(svc).LeaderJobs(), leader.JobAgentMemoryDistill)
	for run := 1; run <= 2; run++ {
		if err := job.Run(t.Context(), leader.Term{}); err != nil {
			t.Fatalf("distill job run %d: %v", run, err)
		}
	}
	if got := support.distilled(); len(got) != 1 {
		t.Errorf("sessions handed to the agent over two runs = %v, want the idle session once", got)
	}
}

func TestSweepJobRemovesExpiredNotesAndIsSafeToRunTwice(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := agentmemory.NewInMemoryStore()
	svc := agentmemory.NewService(store, slog.New(slog.DiscardHandler))
	scope := agentmemory.Scope{Kind: agentmemory.ScopeUser, ID: "alice"}
	expired, _, err := store.Add(ctx, scope, agentmemory.NewEntry{
		Kind: agentmemory.KindFact, Content: "Trial ends Friday", Origin: agentmemory.OriginUserTurn,
		CreatorType: agentmemory.CreatorAgent, AuthorID: "alice", ExpiresAt: time.Now().Add(-time.Hour),
	})
	if err != nil {
		t.Fatalf("Add(expired note): %v", err)
	}
	kept, _, err := store.Add(ctx, scope, agentmemory.NewEntry{
		Kind: agentmemory.KindFact, Content: "Works in Lisbon", Origin: agentmemory.OriginUserTurn,
		CreatorType: agentmemory.CreatorAgent, AuthorID: "alice",
	})
	if err != nil {
		t.Fatalf("Add(kept note): %v", err)
	}

	jobs := memoryjobs.New(svc)
	sweep := jobNamed(t, jobs.LeaderJobs(), leader.JobAgentMemorySweep)
	for run := 1; run <= 2; run++ {
		if err := sweep.Run(ctx, leader.Term{}); err != nil {
			t.Fatalf("sweep job run %d: %v", run, err)
		}
		if _, err := store.Get(ctx, scope, expired.ID); !errors.Is(err, agentmemory.ErrNotFound) {
			t.Errorf("Get(expired note) after sweep run %d = %v, want ErrNotFound", run, err)
		}
		if _, err := store.Get(ctx, scope, kept.ID); err != nil {
			t.Errorf("Get(kept note) after sweep run %d = %v, want it kept", run, err)
		}
	}
	if err := errors.Join(jobs.Init(ctx, nil), jobs.Start(ctx), jobs.Health(), jobs.Stop(ctx)); err != nil {
		t.Fatalf("component lifecycle: %v", err)
	}
}
