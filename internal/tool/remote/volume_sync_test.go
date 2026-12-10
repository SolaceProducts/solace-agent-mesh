// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package remote

import (
	"encoding/json"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const (
	noVolumeSyncInstanceYet = "no tool runtime serving it has announced itself yet; try again in a few minutes"
	oneOfOneCannotSync      = "1 of the 1 tool runtime instances serving it do not advertise object-store volume support. If a rolling upgrade is under way, try again in a few minutes; otherwise check their release, volume store, and per-call isolation settings"
	oneOfTwoCannotSync      = "1 of the 2 tool runtime instances serving it do not advertise object-store volume support. If a rolling upgrade is under way, try again in a few minutes; otherwise check their release, volume store, and per-call isolation settings"
)

const (
	newPodInit      = `{"tool_name":"lookup","description":"d","capabilities":null,"instance_id":"pod-new","volume_sync":1}`
	otherNewPodInit = `{"tool_name":"lookup","description":"d","capabilities":null,"instance_id":"pod-new-2","volume_sync":1}`
	oldPodInit      = `{"tool_name":"lookup","description":"d","capabilities":null,"instance_id":"pod-old"}`
	newPodOffInit   = `{"tool_name":"lookup","description":"d","capabilities":null,"instance_id":"pod-new"}`
)

type volumeSyncStep struct {
	advance time.Duration
	via     string
	init    string
}

func TestTool_VolumeSyncUnsupportedUntilEveryLiveInstanceAdvertisesIt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		steps []volumeSyncStep
		want  string
	}{
		{
			name: "no instance has announced the tool yet",
			want: noVolumeSyncInstanceYet,
		},
		{
			name:  "every instance advertises volume sync",
			steps: []volumeSyncStep{{via: "broadcast", init: newPodInit}, {via: "broadcast", init: otherNewPodInit}},
		},
		{
			name:  "an old STR that sends no volume_sync",
			steps: []volumeSyncStep{{via: "broadcast", init: oldPodInit}},
			want:  oneOfOneCannotSync,
		},
		{
			name:  "a new and an old instance serve the tool during a rollout",
			steps: []volumeSyncStep{{via: "broadcast", init: newPodInit}, {via: "broadcast", init: oldPodInit}},
			want:  oneOfTwoCannotSync,
		},
		{
			name: "the old instance leaves and stops broadcasting",
			steps: []volumeSyncStep{
				{via: "broadcast", init: newPodInit},
				{via: "broadcast", init: oldPodInit},
				{advance: 2 * time.Minute, via: "broadcast", init: newPodInit},
				{advance: 2 * time.Minute, via: "broadcast", init: newPodInit},
			},
		},
		{
			name:  "an instance whose volume store became unavailable stops advertising",
			steps: []volumeSyncStep{{via: "broadcast", init: newPodInit}, {via: "broadcast", init: newPodOffInit}},
			want:  oneOfOneCannotSync,
		},
		{
			name:  "an init_request reply counts as an announcement",
			steps: []volumeSyncStep{{via: "reply", init: newPodInit}},
		},
		{
			name:  "a skill bundle's schema update names no instance",
			steps: []volumeSyncStep{{via: "skill bundle", init: oldPodInit}},
			want:  noVolumeSyncInstanceYet,
		},
		{
			name:  "an alias whose reply came before the volume store probe settled follows its backing binary's broadcasts",
			steps: append([]volumeSyncStep{{via: "reply", init: newPodOffInit}}, slices.Repeat([]volumeSyncStep{{advance: 2 * time.Minute, via: "backing binary", init: newPodInit}}, 5)...),
		},
		{
			name:  "an alias whose backing binary's volume store became unavailable after the reply",
			steps: append([]volumeSyncStep{{via: "reply", init: newPodInit}}, slices.Repeat([]volumeSyncStep{{advance: 2 * time.Minute, via: "backing binary", init: newPodOffInit}}, 5)...),
			want:  oneOfOneCannotSync,
		},
		{
			name:  "every instance has gone quiet",
			steps: []volumeSyncStep{{via: "broadcast", init: newPodInit}, {advance: podBroadcastTTL}},
			want:  noVolumeSyncInstanceYet,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := newFakeClock()
			rt := toolWithClock(clock)
			for _, step := range tc.steps {
				clock.advance(step.advance)
				applyVolumeSyncStep(t, rt, step)
			}
			if got := rt.VolumeSyncUnsupported(); got != tc.want {
				t.Errorf("VolumeSyncUnsupported() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestTool_AnInitFromOneInstanceForgetsAnotherThatWentQuiet(t *testing.T) {
	t.Parallel()
	clock := newFakeClock()
	rt := toolWithClock(clock)
	applyVolumeSyncStep(t, rt, volumeSyncStep{via: "broadcast", init: oldPodInit})
	clock.advance(podBroadcastTTL)
	applyVolumeSyncStep(t, rt, volumeSyncStep{via: "broadcast", init: newPodInit})

	rt.initMu.Lock()
	got := slices.Sorted(maps.Keys(rt.volumeSyncPods))
	rt.initMu.Unlock()
	if want := []string{"pod-new"}; !slices.Equal(got, want) {
		t.Errorf("tracked instances = %v, want %v", got, want)
	}
}

func TestTool_AnOlderInitReplyCannotWithdrawVolumeSync(t *testing.T) {
	t.Parallel()
	rt := toolWithClock(newFakeClock())
	olderReply := remotetool.InitParams{ToolName: "lookup", InstanceID: "pod-a"}
	older := rt.broadcastGeneration()
	rt.ApplyInitParams(&olderReply)
	newer := rt.broadcastGeneration()
	newerReply := olderReply
	newerReply.VolumeSync = remotetool.VolumeSyncVersion

	rt.applyRequestedInit(&newerReply, newer)
	rt.applyRequestedInit(&olderReply, older)

	if got := rt.VolumeSyncUnsupported(); got != "" {
		t.Errorf("VolumeSyncUnsupported() after an older reply = %q, want empty", got)
	}
}

func TestDispatchInits_TheBackingBinarysBroadcastKeepsADynamicAliasAnnounced(t *testing.T) {
	t.Parallel()
	exe, brk := newTestExecutor(t)
	clock := newFakeClock()
	alias := NewTool(&ToolConfig{ToolName: "orders_lookup", ToolPassthroughConfig: map[string]any{"_str_binary": "sql_connector"}}, exe)
	alias.clock = clock.Now
	exe.RegisterTool(alias)
	startExecutor(t, exe)

	alias.applyInit(&remotetool.InitParams{ToolName: "orders_lookup", Description: "d", InstanceID: "pod-a", VolumeSync: remotetool.VolumeSyncVersion}, true)
	clock.advance(2 * time.Minute)
	payload, err := json.Marshal(a2a.NewRequest("", remotetool.MethodInit, &remotetool.InitParams{ToolName: "sql_connector", Description: "d", InstanceID: "pod-a", VolumeSync: remotetool.VolumeSyncVersion}))
	if err != nil {
		t.Fatalf("marshal broadcast: %v", err)
	}
	if err := brk.Publish(t.Context(), remotetool.InitTopic(testNamespace, "sql_connector"), &broker.Message{Payload: payload}); err != nil {
		t.Fatalf("publish broadcast of sql_connector: %v", err)
	}
	deadline := time.After(5 * time.Second)
	for !aliasSawInstanceAt(alias, "pod-a", clock.Now()) {
		select {
		case <-deadline:
			t.Fatal("the broadcast of sql_connector never refreshed the alias orders_lookup")
		case <-time.After(10 * time.Millisecond):
		}
	}
	clock.advance(2 * time.Minute)

	if got := alias.VolumeSyncUnsupported(); got != "" {
		t.Errorf("VolumeSyncUnsupported() = %q four minutes after the alias reply, want \"\"", got)
	}
}

func TestDispatchInits_ABroadcastUnderAnotherNameLeavesAnAnnouncedToolAlone(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		strBinary  string
		reply      string
		broadcasts []volumeSyncBroadcast
	}{
		{
			name:       "an init with no tool name",
			reply:      podASyncingLookupInit,
			broadcasts: []volumeSyncBroadcast{{topicTool: "lookup", params: `{"instance_id":"pod-a"}`}},
		},
		{
			name:      "the in-process fallback its _str_binary names, after the exact-name broadcast",
			strBinary: "fallback_bin",
			broadcasts: []volumeSyncBroadcast{
				{topicTool: "lookup", params: podASyncingLookupInit},
				{topicTool: "fallback_bin", params: fallbackBinInit},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exe, brk := newTestExecutor(t)
			cfg := &ToolConfig{ToolName: "lookup"}
			if tc.strBinary != "" {
				cfg.ToolPassthroughConfig = map[string]any{"_str_binary": tc.strBinary}
			}
			rt := NewTool(cfg, exe)
			marker := NewTool(&ToolConfig{ToolName: "marker"}, exe)
			exe.RegisterTool(rt)
			exe.RegisterTool(marker)
			startExecutor(t, exe)
			if tc.reply != "" {
				applyVolumeSyncStep(t, rt, volumeSyncStep{via: "reply", init: tc.reply})
			}

			for _, b := range append(tc.broadcasts, volumeSyncBroadcast{topicTool: "marker", params: `{"tool_name":"marker","description":"d","capabilities":null,"instance_id":"pod-a","volume_sync":1}`}) {
				publishInit(t, brk, b)
			}
			deadline := time.After(5 * time.Second)
			for marker.VolumeSyncUnsupported() != "" {
				select {
				case <-deadline:
					t.Fatal("the marker broadcast published after the others was never applied")
				case <-time.After(10 * time.Millisecond):
				}
			}

			if got := rt.VolumeSyncUnsupported(); got != "" {
				t.Errorf("VolumeSyncUnsupported() = %q, want \"\"", got)
			}
		})
	}
}

const fallbackBinInit = `{"tool_name":"fallback_bin","description":"d","capabilities":null,"instance_id":"pod-a"}`

const podASyncingLookupInit = `{"tool_name":"lookup","description":"d","capabilities":null,"instance_id":"pod-a","volume_sync":1}`

type volumeSyncBroadcast struct {
	topicTool string
	params    string
}

func publishInit(t *testing.T, brk broker.Broker, b volumeSyncBroadcast) {
	t.Helper()
	payload, err := json.Marshal(a2a.NewRequest("", remotetool.MethodInit, json.RawMessage(b.params)))
	if err != nil {
		t.Fatalf("marshal init %s: %v", b.params, err)
	}
	if err := brk.Publish(t.Context(), remotetool.InitTopic(testNamespace, b.topicTool), &broker.Message{Payload: payload}); err != nil {
		t.Fatalf("publish init on %s: %v", b.topicTool, err)
	}
}

func aliasSawInstanceAt(rt *Tool, instance string, at time.Time) bool {
	rt.initMu.Lock()
	defer rt.initMu.Unlock()
	return rt.volumeSyncPods[instance].seen.Equal(at)
}

func applyVolumeSyncStep(t *testing.T, rt *Tool, step volumeSyncStep) {
	t.Helper()
	if step.init == "" {
		return
	}
	var params remotetool.InitParams
	if err := json.Unmarshal([]byte(step.init), &params); err != nil {
		t.Fatalf("decode init %s: %v", step.init, err)
	}
	switch step.via {
	case "broadcast":
		rt.applyInit(&params, false)
	case "reply":
		rt.applyInit(&params, true)
	case "backing binary":
		rt.recordBackingBinaryVolumeSync(&params)
	case "skill bundle":
		rt.ApplyInitParamsKeepingEffect(&params)
	default:
		t.Fatalf("unknown init path %q", step.via)
	}
}
