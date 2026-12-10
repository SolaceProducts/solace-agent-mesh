// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const stepReplyQueueQuotaMB = 256

const stepReplyRetention = 24 * time.Hour

var defaultStepReplyRecordRetries = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second}

var defaultStepReplyRechecks = []time.Duration{5 * time.Second, 30 * time.Second}

type stepReplyWriter interface {
	RecordStepReply(ctx context.Context, workflowName, subTaskID string, payload []byte) error
}

type stepReplyReader interface {
	StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error)
}

func (w *WorkflowInstance) bindStepReplyQueue(brk broker.Broker) error {
	q, err := brk.CreateQueue(a2a.WorkflowStepReplyQueueName(w.cfg.Namespace, w.cfg.Name), broker.QueueOptions{
		Named:         true,
		MaxRedelivery: broker.DefaultMaxRedelivery,
		QuotaMB:       stepReplyQueueQuotaMB,
		RespectTTL:    true,
		SilentDiscard: true,
	})
	if err != nil {
		return fmt.Errorf("create step reply queue: %w", err)
	}
	w.stepReplyQueue = q
	if err := brk.Subscribe(q, a2a.PeerResponseSubscription(w.cfg.Namespace, w.cfg.Name)); err != nil {
		return fmt.Errorf("subscribe step reply queue: %w", err)
	}
	return nil
}

