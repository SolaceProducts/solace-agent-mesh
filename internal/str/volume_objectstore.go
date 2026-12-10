// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

const workDirVolumes = "volumes"

const volumeIsolationReason = "object-store volumes require per-call filesystem isolation on a multi-user deployment (bwrap with fresh_proc enabled)"

type ObjectVolumes struct {
	Store       *objectvol.Store
	Limits      objectvol.Limits
	Unavailable string
	Disabled    bool
	SingleUser  bool
	Probe       *VolumeStoreProbe

	RestoreTimeout     time.Duration
	SaveTimeout        time.Duration
	ComputeWaitTimeout time.Duration
}

func (o ObjectVolumes) configured() bool {
	return o.Store != nil || o.Unavailable != ""
}

func (o ObjectVolumes) lacksRequiredCallIsolation(mode string, freshProc bool) bool {
	return o.configured() && !o.Disabled && !o.SingleUser && mode != sandboxModeKubernetesJob && (mode != "bwrap" || !freshProc)
}

func joinVolumeReasons(first, second string) string {
	if second == "" {
		return first
	}
	return first + "; " + second
}

func (w *Worker) runsOnTheVolumeSyncPath(entry *ManifestEntry) bool {
	return entry.inProcess == nil && !entry.IsBuiltin && w.cfg.Sandbox.Mode != sandboxModeKubernetesJob
}

func (w *Worker) volumeSync(entry *ManifestEntry) int {
	volumes := w.cfg.ObjectVolumes
	freshProc := w.runner != nil && w.runner.freshProc
	if volumes.Store == nil || volumes.lacksRequiredCallIsolation(w.cfg.Sandbox.Mode, freshProc) || !w.runsOnTheVolumeSyncPath(entry) {
		return 0
	}
	if volumes.Probe != nil && volumes.Probe.unavailable() != "" {
		return 0
	}
	return remotetool.VolumeSyncVersion
}

func (w *Worker) refuseUnsyncableVolumeCall(params *remotetool.InvokeParams, entry *ManifestEntry) *remotetool.InvokeError {
	if len(params.VolumeBindings) == 0 || !w.cfg.ObjectVolumes.configured() || w.runsOnTheVolumeSyncPath(entry) {
		return nil
	}
	return newInvokeError(remotetool.ErrVolumeError, "tool %q runs on a path of this tool runtime that cannot restore or save a volume, so the call was refused before the tool ran", entry.ToolName)
}

const (
	VolumeRestoreTimeout     = 2 * time.Minute
	VolumeComputeWaitTimeout = time.Minute
	VolumeSaveTimeout        = 2 * time.Minute
)

func (o ObjectVolumes) restoreTimeout() time.Duration {
	return cmp.Or(o.RestoreTimeout, VolumeRestoreTimeout)
}

func (o ObjectVolumes) saveTimeout() time.Duration {
	return cmp.Or(o.SaveTimeout, VolumeSaveTimeout)
}

func (o ObjectVolumes) computeWaitTimeout() time.Duration {
	return cmp.Or(o.ComputeWaitTimeout, VolumeComputeWaitTimeout)
}

func (r *SandboxRunner) acquireComputeAfterRestore(ctx context.Context, lease *slotLease, tool string, synced []syncedVolume) *remotetool.InvokeError {
	if len(synced) == 0 {
		return lease.acquireCompute(ctx)
	}
	wait := r.objectVolumes.computeWaitTimeout()
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	err := lease.acquireCompute(waitCtx)
	if err != nil && ctx.Err() == nil {
		return newInvokeError(remotetool.ErrInternalError,
			"tool %q did not start: no compute slot freed up within %s after its volumes were restored. Run fewer calls at the same time", tool, wait)
	}
	return err
}

const (
	volumeProbeTimeout = 30 * time.Second
	volumeProbeRetry   = 10 * time.Second
)

type VolumeStoreProbe struct {
	mu       sync.Mutex
	reason   string
	nextTry  time.Time
	checking bool
	settled  bool

	check   func(context.Context) error
	logger  *slog.Logger
	metrics *strMetrics
}

