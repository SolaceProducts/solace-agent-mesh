// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/remote"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
)

type objectStoreBackedVolumes struct {
	*mockVolumeService
}

func (objectStoreBackedVolumes) ObjectStoreBacked() bool { return true }

const volumeRefusalAdvice = ". The volume was not bound and the tool did not run"

func strServedVolumeTool(instances map[string]int) tool.Tool {
	rt := remote.NewTool(&remote.ToolConfig{ToolName: "lookup"}, nil)
	for instance, volumeSync := range instances {
		rt.ApplyInitParams(&remotetool.InitParams{
			ToolName:     "lookup",
			Description:  "d",
			VolumeParams: []remotetool.VolumeParam{{Name: "workspace", Mode: "readwrite", MountPath: "/workspace"}},
			InstanceID:   instance,
			VolumeSync:   volumeSync,
		})
	}
	return rt
}

func TestPrepareToolCall_BindsAnObjectStoreVolumeOnlyWhenEveryToolRuntimeSyncsIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		objectStore bool
		tool        tool.Tool
		wantRefusal string
		wantBound   []tool.VolumeBinding
	}{
		{
			name:        "every STR instance advertises volume sync",
			objectStore: true,
			tool:        strServedVolumeTool(map[string]int{"pod-a": remotetool.VolumeSyncVersion, "pod-b": remotetool.VolumeSyncVersion}),
			wantBound:   []tool.VolumeBinding{{VolumeID: "vol-new", MountPath: "/workspace", Generation: "gen-1", OwnerUserID: "user-1"}},
		},
		{
			name:        "an old STR instance still serves the tool",
			objectStore: true,
			tool:        strServedVolumeTool(map[string]int{"pod-a": remotetool.VolumeSyncVersion, "pod-old": 0}),
			wantRefusal: "tool lookup needs a volume, but 1 of the 2 tool runtime instances serving it do not advertise object-store volume support. If a rolling upgrade is under way, try again in a few minutes; otherwise check their release, volume store, and per-call isolation settings" + volumeRefusalAdvice,
		},
		{
			name:        "a tool no STR serves",
			objectStore: true,
			tool:        &mockVolumeParamTool{name: "lookup", volumeParams: []tool.VolumeParamInfo{{Name: "workspace", Mode: "readwrite", MountPath: "/workspace"}}},
			wantRefusal: "tool lookup needs a volume, but it does not run on a tool runtime that restores and saves volumes" + volumeRefusalAdvice,
		},
		{
			name:      "the legacy directory store binds without asking the STR",
			tool:      strServedVolumeTool(map[string]int{"pod-old": 0}),
			wantBound: []tool.VolumeBinding{{VolumeID: "vol-new", MountPath: "/workspace"}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			list := &mockVolumeService{createID: "vol-new", getVolume: &volume.Volume{ID: "vol-new", UserID: "user-1", Generation: "gen-1"}}
			var volSvc volume.Service = list
			if tc.objectStore {
				volSvc = objectStoreBackedVolumes{list}
			}
			a := volumeTestAgentWithVolumeSvc(AgentConfig{
				Name:               "test-agent",
				VolumeSlots:        []VolumeSlot{{Name: "scratch", Provision: "auto_create", TTL: "24h"}},
				ToolVolumeBindings: map[string]map[string]string{"lookup": {"workspace": "scratch"}},
			}, volSvc)
			reg := features.NewRegistry()
			reg.Register(features.Definition{Key: features.KeyVolumes, Default: true})
			a.svc.(*mockServices).featureRegistry = reg
			if err := a.tools.Register(tc.tool); err != nil {
				t.Fatalf("register %s: %v", tc.tool.Name(), err)
			}
			tCtx := &tool.Context{UserID: "user-1", SessionID: "sess-1"}

			refused := a.prepareToolCall(t.Context(), nil, "lookup", tCtx)

			gotRefusal := ""
			if refused != nil {
				gotRefusal = refused.Message
			}
			if gotRefusal != tc.wantRefusal {
				t.Errorf("refusal = %q, want %q", gotRefusal, tc.wantRefusal)
			}
			if diff := cmp.Diff(tc.wantBound, tCtx.VolumeBindings); diff != "" {
				t.Errorf("bound volumes (-want +got):\n%s", diff)
			}
			wantCreates := len(tc.wantBound)
			list.mu.Lock()
			defer list.mu.Unlock()
			if list.createCalls != wantCreates {
				t.Errorf("volumes created = %d, want %d", list.createCalls, wantCreates)
			}
		})
	}
}
