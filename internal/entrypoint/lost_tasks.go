// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"sync"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

const TaskLostWithTheBrokerErrorCode = -32032

const adoptionGrace = 5 * time.Minute

type adoptionWaits struct {
	mu        sync.Mutex
	deadlines map[string]time.Time
}

func (w *adoptionWaits) start(taskID string, deadline time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.deadlines == nil {
		w.deadlines = make(map[string]time.Time)
	}
	w.deadlines[taskID] = deadline
}

func (w *adoptionWaits) stop(taskID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.deadlines, taskID)
}

func (w *adoptionWaits) expired(taskID string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	deadline, tracked := w.deadlines[taskID]
	if !tracked || now.Before(deadline) {
		return false
	}
	delete(w.deadlines, taskID)
	return true
}

func (g *GatewayCore) endTasksLostWithTheBroker(ctx context.Context, held []heldTask, now time.Time) {
	if g.svc == nil {
		return
	}
	brokerStart, inMemory := broker.InMemorySince(g.svc.Broker())
	if !inMemory {
		return
	}
	checkpointsResume := g.durableTaskResume()
	for _, task := range held {
		switch {
		case task.taken && task.createdAtMs < brokerStart.UnixMilli():
			g.judgeTaskFromBeforeTheBroker(ctx, task, checkpointsResume, now)
		case g.adoptionWaits.expired(task.id, now):
			g.onTaskLostWithTheBroker(ctx, task.id)
		}
	}
}

func (g *GatewayCore) judgeTaskFromBeforeTheBroker(ctx context.Context, task heldTask, checkpointsResume bool, now time.Time) {
	switch {
	case !checkpointsResume:
		g.onTaskLostWithTheBroker(ctx, task.id)
	case !task.waiting:
		g.adoptionWaits.start(task.id, now.Add(adoptionGrace))
	}
}

func (g *GatewayCore) durableTaskResume() bool {
	reg := g.svc.FeatureRegistry()
	return reg != nil && reg.IsEnabled(features.KeyDurableTaskResume)
}

func (g *GatewayCore) onTaskLostWithTheBroker(ctx context.Context, taskID string) {
	if g.cfg == nil || !g.eventBindActive.Load() || g.skipEndingTask(taskID) {
		return
	}
	if running, mine, known := g.taskTimerState(taskID); !known || !running || !mine {
		return
	}
	g.taskScopedLogger(taskID).Warn("task ended: it started before the in-memory broker, so its request did not survive the restart",
		"agentName", g.tasks.AgentName(taskID))
	g.endTaskWithError(ctx, taskID, &a2a.Error{
		Code:    TaskLostWithTheBrokerErrorCode,
		Message: TaskLostOnRestartText,
		Data:    map[string]any{"taskStatus": "interrupted"},
	})
}