func NewVolumeStoreProbe(check func(context.Context) error, logger *slog.Logger, metrics runtime.Metrics) *VolumeStoreProbe {
	return &VolumeStoreProbe{
		check: check, logger: logger, metrics: newSTRMetrics(metrics),
		reason: "the artifact store has not been checked for conditional writes",
	}
}

func (p *VolumeStoreProbe) unavailable() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reason
}

func (p *VolumeStoreProbe) dueLocked() bool {
	return !p.settled && !p.checking && !time.Now().Before(p.nextTry)
}

func (p *VolumeStoreProbe) recheckInBackground() {
	p.mu.Lock()
	due := p.dueLocked()
	p.mu.Unlock()
	if due {
		go p.Check(context.Background())
	}
}

func (p *VolumeStoreProbe) Check(ctx context.Context) string {
	p.mu.Lock()
	if !p.dueLocked() {
		reason := p.reason
		p.mu.Unlock()
		return reason
	}
	p.checking = true
	p.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, volumeProbeTimeout)
	err := p.check(probeCtx)
	cancel()

	p.mu.Lock()
	defer p.mu.Unlock()
	p.checking = false
	p.nextTry = time.Now().Add(volumeProbeRetry)
	switch {
	case err == nil:
		p.settled, p.reason = true, ""
	case errors.Is(err, objectstore.ErrConditionalWriteUnsupported):
		p.settled, p.reason = true, "the artifact store does not honour conditional writes, so two saves of one volume could overwrite each other (SeaweedFS needs 4.48 or later)"
	default:
		p.reason = "the artifact store could not be checked for conditional writes"
	}
	p.metrics.recordVolumeStoreAvailable(err == nil)
	if err != nil {
		p.logger.Warn("artifact store failed the conditional-write probe",
			append(userDataFailureAttrs(err), "reason", p.reason)...)
	}
	return p.reason
}

type syncedVolume struct {
	binding remotetool.VolumeBinding
	vol     objectvol.Volume
	dir     string
	base    objectvol.Manifest
	root    *os.Root
}

func (o ObjectVolumes) owner(params *remotetool.InvokeParams) (string, *remotetool.InvokeError) {
	if params.VerifiedUserID != "" {
		return params.VerifiedUserID, nil
	}
	if !o.SingleUser {
		return "", newInvokeError(remotetool.ErrVolumeError, "a volume needs a verified user, and this call carried none; volumes without one work only on a single-user deployment")
	}
	if params.UserID == "" {
		return "", newInvokeError(remotetool.ErrVolumeError, "a volume needs the user the call runs for")
	}
	return params.UserID, nil
}

func volumeWriterKey(params *remotetool.InvokeParams) string {
	switch {
	case params.ToolCallID == "":
		return params.TaskID
	case params.ParentTaskID == "":
		return params.TaskID + "/" + params.ToolCallID
	default:
		return params.ParentTaskID + "/" + params.ToolCallID
	}
}

const (
	volumeOutcomeOK       = "ok"
	volumeOutcomeMerged   = "merged"
	volumeOutcomeConflict = "conflict"
	volumeOutcomeFailed   = "failed"
)

func (r *SandboxRunner) restoreObjectVolumesForCall(ctx context.Context, params *remotetool.InvokeParams, entry *ManifestEntry, workDir string, logger *slog.Logger) ([]syncedVolume, *remotetool.InvokeError) {
	if len(params.VolumeBindings) == 0 || !r.objectVolumes.configured() {
		return nil, nil
	}
	restoreCtx, cancel := context.WithTimeout(ctx, r.objectVolumes.restoreTimeout())
	defer cancel()
	return r.restoreObjectVolumes(restoreCtx, params, entry, workDir, logger)
}

func (r *SandboxRunner) restoreObjectVolumes(ctx context.Context, params *remotetool.InvokeParams, entry *ManifestEntry, workDir string, logger *slog.Logger) ([]syncedVolume, *remotetool.InvokeError) {
	synced, reason, invokeErr := r.restoreObjectVolumesOnce(ctx, params, entry, workDir, logger)
	if invokeErr != nil {
		r.metrics.recordVolumeRestore(volumeOutcomeFailed, reason)
	}
	return synced, invokeErr
}

