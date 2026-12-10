// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"log/slog"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const cancelStoreTimeout = 10 * time.Second

func (w *WorkflowInstance) cancelResident(taskID string) bool {
	exec := w.residentByTask(taskID)
	if exec == nil {
		return false
	}
	w.logger.Info("cancelling workflow execution", "taskID", taskID)
	_ = exec.Executor.Advance(w.ctx, &EventCancel{Reason: "client-requested"})
	w.cleanupIfFinalized(exec)
	return true
}

func (w *WorkflowInstance) storeCancel(taskID string) bool {
	if w.svc == nil || w.svc.Sessions() == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), cancelStoreTimeout)
	defer cancel()
	err := w.svc.Sessions().RecordTaskCancel(ctx, session.TaskCancel{TaskID: taskID, AppName: w.cfg.Name, RequestedAt: time.Now()})
	if err != nil {
		w.logger.Warn("workflow: could not store a cancel for the AWE running the run; asking the broker to deliver it again",
			"taskID", taskID, "error", err)
		return false
	}
	return true
}

func (w *WorkflowInstance) cancelStoredFor(ctx context.Context, taskID string, runLogger *slog.Logger) bool {
	if w.svc == nil || w.svc.Sessions() == nil {
		return false
	}
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelStoreTimeout)
	defer cancel()
	stored, err := w.svc.Sessions().TaskCancelled(readCtx, taskID)
	if err != nil {
		runLogger.Warn("workflow: could not check for a stored cancel of a run taken over from an AWE that died; continuing the run, and the holder sweep cancels it if it finds one",
			"error", err)
		return false
	}
	return stored
}

func (w *WorkflowInstance) cancelledWhileItsAWEWasDead(ctx context.Context, exec *WorkflowExecution, run *wfstore.WorkflowRun, heldBy string, answer *a2a.UserInputResponseData) bool {
	runLogger := exec.Executor.logger.With("executionID", run.ExecutionID, "heldBy", heldBy)
	if runOutcomeDecided(exec) || !w.cancelStoredFor(ctx, run.TaskID, runLogger) {
		return false
	}
	runLogger.Info("workflow: the run was cancelled while the AWE running it was dead; cancelling it instead of continuing it")
	w.refuseDiscardedAnswer(ctx, exec, run, heldBy, answer)
	_ = exec.Executor.Advance(w.ctx, &EventCancel{Reason: "client-requested"})
	w.cleanupIfFinalized(exec)
	return true
}

func (w *WorkflowInstance) unlessCancelledWhileItsAWEWasDead(ctx context.Context, run *wfstore.WorkflowRun, heldBy string, answer *a2a.UserInputResponseData, apply func(*WorkflowExecution)) func(*WorkflowExecution) {
	if isEventHolder(heldBy) {
		return apply
	}
	return func(exec *WorkflowExecution) {
		if !w.cancelledWhileItsAWEWasDead(ctx, exec, run, heldBy, answer) {
			apply(exec)
		}
	}
}

func (w *WorkflowInstance) passOnCancel(ctx context.Context, msg *broker.Message, taskID string) {
	if w.svc == nil || w.svc.Broker() == nil {
		return
	}
	if err := w.svc.Broker().Publish(ctx, w.answerForwardTopic(), &broker.Message{
		Payload:        msg.Payload,
		UserProperties: msg.UserProperties,
	}); err != nil {
		w.logger.Warn("workflow: could not pass a cancel on to the AWE running its run; it applies the stored cancel within 30 s",
			"taskID", taskID, "error", err)
	}
}

func (w *WorkflowInstance) HolderSweep(ctx context.Context, cancelledTaskIDs []string) {
	for _, taskID := range cancelledTaskIDs {
		if exec := w.residentByTask(taskID); exec != nil {
			if !exec.Executor.cancelRecorded() {
				w.cancelResident(taskID)
			}
			continue
		}
		w.resendCancelForParkedRun(ctx, taskID)
	}
}

func (w *WorkflowInstance) parkedRunFor(ctx context.Context, taskID string) bool {
	runs := w.runStore()
	if runs == nil {
		return false
	}
	readCtx, cancel := context.WithTimeout(ctx, runWriteTimeout)
	run, err := runs.LiveRunForTask(readCtx, w.cfg.Name, taskID)
	cancel()
	return err == nil && run != nil && run.Status == wfstore.RunParked
}

func (w *WorkflowInstance) resendCancelForParkedRun(ctx context.Context, taskID string) {
	if w.svc == nil || w.svc.Broker() == nil || !w.parkedRunFor(ctx, taskID) {
		return
	}
	payload, err := json.Marshal(a2a.NewCancelTaskRequest(taskID))
	if err != nil {
		return
	}
	if err := w.svc.Broker().PublishGuaranteed(ctx, a2a.AgentRequestTopic(w.cfg.Namespace, w.cfg.Name), &broker.Message{Payload: payload}); err != nil {
		w.logger.Warn("workflow: could not send a stored cancel to a parked run; retrying in 30 s", "taskID", taskID, "error", err)
	}
}

func (e *DAGExecutor) cancelRecorded() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.state.Cancelled
}
