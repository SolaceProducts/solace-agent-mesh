// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"log/slog"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

func (a *Agent) handleCancelFrom(ctx context.Context, msg *broker.Message, req *a2a.Request, redeliverable bool) {
	taskID, settled := a.handleCancelRequest(req)
	if settled {
		msg.Ack()
		return
	}
	stored := a.storeCancel(taskID)
	a.passOnCancel(ctx, msg, taskID)
	if stored || !redeliverable {
		msg.Ack()
		return
	}
	msg.Nack()
}

func (a *Agent) storeCancel(taskID string) bool {
	if a.svc == nil || a.svc.Sessions() == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), durableWriteTimeout)
	defer cancel()
	err := a.svc.Sessions().RecordTaskCancel(ctx, session.TaskCancel{TaskID: taskID, AppName: a.cfg.Name, RequestedAt: time.Now()})
	if err != nil {
		a.logger.Warn("could not store a cancel for the AWE running the task; asking the broker to deliver it again",
			"taskID", taskID, "error", err)
		return false
	}
	return true
}

func (a *Agent) passOnCancel(ctx context.Context, msg *broker.Message, taskID string) {
	if a.svc == nil || a.svc.Broker() == nil {
		return
	}
	if err := a.svc.Broker().Publish(ctx, a.forwardTopic(), &broker.Message{
		Payload:        msg.Payload,
		UserProperties: msg.UserProperties,
	}); err != nil {
		a.logger.Warn("could not pass a cancel on to the AWE running its task; it applies the stored cancel within 30 s",
			"taskID", taskID, "error", err)
	}
}

func (a *Agent) HolderSweep(_ context.Context, cancelledTaskIDs []string) {
	a.sweptCancelsMu.Lock()
	defer a.sweptCancelsMu.Unlock()
	applied := make(map[string]bool, len(cancelledTaskIDs))
	for _, taskID := range cancelledTaskIDs {
		if a.sweptCancels[taskID] || a.cancelHere(taskID) {
			applied[taskID] = true
		}
	}
	a.sweptCancels = applied
}

func (a *Agent) cancelStoredFor(ctx context.Context, state *TaskExecutionState, logger *slog.Logger) bool {
	if !state.checkpointed.Load() || a.svc == nil || a.svc.Sessions() == nil {
		return false
	}
	readCtx, cancel := context.WithTimeout(ctx, durableWriteTimeout)
	defer cancel()
	stored, err := a.svc.Sessions().TaskCancelled(readCtx, state.TaskID)
	if err != nil {
		logger.WarnContext(ctx, "could not check for a stored cancel before resuming; resuming, and a cancel still reaches this turn", "error", err)
		return false
	}
	return stored
}

func (a *Agent) cancelStoredForRedelivered(ctx context.Context, taskID string, logger *slog.Logger) bool {
	readCtx, cancel := context.WithTimeout(ctx, durableWriteTimeout)
	defer cancel()
	stored, err := a.svc.Sessions().TaskCancelled(readCtx, taskID)
	if err != nil {
		logger.WarnContext(ctx, "could not check for a stored cancel of a redelivered task; taking it up, and a stored cancel still stops it within 30 s", "error", err)
		return false
	}
	return stored
}
