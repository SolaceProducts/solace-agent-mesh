// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
)

const restartLimitMessage = "The task was not run again because the agent stopped during each of its earlier attempts."

func redeliveryLimit(configured int) uint {
	if configured > 0 {
		return uint(configured)
	}
	return 0
}

type restartCounter struct {
	store   session.Store
	appName string
	limit   int
	counted sync.Map
}

func newRestartCounter(store session.Store, appName string, maxRedelivery int) *restartCounter {
	limit := redeliveryLimit(maxRedelivery)
	if store == nil || limit == 0 {
		return nil
	}
	return &restartCounter{store: store, appName: appName, limit: int(limit)}
}

func (r *restartCounter) exhausted(ctx context.Context, taskID string, logger *slog.Logger) bool {
	if r == nil {
		return false
	}
	ctx, cancel := detach(ctx)
	defer cancel()
	restarts, err := r.store.RecordTaskRestart(ctx, taskID, r.appName, time.Now())
	if err != nil {
		logger.Warn("could not record a task restart; running it again without counting it", "error", err)
		return false
	}
	r.counted.Store(taskID, struct{}{})
	if restarts < r.limit {
		return false
	}
	logger.Error("the agent stopped during every earlier attempt of this task; failing it instead of running it again",
		"restarts", restarts, "restartLimit", r.limit)
	return true
}

func (r *restartCounter) clear(ctx context.Context, taskID string, logger *slog.Logger) {
	if r == nil {
		return
	}
	if _, counted := r.counted.LoadAndDelete(taskID); !counted {
		return
	}
	if err := r.store.ClearTaskRestarts(ctx, taskID); err != nil {
		logger.Warn("could not reset a paused task's restart count", "taskID", taskID, "error", err)
	}
}

func (r *restartCounter) forget(taskID string) {
	if r != nil {
		r.counted.Delete(taskID)
	}
}

func restartLimitResponse(taskID string) *a2a.Response {
	return a2a.NewErrorResponse(taskID, -32603, restartLimitMessage)
}

func (a *Agent) deleteTaskSession(ctx context.Context, userID, sessionID string, logger *slog.Logger) {
	dctx, cancel := detach(ctx)
	defer cancel()
	if err := a.svc.Sessions().Delete(dctx, a.cfg.Name, sessionUserID(userID), sessionID); err != nil {
		logger.Warn("failed to delete the per-task session of a task ended without being run", "sessionID", sessionID, "error", err)
	}
}

func (a *Agent) failRestartLoopingAdoption(ctx context.Context, state *TaskExecutionState, logger *slog.Logger) {
	a.restarts.forget(state.TaskID)
	if state.UserProps.ReplyTo == "" {
		logger.Warn("a task failed at its restart limit has no reply topic; removing it without an answer")
	} else if err := a.sendTaskResponse(ctx, state.TaskID, restartLimitResponse(state.TaskID), state.UserProps.ReplyTo, state.UserProps); err != nil {
		logger.Warn("could not answer a task failed at its restart limit; leaving its checkpoint for a later attempt", "error", err)
		rctx, cancel := detach(ctx)
		defer cancel()
		a.checkpoints.releaseOwnership(rctx, state.TaskID)
		return
	}
	a.seqGen.Drop(state.TaskID)
	if state.sessionEndsWithTask() {
		a.deleteTaskSession(ctx, state.UserProps.UserID, state.EffectiveSessionID, logger)
	}
	a.checkpoints.discardIfOwned(ctx, state.TaskID)
}
