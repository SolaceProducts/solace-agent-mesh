// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volumeslot"
)

type volumeResolveCtx struct {
	ctx             context.Context
	sp              *StatusPublisher
	userID          string
	sessionID       string
	workflowRunID   string
	callerVolumeIDs []string
	canPrompt       bool
	pausable        bool
}

func (a *Agent) volumesEnabled() bool {
	return a.svc != nil && a.svc.FeatureRegistry() != nil && a.svc.FeatureRegistry().IsEnabled(features.KeyVolumes)
}

func (a *Agent) ValidateVolumeConfig() error {
	a.warnVolumesConfiguredButOff()
	if err := a.validateVolumeSlots(); err != nil {
		return err
	}
	return a.validateVolumeBindings()
}

func (a *Agent) warnVolumesConfiguredButOff() {
	if len(a.cfg.VolumeSlots) == 0 && len(a.cfg.ToolVolumeBindings) == 0 {
		return
	}
	if a.volumesEnabled() || a.logger == nil {
		return
	}
	a.logger.Warn("agent has volumes configured but the volumes feature is off; its tools run with no volume until SAM_FEATURE_VOLUMES=true is set on the AWE and the STR",
		"volumeSlots", len(a.cfg.VolumeSlots),
		"toolsWithVolumeBindings", len(a.cfg.ToolVolumeBindings))
}

func (a *Agent) validateVolumeSlots() error {
	if len(a.cfg.VolumeSlots) == 0 && len(a.cfg.ToolVolumeBindings) == 0 {
		return nil
	}

	for i := range a.cfg.VolumeSlots {
		slot := &a.cfg.VolumeSlots[i]
		if slot.Provision == volumeslot.ProvisionAutoCreate && slot.TTL != "" {
			if _, err := time.ParseDuration(slot.TTL); err != nil {
				return fmt.Errorf("volume slot %q has invalid TTL %q: %w", slot.Name, slot.TTL, err)
			}
		}
	}

	for toolName, bindings := range a.cfg.ToolVolumeBindings {
		if err := volumeslot.CheckBindings(a.cfg.VolumeSlots, bindings); err != nil {
			return fmt.Errorf("tool %q %w", toolName, err)
		}
	}

	return nil
}

func (a *Agent) validateVolumeBindings() error {
	if len(a.cfg.ToolVolumeBindings) == 0 {
		return nil
	}

	return nil
}

func (a *Agent) refuseUnsyncedVolumeBinding(toolName string) *tool.Result {
	if len(a.cfg.ToolVolumeBindings[toolName]) == 0 || a.svc == nil {
		return nil
	}
	reason := volumeslot.UnsyncedReason(a.svc.Volumes(), a.tools.GetTool(toolName))
	if reason == "" {
		return nil
	}
	a.logger.Warn("refused a volume binding because the tool runtime cannot restore and save volumes", "tool", toolName, "reason", reason)
	return tool.Error(fmt.Sprintf("tool %s needs a volume, but %s. The volume was not bound and the tool did not run", toolName, reason))
}

