// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

var defaultStoreOutageWaits = []time.Duration{100 * time.Millisecond, 500 * time.Millisecond, 2 * time.Second, 5 * time.Second}

const (
	defaultStoreOutageErrorAfter = time.Minute
	storeOutageWaitJitterDivisor = 5
)

type runTakeoverStore interface {
	AcceptAnswer(ctx context.Context, workflowName, requestID, claimStatus, answerJSON string) (wfstore.AnswerResult, error)
	Retake(ctx context.Context, executionID, heldBy, closedStatus string) (*wfstore.WorkflowRun, int64, error)
	TakeOverParked(ctx context.Context, workflowName, executionID, heldBy string) (*wfstore.WorkflowRun, bool, error)
	SettleTaskRequest(ctx context.Context, taskID, closedStatus string, restore bool) (wfstore.RequestResult, error)
	AcceptsWrites(ctx context.Context) error
}

func (w *WorkflowInstance) takeoverStore() runTakeoverStore {
	if w.runTakeovers != nil {
		return w.runTakeovers
	}
	if runs := w.runStore(); runs != nil {
		return runs
	}
	return nil
}

func (w *WorkflowInstance) requestStore(runs *wfstore.RunRepo) runTakeoverStore {
	if w.runTakeovers != nil {
		return w.runTakeovers
	}
	return runs
}

func (w *WorkflowInstance) returnedAfterStoreOutage(ctx context.Context, msg *broker.Message, store runTakeoverStore, logger *slog.Logger, cause error) bool {
	if !msg.Redelivered || !msg.NackRedelivers() {
		return false
	}
	if !mayBeStoreOutage(cause) && !errors.Is(cause, context.Canceled) {
		return false
	}
	kept := w.keptThroughStoreOutage(ctx, msg, store, logger, cause)
	if w.stoppedByUndeploy() {
		return false
	}
	if !kept {
		switch {
		case w.stoppedTakingRequests(ctx):
			logger.Debug("workflow: the stored run of a redelivered request could not be reached while the workflow is stopping; returning the request to the queue",
				"error", cause)
		case dbutil.IsUnavailable(cause):
			logger.Warn("workflow: the database connection failed while the stored run of a redelivered request was read or taken over; returning the request to the queue after a wait",
				"error", cause)
			w.waitBeforeReturningRequest(ctx)
			if w.stoppedByUndeploy() {
				return false
			}
		default:
			return false
		}
	}
	msg.Nack()
	return true
}

func (w *WorkflowInstance) waitBeforeReturningRequest(ctx context.Context) {
	if len(w.storeOutageWaits) == 0 {
		return
	}
	ctx, stopWaiting := w.whileTakingRequests(ctx)
	defer stopWaiting()
	sleepCtx(ctx, w.storeOutageWait(len(w.storeOutageWaits)))
}

func (w *WorkflowInstance) stoppedByUndeploy() bool {
	return w.undeploying.Load() && !w.processStopping.Load()
}

func (w *WorkflowInstance) stoppedTakingRequests(ctx context.Context) bool {
	if ctx.Err() != nil || w.isStopping() {
		return true
	}
	select {
	case <-w.requestIntakeDone:
		return true
	default:
		return false
	}
}

func (w *WorkflowInstance) whileTakingRequests(ctx context.Context) (context.Context, context.CancelFunc) {
	taking, stop := context.WithCancel(ctx)
	intakeDone := w.requestIntakeDone
	if intakeDone == nil {
		return taking, stop
	}
	select {
	case <-intakeDone:
		stop()
		return taking, stop
	default:
	}
	go func() {
		select {
		case <-intakeDone:
			stop()
		case <-taking.Done():
		}
	}()
	return taking, stop
}

func mayBeStoreOutage(err error) bool {
	return dbutil.IsUnavailable(err) || errors.Is(err, context.DeadlineExceeded)
}

func storeTakesWrites(ctx context.Context, store runTakeoverStore) error {
	probeCtx, cancel := context.WithTimeout(ctx, runWriteTimeout)
	defer cancel()
	return store.AcceptsWrites(probeCtx)
}

func (w *WorkflowInstance) storeOutageWait(probe int) time.Duration {
	wait := w.storeOutageWaits[min(probe, len(w.storeOutageWaits))-1]
	return wait + rand.N(wait/storeOutageWaitJitterDivisor+1)
}

func (w *WorkflowInstance) keptThroughStoreOutage(ctx context.Context, msg *broker.Message, store runTakeoverStore, logger *slog.Logger, cause error) bool {
	if !mayBeStoreOutage(cause) || !msg.NackRedelivers() || len(w.storeOutageWaits) == 0 {
		return false
	}
	ctx, stopKeeping := w.whileTakingRequests(ctx)
	defer stopKeeping()
	if ctx.Err() != nil {
		return false
	}
	if err := storeTakesWrites(ctx, store); err == nil || ctx.Err() != nil {
		return false
	}
	errorAfter := w.storeOutageErrorAfter
	if errorAfter <= 0 {
		errorAfter = defaultStoreOutageErrorAfter
	}
	keptSince := time.Now()
	logger.Warn("workflow: the database is unavailable for a message that continues a run; keeping the message until the database takes writes again",
		"error", cause)
	reportedAsError := false
	for probe := 1; ; probe++ {
		if !sleepCtx(ctx, w.storeOutageWait(probe)) {
			break
		}
		err := storeTakesWrites(ctx, store)
		if err == nil {
			logger.Debug("workflow: the database takes writes again; returning the kept message to the queue so the event broker delivers it again",
				"probes", probe, "keptFor", time.Since(keptSince))
			return true
		}
		if ctx.Err() != nil {
			break
		}
		if !reportedAsError && time.Since(keptSince) >= errorAfter {
			reportedAsError = true
			logger.Error("workflow: the database has stayed unavailable; still keeping a message that continues a run",
				"probes", probe, "keptFor", time.Since(keptSince), "error", err)
			continue
		}
		logger.Warn("workflow: the database is still unavailable; keeping the message that continues a run",
			"probes", probe, "error", err)
	}
	logger.Debug("workflow: stopped waiting for the database because the workflow is stopping; returning the kept message to the queue",
		"keptFor", time.Since(keptSince))
	return true
}
