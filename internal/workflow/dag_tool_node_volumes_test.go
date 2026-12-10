// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool/remote"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

const volumeToolName = "warm_caches"

const notOwnedRefusal = `tool node "warm" volume binding: volume slot "caches" static: volume vol-caches is not available to this user`

type volumeToolNodeRun struct {
	e       *DAGExecutor
	brk     *broker.DevBroker
	invokes broker.Queue
	volumes volume.Service
}

type volumeRunSetup struct {
	userProp    string
	identity    *auth.Identity
	objectStore bool
	flagOff     bool
	unsynced    bool
}

func newVolumeToolNodeRun(t *testing.T, setup volumeRunSetup) *volumeToolNodeRun {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
	invokes, err := brk.CreateQueue("capture-"+volumeToolName, broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("create capture queue: %v", err)
	}
	if subErr := brk.Subscribe(invokes, remotetool.InvokeTopic("ns", volumeToolName)); subErr != nil {
		t.Fatalf("subscribe capture queue: %v", subErr)
	}

	storeCfg := volume.FilesystemConfig{Root: t.TempDir()}
	if setup.objectStore {
		storeCfg.Objects = objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	}
	volumes, err := volume.OpenFilesystemStore(t.Context(), storeCfg)
	if err != nil {
		t.Fatalf("open volume store: %v", err)
	}
	t.Cleanup(func() { _ = volumes.Close() })
	for _, id := range []string{"vol-caches", "vol-seed"} {
		if _, createErr := volumes.Create(t.Context(), volume.CreateOptions{
			ID: id, Name: id, UserID: "alice", CreatorType: volume.CallerHuman, CreatorName: "alice",
		}); createErr != nil {
			t.Fatalf("create volume %s: %v", id, createErr)
		}
	}

	exe := remote.NewExecutor(brk, "ns", "wf")
	if startErr := exe.Start(t.Context()); startErr != nil {
		t.Fatalf("start executor: %v", startErr)
	}
	t.Cleanup(exe.Stop)
	tools := tool.NewSet()
	remoteTool := remote.NewTool(&remote.ToolConfig{
		ToolName:       volumeToolName,
		TimeoutSeconds: 30,
		VolumeParams: []remote.VolumeParamConfig{
			{Name: "cache_dir", Mode: "readwrite", MountPath: "/caches"},
			{Name: "seed", Mode: "readonly", MountPath: "/seed"},
		},
	}, exe)
	if setup.objectStore && !setup.unsynced {
		remoteTool.ApplyInitParams(&remotetool.InitParams{
			ToolName:   volumeToolName,
			InstanceID: "str-1",
			VolumeSync: remotetool.VolumeSyncVersion,
			VolumeParams: []remotetool.VolumeParam{
				{Name: "cache_dir", Mode: "readwrite", MountPath: "/caches"},
				{Name: "seed", Mode: "readonly", MountPath: "/seed"},
			},
		})
	}
	if regErr := tools.Register(remoteTool); regErr != nil {
		t.Fatalf("register tool: %v", regErr)
	}

	cfg, err := ParseWorkflowConfig("wf", "ns", map[string]any{
		"output_mapping": map[string]any{"result": "{{warm.output}}"},
		"volumes": []any{
			map[string]any{"name": "caches", "provision": "static", "volume_id": "vol-caches", "allow_exec": true},
			map[string]any{"name": "seed", "provision": "static", "volume_id": "vol-seed"},
		},
		"nodes": []any{map[string]any{
			"id": "warm", "type": "tool", "tool_name": volumeToolName,
			"volume_bindings": map[string]any{"cache_dir": "caches", "seed": "seed"},
		}},
	})
	if err != nil {
		t.Fatalf("parse workflow: %v", err)
	}
	dag, err := BuildDependencyGraph(cfg.Nodes)
	if err != nil {
		t.Fatalf("build dag: %v", err)
	}
	flags := flagsOn(features.KeyVolumes)
	if setup.flagOff {
		flags = flagsOn()
	}
	w := newTestWorkflowInstance(cfg, &stubServices{brk: brk, volumes: volumes, features: flags})
	w.dag = dag
	w.tools = tools
	execCtx := NewExecutionContext(context.Background(), "wf-task", "wf-session", nil, a2a.UserProperties{UserID: setup.userProp}, false)
	execCtx.Identity = setup.identity
	e := &DAGExecutor{
		cfg: cfg, dag: dag, state: NewExecutionState(cfg.Name, "exec"),
		execCtx: execCtx, instance: w, logger: slog.Default(),
	}
	t.Cleanup(func() {
		execCtx.Cancel()
		w.wg.Wait()
	})
	return &volumeToolNodeRun{e: e, brk: brk, invokes: invokes, volumes: volumes}
}