func (a *Agent) resolveVolumeBindings(toolName string, vrc *volumeResolveCtx) ([]tool.VolumeBinding, error) {
	bindings, ok := a.cfg.ToolVolumeBindings[toolName]
	if !ok || len(bindings) == 0 {
		return nil, nil
	}

	slotsByName := make(map[string]*VolumeSlot, len(a.cfg.VolumeSlots))
	for i := range a.cfg.VolumeSlots {
		slotsByName[a.cfg.VolumeSlots[i].Name] = &a.cfg.VolumeSlots[i]
	}

	volumeParams := a.getToolVolumeParams(toolName)

	var resolved []tool.VolumeBinding
	for paramName, slotName := range bindings {
		slot, ok := slotsByName[slotName]
		if !ok {
			return nil, fmt.Errorf("volume binding %q -> slot %q: slot not found", paramName, slotName)
		}
		if _, declared := volumeParams[paramName]; len(volumeParams) > 0 && !declared {
			return nil, fmt.Errorf("volume binding %q -> slot %q: tool %q declares no volume param %q (it declares %s)",
				paramName, slotName, toolName, paramName, strings.Join(slices.Sorted(maps.Keys(volumeParams)), ", "))
		}

		var volumeID string

		switch slot.Provision {
		case volumeslot.ProvisionStatic:
			id, err := a.resolveStatic(slot, vrc)
			if err != nil {
				return nil, fmt.Errorf("volume slot %q static: %w", slotName, err)
			}
			volumeID = id

		case volumeslot.ProvisionAutoCreate:
			v, err := a.resolveAutoCreate(slot, vrc)
			if err != nil {
				return nil, fmt.Errorf("volume slot %q auto_create: %w", slotName, err)
			}
			volumeID = v.ID

		case volumeslot.ProvisionPromptUser:
			id, err := a.resolvePromptUser(slot, vrc)
			if err != nil {
				return nil, fmt.Errorf("volume slot %q prompt_user: %w", slotName, err)
			}
			volumeID = id

		default:
			return nil, fmt.Errorf("volume slot %q has unknown provision strategy %q", slotName, slot.Provision)
		}

		vb := tool.VolumeBinding{
			VolumeID:  volumeID,
			AllowExec: slot.AllowExec,
		}
		if vp, ok := volumeParams[paramName]; ok {
			vb.MountPath = vp.MountPath
			vb.ReadOnly = vp.Mode == "readonly"
		}
		err := a.bindStoredVolume(vrc, &vb)
		if slot.Provision == volumeslot.ProvisionAutoCreate && errors.Is(err, volume.ErrNotFound) {
			cacheKey := volumeCacheKey(vrc.sessionID, vrc.userID, slot.Name)
			a.resolvedVolumesMu.Lock()
			if cached := a.resolvedVolumes[cacheKey]; cached != nil && cached.ID == vb.VolumeID {
				delete(a.resolvedVolumes, cacheKey)
			}
			a.resolvedVolumesMu.Unlock()

			var recreated *volume.Volume
			recreated, err = a.resolveAutoCreate(slot, vrc)
			if err == nil {
				vb.VolumeID = recreated.ID
				err = a.bindStoredVolume(vrc, &vb)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("volume slot %q: %w", slotName, err)
		}
		resolved = append(resolved, vb)
	}
	return resolved, nil
}

var errVolumeServiceUnavailable = errors.New("volume service not available")

func (a *Agent) bindStoredVolume(vrc *volumeResolveCtx, vb *tool.VolumeBinding) error {
	if a.svc == nil {
		return nil
	}
	if vrc == nil {
		return volumeslot.BindStored(context.Background(), a.svc.Volumes(), "", vb, a.logger)
	}
	return volumeslot.BindStored(vrc.ctx, a.svc.Volumes(), vrc.userID, vb, a.logger)
}

func (a *Agent) volumeSavedRecorder() func(context.Context, tool.VolumeSaved) {
	if a.svc == nil {
		return nil
	}
	return volumeslot.SavedRecorder(a.svc.Volumes(), a.logger)
}

func (a *Agent) resolveStatic(slot *VolumeSlot, vrc *volumeResolveCtx) (string, error) {
	if vrc == nil {
		return "", fmt.Errorf("static requires dispatch context")
	}
	if a.svc == nil || a.svc.Volumes() == nil {
		return "", errVolumeServiceUnavailable
	}
	v, err := a.svc.Volumes().Get(vrc.ctx, slot.VolumeID)
	if err != nil {
		return "", fmt.Errorf("volume %q: %w", slot.VolumeID, err)
	}
	if v.UserID != vrc.userID {
		return "", fmt.Errorf("volume %q is not available", slot.VolumeID)
	}
	return slot.VolumeID, nil
}

func volumeCacheKey(sessionID, userID, slotName string) string {
	return volumeCacheKeyPrefix(sessionID, userID) + slotName
}

func volumeCacheKeyPrefix(sessionID, userID string) string {
	return sessionID + "\x00" + userID + "\x00"
}

func (a *Agent) resolvedVolumeIDsForSession(sessionID, userID string) []string {
	prefix := volumeCacheKeyPrefix(sessionID, userID)
	a.resolvedVolumesMu.Lock()
	defer a.resolvedVolumesMu.Unlock()
	if len(a.resolvedVolumes) == 0 {
		return nil
	}
	out := make([]string, 0, len(a.resolvedVolumes))
	for key, v := range a.resolvedVolumes {
		if strings.HasPrefix(key, prefix) {
			out = append(out, v.ID)
		}
	}
	return out
}

func (a *Agent) cachedAutoCreateVolume(vrc *volumeResolveCtx, volSvc volume.Service, key string) (*volume.Volume, error) {
	for {
		a.resolvedVolumesMu.Lock()
		cached := a.resolvedVolumes[key]
		a.resolvedVolumesMu.Unlock()
		if cached == nil {
			return nil, nil
		}

		v, err := volSvc.Get(vrc.ctx, cached.ID)
		if err != nil && !errors.Is(err, volume.ErrNotFound) {
			return nil, fmt.Errorf("check cached volume %s: %w", cached.ID, err)
		}
		if err == nil && v != nil && !v.IsExpired() && v.Generation == cached.Generation &&
			v.UserID == vrc.userID {
			return v, nil
		}

		a.resolvedVolumesMu.Lock()
		if a.resolvedVolumes[key] == cached {
			delete(a.resolvedVolumes, key)
		}
		a.resolvedVolumesMu.Unlock()
	}
}

func (a *Agent) resolveAutoCreate(slot *VolumeSlot, vrc *volumeResolveCtx) (*volume.Volume, error) {
	if vrc == nil {
		return nil, fmt.Errorf("auto_create requires dispatch context")
	}
	if slot.Lifetime == volumeslot.LifetimeRun && vrc.workflowRunID != "" {
		return a.resolveRunVolume(slot, vrc)
	}
	cacheKey := volumeCacheKey(vrc.sessionID, vrc.userID, slot.Name)

	if a.svc == nil || a.svc.Volumes() == nil {
		return nil, errVolumeServiceUnavailable
	}
	volSvc := a.svc.Volumes()
	if v, err := a.cachedAutoCreateVolume(vrc, volSvc, cacheKey); v != nil || err != nil {
		return v, err
	}

	if vrc.sessionID != "" {
		v, err := a.findExistingSessionVolumeForSlot(vrc, slot)
		if err != nil {
			return nil, fmt.Errorf("find existing session volume: %w", err)
		}
		if v != nil {
			a.resolvedVolumesMu.Lock()
			a.resolvedVolumes[cacheKey] = v
			a.resolvedVolumesMu.Unlock()
			return v, nil
		}
	}

	ttl, err := time.ParseDuration(slot.TTL)
	if err != nil {
		return nil, fmt.Errorf("invalid TTL %q: %w", slot.TTL, err)
	}

	volName := fmt.Sprintf("%s-%s", a.cfg.Name, slot.Name)

	slotVol, err := createOrAdoptSlotVolume(vrc.ctx, volSvc, volume.CreateOptions{
		ID:          sessionSlotVolumeID(vrc.sessionID, vrc.userID, a.cfg.Name, slot.Name),
		Name:        volName,
		Description: fmt.Sprintf("Auto-created for agent %q slot %q", a.cfg.Name, slot.Name),
		UserID:      vrc.userID,
		CreatorType: volume.CallerAgent,
		CreatorName: a.cfg.Name,
		TTL:         &ttl,
	})
	for _, expired := range slotVol.replaced {
		a.auditVolumeChange(vrc.ctx, auth.VolumeChangeExpire, expired.ID, expired.UserID, expired.CreatorType, expired.CreatorName)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create volume: %w", err)
	}
	id := slotVol.id
	if slotVol.created {
		a.auditVolumeChange(vrc.ctx, auth.VolumeChangeCreate, id, vrc.userID, volume.CallerAgent, a.cfg.Name)
	}
	v, err := ownedVolume(vrc, volSvc, id)
	if err != nil {
		return nil, fmt.Errorf("read resolved volume %s: %w", id, err)
	}

	a.resolvedVolumesMu.Lock()
	if existing := a.resolvedVolumes[cacheKey]; vrc.sessionID == "" && existing != nil {
		a.resolvedVolumesMu.Unlock()
		if existing.ID != id {
			if delErr := volume.DeleteChecked(vrc.ctx, volSvc, v, volume.CallerAgent); delErr != nil {
				a.logger.Warn("failed to delete duplicate auto-created volume", "volumeID", id, "error", delErr)
			} else {
				a.auditVolumeChange(vrc.ctx, auth.VolumeChangeDelete, id, vrc.userID, volume.CallerAgent, a.cfg.Name)
			}
		}
		if winner, err := a.cachedAutoCreateVolume(vrc, volSvc, cacheKey); winner != nil || err != nil {
			return winner, err
		}
		return nil, fmt.Errorf("concurrently resolved slot volume %s is no longer available: %w", existing.ID, volume.ErrNotFound)
	}
	a.resolvedVolumes[cacheKey] = v
	a.resolvedVolumesMu.Unlock()

	if vrc.sessionID != "" {
		if assocErr := volSvc.AssociateSession(vrc.ctx, id, vrc.sessionID); assocErr != nil {
			a.logger.Warn("associate auto-created volume with session", "volumeID", id, "sessionID", vrc.sessionID, "error", assocErr)
		}
	}

	return v, nil
}

func ownedVolume(vrc *volumeResolveCtx, volSvc volume.Service, id string) (*volume.Volume, error) {
	v, err := volSvc.Get(vrc.ctx, id)
	switch {
	case err != nil:
		return nil, err
	case v == nil:
		return nil, volume.ErrNotFound
	case v.UserID != vrc.userID:
		return nil, volume.ErrPermission
	}
	return v, nil
}

func (a *Agent) resolveRunVolume(slot *VolumeSlot, vrc *volumeResolveCtx) (*volume.Volume, error) {
	cacheKey := volumeCacheKey(vrc.sessionID, vrc.userID, strings.Join([]string{volumeslot.LifetimeRun, vrc.workflowRunID, slot.Name}, "\x00"))

	if a.svc == nil || a.svc.Volumes() == nil {
		return nil, errVolumeServiceUnavailable
	}
	volSvc := a.svc.Volumes()
	if v, err := a.cachedAutoCreateVolume(vrc, volSvc, cacheKey); v != nil || err != nil {
		return v, err
	}

	ttl, err := time.ParseDuration(slot.TTL)
	if err != nil {
		return nil, fmt.Errorf("invalid TTL %q: %w", slot.TTL, err)
	}

	runVol, err := createOrAdoptSlotVolume(vrc.ctx, volSvc, volume.CreateOptions{
		ID:          runSlotVolumeID(vrc.workflowRunID, vrc.userID, slot.Name),
		Name:        "run-" + slot.Name,
		Description: fmt.Sprintf("Auto-created for workflow run %q slot %q", vrc.workflowRunID, slot.Name),
		UserID:      vrc.userID,
		CreatorType: volume.CallerAgent,
		CreatorName: a.cfg.Name,
		TTL:         &ttl,
	})
	for _, expired := range runVol.replaced {
		a.auditVolumeChange(vrc.ctx, auth.VolumeChangeExpire, expired.ID, expired.UserID, expired.CreatorType, expired.CreatorName)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create run volume: %w", err)
	}
	id := runVol.id
	if runVol.created {
		a.auditVolumeChange(vrc.ctx, auth.VolumeChangeCreate, id, vrc.userID, volume.CallerAgent, a.cfg.Name)
	}
	v, err := ownedVolume(vrc, volSvc, id)
	if err != nil {
		return nil, fmt.Errorf("read run volume %s: %w", id, err)
	}

	a.resolvedVolumesMu.Lock()
	a.resolvedVolumes[cacheKey] = v
	a.resolvedVolumesMu.Unlock()

	if vrc.sessionID != "" {
		if assocErr := volSvc.AssociateSession(vrc.ctx, id, vrc.sessionID); assocErr != nil {
			a.logger.Warn("associate run volume with session", "volumeID", id, "sessionID", vrc.sessionID, "error", assocErr)
		}
	}
	return v, nil
}

func runSlotVolumeID(runID, userID, slotName string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{volumeslot.LifetimeRun, runID, userID, slotName}, "\x00")))
	return "vol-" + hex.EncodeToString(sum[:16])
}

