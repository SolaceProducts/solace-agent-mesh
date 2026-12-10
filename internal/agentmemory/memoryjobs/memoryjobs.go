// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memoryjobs

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
)

const (
	distillEvery = 5 * time.Minute
	sweepEvery   = time.Hour
)

const agentsSettleAfterStart = 30 * time.Second

type Jobs struct {
	svc     *agentmemory.Service
	started atomic.Pointer[time.Time]
}

func New(svc *agentmemory.Service) *Jobs { return &Jobs{svc: svc} }

var _ leader.JobSource = (*Jobs)(nil)

func (j *Jobs) Init(context.Context, config.Config) error { return nil }

func (j *Jobs) Start(context.Context) error {
	started := time.Now()
	j.started.Store(&started)
	return nil
}

func (j *Jobs) Stop(context.Context) error { return nil }

func (j *Jobs) Health() error { return nil }

func (j *Jobs) LeaderJobs() []leader.Job {
	return []leader.Job{
		{
			Name:  leader.JobAgentMemoryDistill,
			Every: distillEvery,
			Run: func(ctx context.Context, _ leader.Term) error {
				if err := j.waitForAgentsToStart(ctx); err != nil {
					return err
				}
				_, err := j.svc.DistillDue(ctx)
				return err
			},
		},
		{
			Name:  leader.JobAgentMemorySweep,
			Every: sweepEvery,
			Run: func(ctx context.Context, _ leader.Term) error {
				_, err := j.svc.Sweep(ctx)
				return err
			},
		},
	}
}

func (j *Jobs) waitForAgentsToStart(ctx context.Context) error {
	started := j.started.Load()
	if started == nil {
		return nil
	}
	wait := agentsSettleAfterStart - time.Since(*started)
	if wait <= 0 || !j.svc.HasDueSessionsOfUnhostedAgents(ctx) {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