func (r *SandboxRunner) restoreObjectVolumesOnce(ctx context.Context, params *remotetool.InvokeParams, entry *ManifestEntry, workDir string, logger *slog.Logger) ([]syncedVolume, string, *remotetool.InvokeError) {
	if r.objectVolumes.Store == nil {
		return nil, "store_not_configured", newInvokeError(remotetool.ErrVolumeError, "the volume store is unavailable on this tool runtime: %s", r.objectVolumes.Unavailable)
	}
	if probe := r.objectVolumes.Probe; probe != nil {
		if reason := probe.Check(ctx); reason != "" {
			return nil, "store_probe_failed", newInvokeError(remotetool.ErrVolumeError, "the volume store is unavailable on this tool runtime: %s", reason)
		}
	}
	owner, ownerErr := r.objectVolumes.owner(params)
	if ownerErr != nil {
		return nil, "no_owner", ownerErr
	}
	synced := make([]syncedVolume, 0, len(params.VolumeBindings))
	writable := make(map[string]bool)
	for i, binding := range params.VolumeBindings {
		if binding.OwnerUserID != "" && !objectvol.SameOwner(binding.OwnerUserID, owner) {
			logger.Warn("volume binding refused because its owner differs from the call's user", "volumeID", binding.VolumeID)
			return nil, "owner_mismatch", newInvokeError(remotetool.ErrVolumeError, "volume %s is not available to the call's user", binding.VolumeID)
		}
		if mode := volumeModeFromManifest(entry, binding.MountPath); mode != "" {
			binding.ReadOnly = mode == volumeModeReadOnly
		}
		if binding.Generation == "" {
			return nil, "no_stored_copy", newInvokeError(remotetool.ErrVolumeError, "volume %s has no copy in the volume store because it was created before this storage format or is a linked folder, so re-create it or use it with the directory volume store", binding.VolumeID)
		}
		if !binding.ReadOnly {
			if writable[binding.VolumeID] {
				return nil, "duplicate_writable_mount", newInvokeError(remotetool.ErrVolumeError, "volume %s is mounted for writing more than once in this call", binding.VolumeID)
			}
			writable[binding.VolumeID] = true
		}
		synced = append(synced, syncedVolume{
			binding: binding,
			vol:     objectvol.Volume{Owner: owner, ID: binding.VolumeID, Generation: binding.Generation},
			dir:     filepath.Join(workDir, workDirVolumes, strconv.Itoa(i)),
		})
	}
	for i := range synced {
		sv := &synced[i]
		base, err := r.objectVolumes.Store.Restore(ctx, sv.vol, sv.dir, r.objectVolumes.Limits)
		if err != nil {
			failure := volumeFailure(err)
			if failure.reason != volumeReasonDiskFull {
				logger.Log(ctx, failure.level(), "volume restore failed",
					append(userDataFailureAttrs(err), "volumeID", sv.binding.VolumeID, "outcome", failure.outcome, "reason", failure.reason)...)
			}
			reason, invokeErr := restoreFailure(err, params, sv.binding.VolumeID, logger)
			return synced, reason, invokeErr
		}
		sv.base = base
		if !sv.binding.ReadOnly {
			sv.root, err = os.OpenRoot(sv.dir)
			if err != nil {
				return synced, "working_folder", newInvokeError(remotetool.ErrVolumeError, "opening working folder for volume %s: %s", sv.binding.VolumeID, objectVolumeProblem(err))
			}
		}
		r.metrics.recordVolumeRestore(volumeOutcomeOK, "restored")
		logVolumeMountPosture(logger, params, sv.binding)
	}
	return synced, "", nil
}

func restoreFailure(err error, params *remotetool.InvokeParams, volumeID string, logger *slog.Logger) (string, *remotetool.InvokeError) {
	failure := volumeFailure(err)
	if failure.reason == volumeReasonDiskFull {
		logger.Warn("volume not restored: the tool runtime's disk is full", "taskID", params.TaskID, "volumeID", volumeID)
		return failure.reason, newInvokeError(remotetool.ErrVolumeError, "%s", remotetool.VolumeDiskFullMessage)
	}
	return failure.reason, newInvokeError(remotetool.ErrVolumeError, "restoring volume %s: %s", volumeID, objectVolumeProblem(err))
}

func closeSyncedVolumes(synced []syncedVolume) {
	for _, sv := range synced {
		if sv.root != nil {
			_ = sv.root.Close()
		}
	}
}