func (a *Agent) auditVolumeChange(ctx context.Context, action, volumeID, ownerID string, creatorType volume.CallerType, creatorName string) {
	a.svc.AuditLogger().LogVolumeChange(ctx, auth.VolumeChangeEvent{
		Actor:       a.cfg.Name,
		VolumeID:    volumeID,
		Action:      action,
		OwnerID:     ownerID,
		CreatorType: string(creatorType),
		CreatorName: creatorName,
	})
}

func sessionSlotVolumeID(sessionID, userID, agentName, slotName string) string {
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{sessionID, userID, agentName, slotName}, "\x00")))
	return "vol-" + hex.EncodeToString(sum[:16])
}

const slotVolumeCreateAttempts = 3

type slotVolume struct {
	id       string
	created  bool
	replaced []*volume.Volume
}

func createOrAdoptSlotVolume(ctx context.Context, volSvc volume.Service, opts volume.CreateOptions) (slotVolume, error) {
	var out slotVolume
	for range slotVolumeCreateAttempts {
		id, err := volSvc.Create(ctx, opts)
		if !errors.Is(err, volume.ErrAlreadyExists) {
			if err != nil {
				return out, err
			}
			out.id, out.created = id, true
			return out, nil
		}
		existing, err := volSvc.Get(ctx, opts.ID)
		if errors.Is(err, volume.ErrNotFound) {
			continue
		}
		if err != nil {
			return out, fmt.Errorf("get the volume already created for this session slot: %w", err)
		}
		if existing.UserID != opts.UserID {
			return out, fmt.Errorf("volume %s of this session slot belongs to another user", opts.ID)
		}
		if !existing.IsExpired() {
			out.id = existing.ID
			return out, nil
		}
		removed, err := volSvc.RemoveIfExpired(ctx, opts.ID)
		if err != nil {
			if _, inUse := errors.AsType[*volume.LockError](err); inUse {
				out.id = existing.ID
				return out, nil
			}
			return out, fmt.Errorf("replace the expired volume of this session slot: %w", err)
		}
		if removed {
			out.replaced = append(out.replaced, existing)
		}
	}
	return out, fmt.Errorf("volume %s of this session slot kept being replaced by other tasks", opts.ID)
}

