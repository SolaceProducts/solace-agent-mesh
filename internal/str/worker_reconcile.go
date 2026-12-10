// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

type reconcileReason string

const (
	reconcileReasonBoot      reconcileReason = "boot"
	reconcileReasonPush      reconcileReason = "push"
	reconcileReasonReconnect reconcileReason = "reconnect"
	reconcileReasonPeriodic  reconcileReason = "periodic"
	reconcileReasonRetry     reconcileReason = "retry"
)

func (w *Worker) signalReconcile(reason reconcileReason) {
	select {
	case w.reconcileTrigger <- reason:
	default:
	}
}

func (w *Worker) reconcileRunLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case reason := <-w.reconcileTrigger:
			w.runReconcile(ctx, reason)
		}
	}
}

func (w *Worker) runReconcile(ctx context.Context, reason reconcileReason) {
	start := time.Now()
	defer func() {
		if !w.fetchesPending() {
			w.downloadsCaughtUp.Store(true)
		}
	}()

	pkgChanged := w.reconcilePackages(ctx, reason)
	skillChanged := w.reconcileSkills(ctx, reason)

	w.releaseGoneTools()

	changed := pkgChanged || skillChanged
	result := "nochange"
	if changed {
		result = "changed"
	}

	w.metrics.recordReconcileRun(time.Since(start), string(reason), result)

	if changed && reason != reconcileReasonPush && reason != reconcileReasonBoot && reason != reconcileReasonRetry {
		w.logger.Warn("reconcile drift: non-push reconcile found changes; push event likely dropped",
			"reason", reason)
		w.metrics.recordReconcileDrift(string(reason))
	}
}

func (w *Worker) reconcilePackages(ctx context.Context, reason reconcileReason) bool {
	w.removeDeletedPackages(ctx)
	if !objectstore.IsNoop(w.packageStore) {
		w.fetchPackages(ctx, reason)
	}
	if w.packageProcessor == nil {
		return false
	}
	if !objectstore.IsNoop(w.packageStore) {
		w.pruneUnlistedPackages(ctx, reason)
	}

	changed := w.packageScanOnce(ctx)
	w.scheduleLoadRetry()
	return changed
}

func (w *Worker) fetchPackages(ctx context.Context, reason reconcileReason) {
	names, known := w.platform.loadableNames(false)
	if known {
		w.setPackageFetchAllPending(false)
	} else if err := w.packageStore.FetchAll(ctx); err != nil {
		w.logger.Warn("reconcile: package FetchAll failed", "reason", reason, "error", err)
		if failed := objectstore.FailedBundles(err); len(failed) > 0 {
			for _, name := range failed {
				w.markPackageFetchPending(name)
			}
			w.setPackageFetchAllPending(false)
		} else if reason == reconcileReasonBoot {
			w.setPackageFetchAllPending(true)
		}
	} else {
		w.setPackageFetchAllPending(false)
	}
	pending, _ := w.pendingFetchSnapshot()
	for _, name := range owedFetches(names, w.takeRequestedFetches(false), pending) {
		if err := w.packageStore.Fetch(ctx, name); err != nil {
			w.logger.Warn("reconcile: package fetch failed; queuing for retry", "pkg", name, "reason", reason, "error", err)
			w.markPackageFetchPending(name)
			continue
		}
		w.clearPackageFetchPending(name)
	}
}

func (w *Worker) fetchSkills(ctx context.Context, reason reconcileReason) {
	names, known := w.platform.loadableNames(true)
	if known {
		w.setSkillFetchAllPending(false)
	} else if err := w.skillStore.FetchAll(ctx); err != nil {
		w.logger.Warn("reconcile: skill FetchAll failed", "reason", reason, "error", err)
		if failed := objectstore.FailedBundles(err); len(failed) > 0 {
			for _, name := range failed {
				w.markSkillFetchPending(name)
			}
			w.setSkillFetchAllPending(false)
		} else if reason == reconcileReasonBoot {
			w.setSkillFetchAllPending(true)
		}
	} else {
		w.setSkillFetchAllPending(false)
	}
	_, pending := w.pendingFetchSnapshot()
	for _, name := range owedFetches(names, w.takeRequestedFetches(true), pending) {
		if err := w.skillStore.Fetch(ctx, name); err != nil {
			w.logger.Warn("reconcile: skill fetch failed; queuing for retry", "skill", name, "reason", reason, "error", err)
			w.markSkillFetchPending(name)
			continue
		}
		w.clearSkillFetchPending(name)
	}
}

func owedFetches(groups ...[]string) []string {
	var names []string
	for _, group := range groups {
		for _, name := range group {
			if !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

func (w *Worker) scheduleLoadRetry() {
	if w.loadRetryTimer != nil {
		w.loadRetryTimer.Stop()
		w.loadRetryTimer = nil
	}
	if wait, due := w.packageProcessor.RetryDue(); due {
		w.loadRetryTimer = time.AfterFunc(wait, func() { w.signalReconcile(reconcileReasonRetry) })
	}
}

func (w *Worker) reconcileSkills(ctx context.Context, reason reconcileReason) bool {
	w.skillReconcileMu.Lock()
	w.removeDeletedSkills(ctx)
	if !objectstore.IsNoop(w.skillStore) {
		w.fetchSkills(ctx, reason)
		if w.skillRegistry != nil {
			w.pruneUnlistedSkills(ctx, reason)
		}
	}
	w.skillReconcileMu.Unlock()

	if w.skillRegistry == nil {
		return false
	}
	return w.reconcileSkillChanges(ctx)
}

func (w *Worker) removeDeletedPackages(ctx context.Context) {
	for _, name := range w.takeRemovals(false) {
		if err := w.packageStore.Remove(ctx, name); err != nil {
			w.logger.Warn("mirror remove failed", "pkg", name, "error", err)
		}
		if w.packageProcessor == nil {
			continue
		}
		if err := w.packageProcessor.RemovePackageDir(name); err != nil {
			w.logger.Warn("failed to remove deleted package dir", "pkg", name, "error", err)
		}
	}
}

func (w *Worker) removeDeletedSkills(ctx context.Context) {
	for _, name := range w.takeRemovals(true) {
		if err := w.skillStore.Remove(ctx, name); err != nil {
			w.logger.Warn("skill mirror remove failed", "skill", name, "error", err)
		}
		if w.cfg.SkillsDir == "" {
			continue
		}
		extracted := filepath.Join(w.cfg.SkillsDir, name)
		if err := os.RemoveAll(extracted); err != nil && !os.IsNotExist(err) {
			w.logger.Warn("skill extracted-tree remove failed", "skill", name, "path", extracted, "error", err)
		}
	}
}

func isExtractedSkillDir(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "SKILL.md"))
	return err == nil
}

func (w *Worker) periodicReconcileLoop(ctx context.Context) {
	interval := w.cfg.ReconcileInterval
	if interval <= 0 {
		interval = defaultReconcileInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.askPlatformState(ctx)
			w.signalReconcile(reconcileReasonPeriodic)
		}
	}
}

func (w *Worker) wireReconnectNotifier() {
	if rn, ok := w.svc.Broker().(broker.ReconnectNotifier); ok {
		rn.OnReconnect(func() {
			w.askPlatformState(context.Background())
			w.signalReconcile(reconcileReasonReconnect)
		})
	}
}