func syncedVolumeMounts(synced []syncedVolume) []resolvedVolume {
	mounts := make([]resolvedVolume, 0, len(synced))
	for _, sv := range synced {
		mounts = append(mounts, resolvedVolume{binding: sv.binding, hostPath: sv.dir})
	}
	return mounts
}

func (r *SandboxRunner) saveObjectVolumes(ctx context.Context, params *remotetool.InvokeParams, synced []syncedVolume, snapshotDir string, toolResult map[string]any, logger *slog.Logger) []remotetool.VolumeOutcome {
	if len(synced) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.objectVolumes.saveTimeout())
	defer cancel()
	var outcomes []remotetool.VolumeOutcome
	toolFailed := toolReportedError(toolResult)
	for _, sv := range synced {
		outcome := remotetool.VolumeOutcome{VolumeID: sv.binding.VolumeID, MountPath: sv.binding.MountPath}
		if sv.binding.ReadOnly {
			outcome.Status = remotetool.VolumeUnchanged
			outcome.Manifest = sv.base.Number
			outcome.TotalBytes = sv.base.TotalBytes
			outcomes = append(outcomes, outcome)
			continue
		}
		if toolFailed {
			outcome.Status = remotetool.VolumeNotSaved
			outcome.Manifest = sv.base.Number
			outcome.Reason = "the tool reported an error, so its file changes were not saved"
			outcomes = append(outcomes, outcome)
			continue
		}
		res, err := r.objectVolumes.Store.SaveRoot(ctx, sv.vol, sv.root, sv.base, objectvol.SaveOptions{
			WriterKey:      volumeWriterKey(params),
			Limits:         r.objectVolumes.Limits,
			MaxGrowthBytes: sv.binding.QuotaBytesLeft,
			Redelivered:    params.Redelivered,
			SnapshotDir:    snapshotDir,
		})
		if err != nil {
			failure := volumeFailure(err)
			r.metrics.recordVolumeSave(failure.outcome, failure.reason)
			logger.Log(ctx, failure.level(), "volume not saved after a successful tool call",
				append(userDataFailureAttrs(err), "volumeID", sv.binding.VolumeID, "outcome", failure.outcome, "reason", failure.reason)...)
			outcome.Status = remotetool.VolumeNotSaved
			outcome.Manifest = sv.base.Number
			outcome.Reason = objectVolumeProblem(err)
			outcomes = append(outcomes, outcome)
			continue
		}
		if res.PruneError != nil {
			logger.Warn("volume saved but its oldest manifests were not pruned", append(userDataFailureAttrs(res.PruneError), "volumeID", sv.binding.VolumeID, "manifest", res.Manifest)...)
		}
		if res.CleanupError != nil {
			logger.Warn("volume saved but upload staging cleanup failed", append(userDataFailureAttrs(res.CleanupError), "volumeID", sv.binding.VolumeID)...)
		}
		outcome.Status = remotetool.VolumeSaved
		if res.Status == objectvol.SaveStatusUnchanged {
			outcome.Status = remotetool.VolumeUnchanged
		}
		r.metrics.recordVolumeSave(savedVolumeOutcome(res))
		outcome.Manifest = res.Manifest
		outcome.TotalBytes = res.TotalBytes
		logger.Debug("volume saved", "volumeID", sv.binding.VolumeID, "manifest", res.Manifest, "changed", res.Changed, "uploaded", res.Uploaded, "merged", res.Merged)
		outcomes = append(outcomes, outcome)
	}
	return outcomes
}

func toolReportedError(toolResult map[string]any) bool {
	status, _ := toolResult["status"].(string)
	return status == "error"
}

func savedVolumeOutcome(res objectvol.SaveResult) (outcome, reason string) {
	switch {
	case res.Status == objectvol.SaveStatusUnchanged:
		return volumeOutcomeOK, "unchanged"
	case res.Merged:
		return volumeOutcomeMerged, "saved"
	default:
		return volumeOutcomeOK, "saved"
	}
}

const volumeReasonDiskFull = "disk_full"

type volumeFailureClass struct {
	outcome  string
	reason   string
	expected bool
}