func (a *Agent) findExistingSessionVolumeForSlot(vrc *volumeResolveCtx, slot *VolumeSlot) (*volume.Volume, error) {
	volSvc := a.svc.Volumes()
	wantName := fmt.Sprintf("%s-%s", a.cfg.Name, slot.Name)
	sessionID := vrc.sessionID
	ids, err := volSvc.ListSessionVolumes(vrc.ctx, sessionID)
	if err != nil {
		return nil, fmt.Errorf("list session volumes: %w", err)
	}
	for _, id := range ids {
		v, getErr := volSvc.Get(vrc.ctx, id)
		if errors.Is(getErr, volume.ErrNotFound) {
			continue
		}
		if getErr != nil {
			return nil, fmt.Errorf("get session volume %s: %w", id, getErr)
		}
		if v == nil || v.IsExpired() {
			continue
		}
		if v.CreatorName != a.cfg.Name {
			continue
		}
		if v.UserID != vrc.userID {
			continue
		}
		if v.Name != wantName {
			continue
		}
		return v, nil
	}
	return nil, nil
}

const volumePickTimeout = 10 * time.Minute

func volumePromptRequestID(slotName string) string {
	return "volume-prompt-" + slotName + "-" + idgen.New()
}

func (a *Agent) resolvePromptUser(slot *VolumeSlot, vrc *volumeResolveCtx) (string, error) {
	if vrc == nil {
		return "", fmt.Errorf("prompt_user requires dispatch context")
	}
	cacheKey := volumeCacheKey(vrc.sessionID, vrc.userID, slot.Name)

	a.resolvedVolumesMu.Lock()
	if v := a.resolvedVolumes[cacheKey]; v != nil {
		a.resolvedVolumesMu.Unlock()
		return v.ID, nil
	}
	a.resolvedVolumesMu.Unlock()

	if !vrc.canPrompt {
		return "", fmt.Errorf("this channel can't show an interactive volume picker; "+
			"bind volume slot %q to a static volume or use the web UI", slot.Name)
	}

	if a.svc == nil || a.svc.Volumes() == nil {
		return "", errVolumeServiceUnavailable
	}
	volSvc := a.svc.Volumes()

	volumes, err := volSvc.List(vrc.ctx, vrc.userID, volume.ListFilter{})
	if err != nil {
		return "", fmt.Errorf("failed to list volumes: %w", err)
	}

	volumes = a.prioritizeVolumes(vrc, volSvc, volumes)

	requestID := volumePromptRequestID(slot.Name)
	timeout := volumePickTimeout

	promptMessage := slot.PromptMessage
	if promptMessage == "" {
		promptMessage = fmt.Sprintf("Select a volume for %q", slot.Name)
	}

	surface, err := generateVolumePromptSurface(requestID, promptMessage, volumes, timeout)
	if err != nil {
		return "", fmt.Errorf("failed to generate volume prompt surface: %w", err)
	}

	hr := hilRequest{
		requestID:       requestID,
		source:          "volume_prompt",
		recipientUserID: vrc.userID,
		sessionID:       vrc.sessionID,
		surface:         surface,
		webInboxOnly:    false,
	}
	if vrc.pausable {
		a.expectEarlyAnswer(vrc.sp.TaskID(), requestID, vrc.userID, timeout)
		a.publishPrompt(vrc.ctx, vrc.sp, nil, hr, timeout)
		return "", &volumePickPaused{requestID: requestID, timeout: timeout, slot: slot.Name}
	}
	return a.pickedVolume(vrc, slot.Name, a.waitForUserInput(vrc.ctx, vrc.sp, hr, timeout))
}

