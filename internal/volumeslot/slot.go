// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volumeslot

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

const modeReadOnly = "readonly"

func ParseBindings(raw any) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("volume_bindings must map a tool volume param to a volume slot name, got %T", raw)
	}
	bindings := make(map[string]string, len(m))
	for param, slotRaw := range m {
		slotName, ok := slotRaw.(string)
		if !ok || slotName == "" {
			return nil, fmt.Errorf("volume binding %q must name a volume slot", param)
		}
		bindings[param] = slotName
	}
	return bindings, nil
}

func CheckBindings(slots []Slot, bindings map[string]string) error {
	byName := slotsByName(slots)
	for _, param := range sortedParams(bindings) {
		if _, ok := byName[bindings[param]]; !ok {
			return fmt.Errorf("volume binding %q references unknown slot %q", param, bindings[param])
		}
	}
	return nil
}

type ProvisionFunc func(slot *Slot) (string, error)

func Resolve(slots []Slot, bindings map[string]string, params map[string]tool.VolumeParamInfo, provision ProvisionFunc) ([]tool.VolumeBinding, error) {
	if len(bindings) == 0 {
		return nil, nil
	}
	byName := slotsByName(slots)
	resolved := make([]tool.VolumeBinding, 0, len(bindings))
	for _, param := range sortedParams(bindings) {
		slotName := bindings[param]
		slot, ok := byName[slotName]
		if !ok {
			return nil, fmt.Errorf("volume binding %q -> slot %q: slot not found", param, slotName)
		}
		if _, declared := params[param]; len(params) > 0 && !declared {
			return nil, fmt.Errorf("volume binding %q -> slot %q: the tool declares no volume param %q (it declares %s)",
				param, slotName, param, strings.Join(slices.Sorted(maps.Keys(params)), ", "))
		}
		volumeID, err := provision(slot)
		if err != nil {
			return nil, fmt.Errorf("volume slot %q %s: %w", slotName, slot.Provision, err)
		}
		vb := tool.VolumeBinding{
			VolumeID:  volumeID,
			AllowExec: slot.AllowExec,
		}
		if vp, ok := params[param]; ok {
			vb.MountPath = vp.MountPath
			vb.ReadOnly = vp.Mode == modeReadOnly
		}
		resolved = append(resolved, vb)
	}
	return resolved, nil
}

func ToolParams(t tool.Tool) map[string]tool.VolumeParamInfo {
	vpp, ok := t.(tool.VolumeParamProvider)
	if !ok {
		return nil
	}
	params := vpp.VolumeParams()
	if len(params) == 0 {
		return nil
	}
	result := make(map[string]tool.VolumeParamInfo, len(params))
	for _, p := range params {
		result[p.Name] = p
	}
	return result
}

var ErrServiceUnavailable = errors.New("volume service not available")

func OwnedStaticVolume(ctx context.Context, svc volume.Service, slot *Slot, userID string) (string, error) {
	if slot.Provision != ProvisionStatic {
		return "", fmt.Errorf("provision %q is not supported here; use static", slot.Provision)
	}
	if svc == nil {
		return "", fmt.Errorf("%w to check who owns volume %s", ErrServiceUnavailable, slot.VolumeID)
	}
	v, err := svc.Get(ctx, slot.VolumeID)
	if errors.Is(err, volume.ErrNotFound) || (err == nil && v == nil) {
		return "", fmt.Errorf("volume %s not found", slot.VolumeID)
	}
	if err != nil {
		return "", fmt.Errorf("get volume %s: %w", slot.VolumeID, err)
	}
	if v.IsExpired() {
		return "", fmt.Errorf("volume %s has expired", slot.VolumeID)
	}
	if userID == "" || v.UserID != userID {
		return "", fmt.Errorf("volume %s is not available to this user", slot.VolumeID)
	}
	return v.ID, nil
}

func slotsByName(slots []Slot) map[string]*Slot {
	byName := make(map[string]*Slot, len(slots))
	for i := range slots {
		byName[slots[i].Name] = &slots[i]
	}
	return byName
}

func sortedParams(bindings map[string]string) []string {
	params := make([]string, 0, len(bindings))
	for param := range bindings {
		params = append(params, param)
	}
	sort.Strings(params)
	return params
}