func (r *volumeToolNodeRun) start(t *testing.T) {
	t.Helper()
	if err := r.e.Advance(r.e.execCtx.Ctx, &EventStart{TaskID: "wf-task", ContextID: "wf-session"}); err != nil {
		t.Fatalf("Advance(EventStart): %v", err)
	}
}

type capturedInvoke struct {
	ID     string                  `json:"id"`
	Params remotetool.InvokeParams `json:"params"`
}

func (r *volumeToolNodeRun) receiveInvoke(t *testing.T) (capturedInvoke, *broker.Message) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	msg, err := r.brk.Receive(ctx, r.invokes)
	if err != nil {
		t.Fatalf("receive tool invoke: %v", err)
	}
	msg.Ack()
	var req capturedInvoke
	if err := json.Unmarshal(msg.Payload, &req); err != nil {
		t.Fatalf("unmarshal tool invoke: %v", err)
	}
	return req, msg
}

func (r *volumeToolNodeRun) failure(t *testing.T) *ErrorInfo {
	t.Helper()
	r.e.instance.wg.Wait()
	r.e.mu.Lock()
	defer r.e.mu.Unlock()
	return r.e.state.ErrorState
}

func (r *volumeToolNodeRun) assertNoInvokePublished(t *testing.T) {
	t.Helper()
	const sentinel = "sentinel"
	if err := r.brk.Publish(t.Context(), remotetool.InvokeTopic("ns", volumeToolName), &broker.Message{Payload: []byte(sentinel)}); err != nil {
		t.Fatalf("publish sentinel: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	msg, err := r.brk.Receive(ctx, r.invokes)
	if err != nil {
		t.Fatalf("receive sentinel: %v", err)
	}
	if got := string(msg.Payload); got != sentinel {
		t.Errorf("the refused node published a tool invoke %s, want nothing before the sentinel", got)
	}
}

func TestToolNodeCarriesItsVolumeBindingsToTheSTR(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup volumeRunSetup
	}{
		{name: "run user from the userId property", setup: volumeRunSetup{userProp: "alice"}},
		{name: "verified identity wins over a userId property naming someone else", setup: volumeRunSetup{userProp: "mallory", identity: &auth.Identity{UserID: "alice"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			run := newVolumeToolNodeRun(t, tt.setup)

			run.start(t)
			req, _ := run.receiveInvoke(t)

			want := []remotetool.VolumeBinding{
				{VolumeID: "vol-caches", MountPath: "/caches", ReadOnly: false, AllowExec: true},
				{VolumeID: "vol-seed", MountPath: "/seed", ReadOnly: true},
			}
			if diff := cmp.Diff(want, req.Params.VolumeBindings); diff != "" {
				t.Errorf("tool invoke VolumeBindings mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestToolNodeRefusesAVolumeBindingWithoutCallingTheTool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		setup   volumeRunSetup
		wantErr string
	}{
		{
			name:    "userId property names a user who does not own the volume",
			setup:   volumeRunSetup{userProp: "mallory"},
			wantErr: notOwnedRefusal,
		},
		{
			name:    "object store: userId property names a user who does not own the volume",
			setup:   volumeRunSetup{userProp: "mallory", objectStore: true},
			wantErr: notOwnedRefusal,
		},
		{
			name:    "verified identity is not the owner though the userId property is",
			setup:   volumeRunSetup{userProp: "alice", identity: &auth.Identity{UserID: "mallory"}},
			wantErr: notOwnedRefusal,
		},
		{
			name:    "object store: verified identity is not the owner though the userId property is",
			setup:   volumeRunSetup{userProp: "alice", identity: &auth.Identity{UserID: "mallory"}, objectStore: true},
			wantErr: notOwnedRefusal,
		},
		{
			name:    "verified identity without a user",
			setup:   volumeRunSetup{userProp: "alice", identity: &auth.Identity{}},
			wantErr: notOwnedRefusal,
		},
		{
			name:    "volumes feature off",
			setup:   volumeRunSetup{userProp: "alice", flagOff: true},
			wantErr: `tool node "warm" binds a volume, but the volumes feature is off; set SAM_FEATURE_VOLUMES=true on the AWE and the STR. The volume was not bound and the tool did not run`,
		},
		{
			name:    "object store: no tool runtime has announced volume sync",
			setup:   volumeRunSetup{userProp: "alice", objectStore: true, unsynced: true},
			wantErr: `tool node "warm" needs a volume, but no tool runtime serving it has announced itself yet; try again in a few minutes. The volume was not bound and the tool did not run`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			run := newVolumeToolNodeRun(t, tt.setup)

			run.start(t)

			got := run.failure(t)
			if got == nil || got.FailedNodeID != "warm" || got.ErrorMessage != tt.wantErr {
				t.Errorf("workflow ErrorState = %+v, want node warm failed with %q", got, tt.wantErr)
			}
			run.assertNoInvokePublished(t)
		})
	}
}

func TestToolNodeObjectStoreVolumeCallCarriesOwnerAndGeneration(t *testing.T) {
	t.Parallel()
	run := newVolumeToolNodeRun(t, volumeRunSetup{userProp: "mallory", identity: &auth.Identity{UserID: "alice"}, objectStore: true})
	caches, err := run.volumes.Get(t.Context(), "vol-caches")
	if err != nil {
		t.Fatalf("Get(vol-caches): %v", err)
	}
	seed, err := run.volumes.Get(t.Context(), "vol-seed")
	if err != nil {
		t.Fatalf("Get(vol-seed): %v", err)
	}
	if caches.Generation == "" || seed.Generation == "" {
		t.Fatalf("generations = %q and %q, want both set by the object store", caches.Generation, seed.Generation)
	}

	run.start(t)
	req, _ := run.receiveInvoke(t)

	for i := range req.Params.VolumeBindings {
		req.Params.VolumeBindings[i].QuotaBytesLeft = nil
	}
	want := []remotetool.VolumeBinding{
		{VolumeID: "vol-caches", MountPath: "/caches", AllowExec: true, OwnerUserID: "alice", Generation: caches.Generation},
		{VolumeID: "vol-seed", MountPath: "/seed", ReadOnly: true, OwnerUserID: "alice", Generation: seed.Generation},
	}
	if diff := cmp.Diff(want, req.Params.VolumeBindings); diff != "" {
		t.Errorf("tool invoke VolumeBindings mismatch (-want +got):\n%s", diff)
	}
}

func TestToolNodeRecordsTheSizeTheSTRSavedToAnObjectStoreVolume(t *testing.T) {
	t.Parallel()
	run := newVolumeToolNodeRun(t, volumeRunSetup{userProp: "alice", objectStore: true})

	run.start(t)
	req, msg := run.receiveInvoke(t)
	payload, err := json.Marshal(a2a.NewResponse(req.ID, remotetool.InvokeResult{
		ToolResult: map[string]any{"status": "success"},
		Volumes:    []remotetool.VolumeOutcome{{VolumeID: "vol-caches", MountPath: "/caches", Status: remotetool.VolumeSaved, Manifest: 3, TotalBytes: 40}},
	}))
	if err != nil {
		t.Fatalf("marshal tool result: %v", err)
	}
	if err = run.brk.Publish(t.Context(), msg.UserProperties[remotetool.PropReplyTo], &broker.Message{Payload: payload}); err != nil {
		t.Fatalf("publish tool result: %v", err)
	}

	if got := run.failure(t); got != nil {
		t.Fatalf("workflow ErrorState = %+v, want the node to succeed", got)
	}
	caches, err := run.volumes.Get(t.Context(), "vol-caches")
	if err != nil {
		t.Fatalf("Get(vol-caches): %v", err)
	}
	if caches.SizeBytes != 40 {
		t.Errorf("vol-caches SizeBytes = %d, want 40, the size the STR reported saving", caches.SizeBytes)
	}
}
