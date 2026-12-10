// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memoryjobs_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory/memoryjobs"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
)

type failingSweepStore struct{ agentmemory.Store }

func (failingSweepStore) Sweep(context.Context, time.Time) (int, error) {
	return 0, errors.New("retention delete failed")
}

func TestASweepThatFailsMakesTheLeaderJobFail(t *testing.T) {
	t.Parallel()
	svc := agentmemory.NewService(failingSweepStore{agentmemory.NewInMemoryStore()}, slog.New(slog.DiscardHandler))
	job := jobNamed(t, memoryjobs.New(svc).LeaderJobs(), leader.JobAgentMemorySweep)
	if err := job.Run(t.Context(), leader.Term{}); err == nil {
		t.Error("sweep job whose sweep failed = nil, want the error so retention that stops working is visible")
	}
}

func TestTheJobsRunOnTheirDocumentedSchedule(t *testing.T) {
	t.Parallel()
	jobs := memoryjobs.New(agentmemory.NewService(agentmemory.NewInMemoryStore(), slog.New(slog.DiscardHandler))).LeaderJobs()
	if got := jobNamed(t, jobs, leader.JobAgentMemoryDistill).Every; got != 5*time.Minute {
		t.Errorf("distill job runs every %v, want 5m0s", got)
	}
	if got := jobNamed(t, jobs, leader.JobAgentMemorySweep).Every; got != time.Hour {
		t.Errorf("sweep job runs every %v, want 1h0m0s", got)
	}
}
