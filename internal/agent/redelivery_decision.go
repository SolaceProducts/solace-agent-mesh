// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"log/slog"
	"sync"
	"time"
)

const defaultRedeliveryDecisionWait = 5 * time.Second

const cancelAwaitsRedeliveryMsg = "cancel waits for the redelivered request of its task to be taken up here or left to its checkpoint"

type redeliveryOutcome int

const (
	takenUpHere redeliveryOutcome = iota
	notTakenUpHere
	undecidedInTime
)

type redeliveryDecision struct {
	once     sync.Once
	made     chan struct{}
	runsHere bool
}

func newRedeliveryDecision() *redeliveryDecision {
	return &redeliveryDecision{made: make(chan struct{})}
}

func (d *redeliveryDecision) settle(runsHere bool) {
	if d == nil {
		return
	}
	d.once.Do(func() {
		d.runsHere = runsHere
		close(d.made)
	})
}

func (d *redeliveryDecision) pending() bool {
	if d == nil {
		return false
	}
	select {
	case <-d.made:
		return false
	default:
		return true
	}
}

func (d *redeliveryDecision) within(patience time.Duration) redeliveryOutcome {
	if d == nil {
		return takenUpHere
	}
	timer := time.NewTimer(patience)
	defer timer.Stop()
	select {
	case <-d.made:
	case <-timer.C:
	}
	if d.pending() {
		return undecidedInTime
	}
	return d.settled()
}

func (d *redeliveryDecision) settled() redeliveryOutcome {
	if d.runsHere {
		return takenUpHere
	}
	return notTakenUpHere
}

func (a *Agent) redeliveryDecisionPatience() time.Duration {
	if a.redeliveryDecisionWait > 0 {
		return a.redeliveryDecisionWait
	}
	return defaultRedeliveryDecisionWait
}

func (a *Agent) outcomeOfRedeliveredRequest(taskID string, entry *activeTaskEntry) redeliveryOutcome {
	if entry.redelivery.pending() {
		a.logger.Debug(cancelAwaitsRedeliveryMsg, "taskID", taskID, "traceID", entry.userProps.TraceID)
	}
	return entry.redelivery.within(a.redeliveryDecisionPatience())
}

func (e *activeTaskEntry) stopWithoutAnswering(logger *slog.Logger) {
	e.publishOnce.Do(func() {
		logger.Debug("the redelivered request of a cancelled task sends no answer of its own; its answer is left to the cancel")
	})
	e.cancel()
}

func (a *Agent) cancelPausedTaskOfUndecidedRedelivery(state *TaskExecutionState, entry *activeTaskEntry) {
	logger := a.logger.With("taskID", state.TaskID, "traceID", state.UserProps.TraceID)
	entry.stopWithoutAnswering(logger)
	a.cancelPausedTask(state, cancelFromElsewhere)
	logger.Warn("a cancel outwaited the redelivered request of a task paused here; stopped the request and passed the cancel to the paused task")
}

func (a *Agent) cancelUndecidedRedelivery(taskID string, entry *activeTaskEntry) {
	logger := a.logger.With("taskID", taskID, "traceID", entry.userProps.TraceID)
	switch a.cancelStoredTask(taskID, func() { entry.stopWithoutAnswering(logger) }) {
	case storedTaskCancelled:
		logger.Warn("a cancel outwaited the redelivered request of its task; took the stored task to end it and stopped the request")
	case noStoredTask:
		a.publishCancelledAnswerOf(taskID, entry)
		entry.stopWithoutAnswering(logger)
		logger.Warn("a cancel outwaited the redelivered request of its task; no task was stored, so the request was cancelled here")
	case storedTaskLeftAlone:
		logger.Warn("a cancel outwaited the redelivered request of its task and did not end the stored task; left the request running and the cancel to be stored and passed on")
	}
}