func (a *Agent) pickedVolume(vrc *volumeResolveCtx, slotName string, resp *a2a.UserInputResponseData) (string, error) {
	cacheKey := volumeCacheKey(vrc.sessionID, vrc.userID, slotName)
	switch resp.Status {
	case "answered":
		selectedVolume, _ := resp.Data["selected_volume"].(string)
		manualID, _ := resp.Data["manual_volume_id"].(string)

		var volumeID string
		if selectedVolume == "__other__" || selectedVolume == "" {
			volumeID = manualID
		} else {
			volumeID = selectedVolume
		}

		if volumeID == "" {
			return "", fmt.Errorf("no volume selected")
		}

		volSvc := a.svc.Volumes()
		v, err := volSvc.Get(vrc.ctx, volumeID)
		if err != nil {
			return "", fmt.Errorf("selected volume %q: %w", volumeID, err)
		}
		if v == nil || v.UserID != vrc.userID {
			return "", fmt.Errorf("selected volume %q is not available", volumeID)
		}

		a.resolvedVolumesMu.Lock()
		if existing, ok := a.resolvedVolumes[cacheKey]; ok {
			a.resolvedVolumesMu.Unlock()
			return existing.ID, nil
		}
		a.resolvedVolumes[cacheKey] = v
		a.resolvedVolumesMu.Unlock()

		if vrc.sessionID != "" {
			if assocErr := volSvc.AssociateSession(vrc.ctx, volumeID, vrc.sessionID); assocErr != nil {
				a.logger.Warn("associate user-picked volume with session", "volumeID", volumeID, "sessionID", vrc.sessionID, "error", assocErr)
			}
		}

		return volumeID, nil

	case "cancelled":
		return "", fmt.Errorf("volume selection cancelled by user")

	case "timed_out":
		return "", fmt.Errorf("volume selection timed out")

	default:
		return "", fmt.Errorf("unexpected volume prompt response status: %q", resp.Status)
	}
}

func (a *Agent) getToolVolumeParams(toolName string) map[string]tool.VolumeParamInfo {
	return volumeslot.ToolParams(a.tools.GetTool(toolName))
}

func (a *Agent) prioritizeVolumes(vrc *volumeResolveCtx, volSvc volume.Service, volumes []*volume.Volume) []*volume.Volume {
	if len(volumes) == 0 {
		return volumes
	}

	prioritySet := make(map[string]bool)
	for _, id := range vrc.callerVolumeIDs {
		prioritySet[id] = true
	}
	if vrc.sessionID != "" {
		if sessionVols, err := volSvc.ListSessionVolumes(vrc.ctx, vrc.sessionID); err == nil {
			for _, id := range sessionVols {
				prioritySet[id] = true
			}
		}
	}
	if len(prioritySet) == 0 {
		return volumes
	}

	prioritized := make([]*volume.Volume, 0, len(volumes))
	rest := make([]*volume.Volume, 0, len(volumes))
	for _, v := range volumes {
		if prioritySet[v.ID] {
			prioritized = append(prioritized, v)
		} else {
			rest = append(rest, v)
		}
	}
	return append(prioritized, rest...)
}