func (w *WorkflowInstance) recordStepReply(ctx context.Context, msg *broker.Message) {
	var req a2a.Request
	if err := json.Unmarshal(msg.Payload, &req); err != nil || !isAgentResponse(req) {
		msg.Ack()
		return
	}
	runs := w.checkpointStore()
	if runs == nil {
		msg.Ack()
		return
	}
	var writer stepReplyWriter = runs
	if w.stepReplyWriter != nil {
		writer = w.stepReplyWriter
	}
	payload := []byte(strings.ToValidUTF8(string(msg.Payload), "\uFFFD"))
	record := func() error {
		attemptCtx, cancel := context.WithTimeout(ctx, runWriteTimeout)
		defer cancel()
		return writer.RecordStepReply(attemptCtx, w.cfg.Name, req.ID, payload)
	}
	err := record()
	for attempt := 0; err != nil && ctx.Err() == nil && attempt < len(w.stepReplyRecordRetries); attempt++ {
		w.logger.Warn("workflow: could not record a step's reply; trying again",
			"subTaskID", req.ID, "attempt", attempt+1, "error", err)
		if !sleepCtx(ctx, w.stepReplyRecordRetries[attempt]) {
			break
		}
		err = record()
	}
	if err != nil && ctx.Err() != nil {
		w.logger.Debug("workflow: stopped recording a step's reply because the workflow is stopping",
			"subTaskID", req.ID, "nackRedelivers", msg.NackRedelivers(), "error", err)
		msg.Nack()
		return
	}
	if err != nil && !msg.NackRedelivers() {
		w.logger.Warn("workflow: could not record a step's reply; this broker does not deliver it again, so the copy is lost",
			"subTaskID", req.ID, "error", err)
		msg.Nack()
		return
	}
	if err != nil {
		w.logger.Warn("workflow: could not record a step's reply; asking the event broker to deliver it again, and the copy is lost if every delivery fails",
			"subTaskID", req.ID, "redelivered", msg.Redelivered, "error", err)
		msg.Nack()
		return
	}
	msg.Ack()
	if exec, _ := w.findExecutionForSubTask(req.ID); exec != nil {
		go w.handleAgentResponse(ctx, req, msg)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

func (w *WorkflowInstance) restoreRun(ctx context.Context, exec *WorkflowExecution, executionID string) {
	waiting := w.restoreWithTimersHeld(ctx, exec, executionID)
	if len(waiting) > 0 && len(w.stepReplyRechecks) > 0 {
		lifetime := w.ctx
		if lifetime == nil {
			lifetime = context.WithoutCancel(ctx)
		}
		go w.recheckStepReplies(lifetime, exec, waiting)
	}
}

func (w *WorkflowInstance) restoreWithTimersHeld(ctx context.Context, exec *WorkflowExecution, executionID string) []string {
	exec.Executor.holdTimers()
	defer exec.Executor.releaseTimers()
	if err := exec.Executor.Advance(ctx, &EventRestore{}); err != nil {
		exec.Executor.logger.Error("restore Advance failed", "executionID", executionID, "error", err)
	}
	return w.applyRecordedStepReplies(ctx, exec, exec.Executor.takeReattachedSubTasks())
}

func (w *WorkflowInstance) recheckStepReplies(ctx context.Context, exec *WorkflowExecution, waiting []string) {
	for _, delay := range w.stepReplyRechecks {
		if !sleepCtx(ctx, delay) {
			return
		}
		waiting = w.applyRecordedStepReplies(ctx, exec, waiting)
		if len(waiting) == 0 {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	w.logger.Info("workflow: restored steps still have no recorded reply after the last check; they wait for their agents' replies or their node timeouts, if set",
		"executionID", exec.State.ExecutionID, "subTaskIDs", waiting, "checks", len(w.stepReplyRechecks)+1)
}

func (w *WorkflowInstance) applyRecordedStepReplies(ctx context.Context, exec *WorkflowExecution, subTaskIDs []string) []string {
	runs := w.checkpointStore()
	if runs == nil {
		return nil
	}
	var reader stepReplyReader = runs
	if w.stepReplyReader != nil {
		reader = w.stepReplyReader
	}
	var waiting []string
	storeStalled := false
	for _, subTaskID := range subTaskIDs {
		if tracking, _ := w.findExecutionForSubTask(subTaskID); tracking != exec {
			w.logger.Debug("workflow: restored step no longer tracked by this run; skipping its recorded reply",
				"executionID", exec.State.ExecutionID, "subTaskID", subTaskID)
			continue
		}
		if exec.Executor.replyApplied(subTaskID) {
			continue
		}
		if storeStalled || ctx.Err() != nil {
			waiting = append(waiting, subTaskID)
			continue
		}
		payload, found, err := readStepReply(ctx, reader, w.cfg.Name, subTaskID)
		if err != nil {
			storeStalled = errors.Is(err, context.DeadlineExceeded)
			if ctx.Err() == nil {
				w.logger.Warn("workflow: could not read a restored step's recorded reply",
					"executionID", exec.State.ExecutionID, "subTaskID", subTaskID, "stalled", storeStalled, "error", err)
			}
			waiting = append(waiting, subTaskID)
			continue
		}
		if !found {
			waiting = append(waiting, subTaskID)
			continue
		}
		var req a2a.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			w.logger.Warn("workflow: a restored step's recorded reply does not decode; only a reply the agent sends from now on can complete the step",
				"executionID", exec.State.ExecutionID, "subTaskID", subTaskID, "error", err)
			continue
		}
		w.logger.Info("workflow: applying a reply that arrived while no AWE was tracking the step",
			"executionID", exec.State.ExecutionID, "subTaskID", subTaskID)
		w.handleAgentResponse(ctx, req, &broker.Message{Payload: payload})
	}
	return waiting
}

func readStepReply(ctx context.Context, reader stepReplyReader, workflowName, subTaskID string) ([]byte, bool, error) {
	readCtx, cancel := context.WithTimeout(ctx, runWriteTimeout)
	defer cancel()
	return reader.StepReply(readCtx, workflowName, subTaskID)
}

func (e *DAGExecutor) replyApplied(subTaskID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, applied := e.appliedReplies[subTaskID]
	return applied
}

func (e *DAGExecutor) claimReply(subTaskID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, applied := e.appliedReplies[subTaskID]; applied {
		return false
	}
	if e.appliedReplies == nil {
		e.appliedReplies = map[string]struct{}{}
	}
	e.appliedReplies[subTaskID] = struct{}{}
	return true
}

func (e *DAGExecutor) holdTimers() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.timersHeld = true
}

func (e *DAGExecutor) releaseTimers() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.timersHeld {
		return
	}
	e.timersHeld = false
	if e.lost {
		return
	}
	if e.instance != nil && e.instance.cutByProcessExit() {
		return
	}
	e.reconcileTimers()
}
