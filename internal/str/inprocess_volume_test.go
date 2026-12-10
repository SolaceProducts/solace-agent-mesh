// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
	samtoolsdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func volumeReportingWorker(t *testing.T, mode string) (*Worker, *mockVolumeService, *ManifestEntry, *artifact.ScopedService) {
	t.Helper()
	svc := newMockVolumeService()
	svc.volumes["vol-1"] = mockVolume{path: t.TempDir()}
	w, entry, artSvc := volumeStoreWorker(t, mode, WorkerConfig{VolumeService: svc})
	return w, svc, entry, artSvc
}

func volumeStoreWorker(t *testing.T, mode string, stores WorkerConfig) (*Worker, *ManifestEntry, *artifact.ScopedService) {
	t.Helper()
	const toolName = "where_is_my_volume"
	td := samtoolsdk.NewTool(toolName, "Report the workspace volume's mount.",
		func(_ context.Context, _ struct{}, tc *samtoolsdk.ToolContext) (*samtoolsdk.Result, error) {
			return samtoolsdk.OK("ok", samtoolsdk.WithData(map[string]any{"mounts": tc.VolumeMounts})), nil
		},
		samtoolsdk.WithVolumeParams(samtoolsdk.VolumeParamDecl{Name: "workspace", Mode: mode, MountPath: "/workspace"}))

	artSvc := &artifact.ScopedService{Inner: memory.New(), Scope: "namespace", Namespace: "test-ns"}
	w := NewWorker(&testServices{brk: newTestBroker(t), artifacts: artSvc}, WorkerConfig{
		WorkerID: "vol", Namespace: "test-ns", Sandbox: SandboxConfig{Mode: "direct"},
		InProcessTools: []*samtoolsdk.ToolDef{td}, VolumeService: stores.VolumeService, ObjectVolumes: stores.ObjectVolumes,
	})
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init() with in-process tool %q: %v", toolName, err)
	}
	entry := w.manifest.GetTool(toolName)
	if entry == nil {
		t.Fatalf("tool %q not registered", toolName)
	}
	return w, entry, artSvc
}

func invokeWithWorkspace(t *testing.T, w *Worker, entry *ManifestEntry, artSvc *artifact.ScopedService) ([]samtoolsdk.VolumeMount, *remotetool.InvokeError) {
	t.Helper()
	result, invokeErr := w.executeInProcessTool(t.Context(), &remotetool.InvokeParams{
		ToolName: entry.ToolName, TaskID: "task-vol", AppName: "agent", UserID: "user", SessionID: "sess",
		Args:           map[string]any{},
		VolumeBindings: []remotetool.VolumeBinding{{VolumeID: "vol-1", MountPath: "/workspace"}},
	}, entry, artSvc, func(string) {})
	if invokeErr != nil {
		return nil, invokeErr
	}
	raw, err := json.Marshal(result.ToolResult)
	if err != nil {
		t.Fatalf("json.Marshal(tool result of %q): %v", entry.ToolName, err)
	}
	var wire struct {
		Data struct {
			Mounts []samtoolsdk.VolumeMount `json:"mounts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", raw, err)
	}
	return wire.Data.Mounts, nil
}

func TestInProcessTool_GetsItsBoundVolumeDirectory(t *testing.T) {
	t.Parallel()
	w, svc, entry, artSvc := volumeReportingWorker(t, "readonly")
	if len(entry.VolumeParams) != 1 || entry.VolumeParams[0].Name != "workspace" {
		t.Fatalf("manifest volume params = %+v, want the tool's workspace so an agent or workflow can bind it", entry.VolumeParams)
	}

	mounts, invokeErr := invokeWithWorkspace(t, w, entry, artSvc)
	if invokeErr != nil {
		t.Fatalf("invoke error: %s %s", invokeErr.Code, invokeErr.Message)
	}
	want := samtoolsdk.VolumeMount{VolumeID: "vol-1", MountPath: svc.volumes["vol-1"].path, DeclaredPath: "/workspace", ReadOnly: true}
	if len(mounts) != 1 || mounts[0] != want {
		t.Errorf("mounts = %+v, want %+v: nothing is mounted in the STR process, so the tool gets the volume's directory", mounts, want)
	}
	if _, locked := svc.locks["vol-1"]; locked {
		t.Error("a readonly volume was write-locked")
	}
}

func TestInProcessTool_ReleasesTheWriteLockWhenTheCallEnds(t *testing.T) {
	t.Parallel()
	w, svc, entry, artSvc := volumeReportingWorker(t, "readwrite")
	if _, invokeErr := invokeWithWorkspace(t, w, entry, artSvc); invokeErr != nil {
		t.Fatalf("invoke error: %s %s", invokeErr.Code, invokeErr.Message)
	}
	if len(svc.releasedLog) != 1 || len(svc.locks) != 0 {
		t.Errorf("released = %v, locks = %v, want the readwrite lock taken and released", svc.releasedLog, svc.locks)
	}

	svc.locks["vol-1"] = "another-task"
	_, invokeErr := invokeWithWorkspace(t, w, entry, artSvc)
	if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeLocked {
		t.Errorf("err = %+v, want VOLUME_LOCKED while another call holds the volume", invokeErr)
	}
}

func TestInProcessTool_RefusesAVolumeItCannotServe(t *testing.T) {
	t.Parallel()
	objectStore := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	dirStore := newMockVolumeService()
	dirStore.volumes["vol-1"] = mockVolume{path: t.TempDir()}
	tests := []struct {
		name   string
		stores WorkerConfig
	}{
		{name: "no volume store", stores: WorkerConfig{}},
		{name: "object-store volumes", stores: WorkerConfig{ObjectVolumes: ObjectVolumes{Store: objectStore, SingleUser: true}}},
		{name: "object-store volumes beside a directory store", stores: WorkerConfig{VolumeService: dirStore, ObjectVolumes: ObjectVolumes{Store: objectStore, SingleUser: true}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w, entry, artSvc := volumeStoreWorker(t, "readwrite", tt.stores)
			mounts, invokeErr := invokeWithWorkspace(t, w, entry, artSvc)
			if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError {
				t.Errorf("invokeWithWorkspace(%q) = mounts %+v, err %+v, want VOLUME_ERROR instead of running without its volume", entry.ToolName, mounts, invokeErr)
			}
		})
	}
}
