// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"context"
	"time"
)

const (
	holderSweepEvery      = 30 * time.Second
	taskCancelKeep        = time.Hour
	taskCancelReadTimeout = 10 * time.Second
)

type holderSweeper interface {
	HolderSweep(ctx context.Context, cancelledTaskIDs []string)
}

func (e *Executor) holderSweepLoop(ctx context.Context) {
	ticker := time.NewTicker(holderSweepEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			e.holderSweep(ctx)
		}
	}
}

func (e *Executor) holderSweep(ctx context.Context) {
	if e.svc == nil || e.svc.Sessions() == nil {
		return
	}
	readCtx, cancel := context.WithTimeout(ctx, taskCancelReadTimeout)
	cancels, err := e.svc.Sessions().ListTaskCancels(readCtx, time.Now().Add(-taskCancelKeep))
	cancel()
	if err != nil {
		e.logger.Warn("could not read the stored cancels; trying again in 30 s", "error", err)
		return
	}
	byApp := make(map[string][]string, len(cancels))
	for _, c := range cancels {
		byApp[c.AppName] = append(byApp[c.AppName], c.TaskID)
	}
	for _, inst := range e.Instances() {
		if ctx.Err() != nil {
			return
		}
		if sweeper, ok := inst.(holderSweeper); ok {
			sweeper.HolderSweep(ctx, byApp[inst.Name()])
		}
	}
}

func (e *Executor) purgeTaskCancels(ctx context.Context) {
	if e.svc == nil || e.svc.Sessions() == nil {
		return
	}
	if _, err := e.svc.Sessions().PurgeTaskCancels(ctx, time.Now().Add(-taskCancelKeep)); err != nil {
		e.logger.Warn("failed to remove old stored cancels; retrying in an hour", "error", err)
	}
}