func (c volumeFailureClass) level() slog.Level {
	if c.expected {
		return slog.LevelInfo
	}
	return slog.LevelWarn
}

func volumeFailure(err error) volumeFailureClass {
	if _, ok := errors.AsType[*objectvol.ConflictError](err); ok {
		return volumeFailureClass{volumeOutcomeConflict, "changed_paths", true}
	}
	if errors.Is(err, objectvol.ErrContended) {
		return volumeFailureClass{volumeOutcomeConflict, "contended", true}
	}
	failed := func(reason string, expected bool) volumeFailureClass {
		return volumeFailureClass{volumeOutcomeFailed, reason, expected}
	}
	if _, ok := errors.AsType[*objectvol.LimitError](err); ok {
		return failed("limit_exceeded", true)
	}
	if _, ok := errors.AsType[*objectvol.QuotaError](err); ok {
		return failed("quota_exceeded", true)
	}
	if _, ok := errors.AsType[*objectvol.UnsafePathError](err); ok {
		return failed("unsafe_path", true)
	}
	if _, ok := errors.AsType[*objectvol.CorruptBlobError](err); ok {
		return failed("corrupt_blob", false)
	}
	if _, ok := errors.AsType[*objectvol.UnsupportedFormatError](err); ok {
		return failed("unsupported_format", false)
	}
	switch {
	case errors.Is(err, objectvol.ErrVolumeDeleted):
		return failed("volume_deleted", true)
	case errors.Is(err, objectvol.ErrBaseTooOld):
		return failed("base_too_old", false)
	case errors.Is(err, objectvol.ErrInvalidKey):
		return failed("invalid_key", false)
	case errors.Is(err, context.DeadlineExceeded):
		return failed("timeout", false)
	case errors.Is(err, context.Canceled):
		return failed("canceled", true)
	case errors.Is(err, volume.ErrStoreUnavailable):
		return failed("store_unavailable", false)
	case errors.Is(err, syscall.ENOSPC):
		return failed(volumeReasonDiskFull, false)
	default:
		return failed("local_folder", false)
	}
}

func objectVolumeProblem(err error) string {
	if errors.Is(err, syscall.ENOSPC) {
		return remotetool.VolumeDiskFullMessage
	}
	if conflict, ok := errors.AsType[*objectvol.ConflictError](err); ok {
		return conflict.Error()
	}
	if limit, ok := errors.AsType[*objectvol.LimitError](err); ok {
		return limit.Error()
	}
	if quota, ok := errors.AsType[*objectvol.QuotaError](err); ok {
		return "quota: " + quota.Error()
	}
	if unsafe, ok := errors.AsType[*objectvol.UnsafePathError](err); ok {
		return unsafe.Error()
	}
	if corrupt, ok := errors.AsType[*objectvol.CorruptBlobError](err); ok {
		return corrupt.Error()
	}
	if format, ok := errors.AsType[*objectvol.UnsupportedFormatError](err); ok {
		return format.Error()
	}
	for _, known := range []error{objectvol.ErrContended, objectvol.ErrVolumeDeleted, objectvol.ErrInvalidKey, objectvol.ErrBaseTooOld} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return "the call was cancelled or timed out during volume processing"
	}
	if errors.Is(err, volume.ErrStoreUnavailable) {
		return "the volume store could not be reached"
	}
	return "the volume data or working folder could not be processed"
}

func markVolumesNotSaved(toolResult map[string]any, outcomes []remotetool.VolumeOutcome) {
	if toolResult == nil || toolReportedError(toolResult) {
		return
	}
	var reasons []string
	for _, o := range outcomes {
		if o.Status == remotetool.VolumeNotSaved {
			reasons = append(reasons, fmt.Sprintf("%s: %s", o.MountPath, o.Reason))
		}
	}
	if len(reasons) == 0 {
		return
	}
	if s, _ := toolResult["status"].(string); s == "" || s == "success" {
		toolResult["status"] = "partial"
	}
	note := "The tool ran, but the files it changed in its volume were not saved (" +
		strings.Join(reasons, "; ") + "). Its other effects already happened; do not run it again only to save the files."
	if msg, _ := toolResult["message"].(string); msg != "" {
		toolResult["message"] = msg + " " + note
	} else {
		toolResult["message"] = note
	}
}
