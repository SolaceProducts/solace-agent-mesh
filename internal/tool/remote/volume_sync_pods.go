// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"fmt"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
)

type podVolumeSync struct {
	version         int
	seen            time.Time
	broadcastByName bool
}

type podVolumeSyncs map[string]podVolumeSync

func (p podVolumeSyncs) recordByName(id string, version int, now time.Time, broadcast bool) {
	p[id] = podVolumeSync{version: version, seen: now, broadcastByName: broadcast || p[id].broadcastByName}
}

func (p podVolumeSyncs) recordFromBackingBinary(id string, version int, now time.Time) {
	if pod, announced := p[id]; announced && pod.broadcastByName {
		pod.seen = now
		p[id] = pod
		return
	}
	p[id] = podVolumeSync{version: version, seen: now}
}

func (p podVolumeSyncs) expire(now time.Time) {
	for id, pod := range p {
		if now.Sub(pod.seen) >= podBroadcastTTL {
			delete(p, id)
		}
	}
}

func (p podVolumeSyncs) unsupported() string {
	if len(p) == 0 {
		return "no tool runtime serving it has announced itself yet; try again in a few minutes"
	}
	behind := 0
	for _, pod := range p {
		if pod.version < remotetool.VolumeSyncVersion {
			behind++
		}
	}
	if behind == 0 {
		return ""
	}
	return fmt.Sprintf("%d of the %d tool runtime instances serving it do not advertise object-store volume support. If a rolling upgrade is under way, try again in a few minutes; otherwise check their release, volume store, and per-call isolation settings", behind, len(p))
}

func (t *Tool) liveVolumeSyncPodsLocked() podVolumeSyncs {
	if t.volumeSyncPods == nil {
		t.volumeSyncPods = podVolumeSyncs{}
	}
	t.volumeSyncPods.expire(t.timeNow())
	return t.volumeSyncPods
}

func (t *Tool) recordVolumeSyncLocked(params *remotetool.InitParams, broadcast bool) {
	t.liveVolumeSyncPodsLocked().recordByName(params.InstanceID, params.VolumeSync, t.timeNow(), broadcast)
}

func (t *Tool) recordBackingBinaryVolumeSync(params *remotetool.InitParams) {
	t.initMu.Lock()
	defer t.initMu.Unlock()
	t.liveVolumeSyncPodsLocked().recordFromBackingBinary(params.InstanceID, params.VolumeSync, t.timeNow())
}

func (e *Executor) aliasesOfLocked(binary string) []*Tool {
	if binary == "" {
		return nil
	}
	var aliases []*Tool
	for name, t := range e.tools {
		if name != binary && t.cfg.STRBinary() == binary {
			aliases = append(aliases, t)
		}
	}
	return aliases
}

func (t *Tool) VolumeSyncUnsupported() string {
	t.initMu.Lock()
	defer t.initMu.Unlock()
	t.volumeSyncPods.expire(t.timeNow())
	return t.volumeSyncPods.unsupported()
}
