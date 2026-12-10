// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/container"

	"gopkg.in/yaml.v3"
)

type mockContainerRuntime struct {
	typ          container.RuntimeType
	imageExists  bool
	runID        string
	runErr       error
	runOpts      container.RunOptions
	runCount     int
	stopErr      error
	removeErr    error
	stopCalled   bool
	removeCalled bool
	removedID    string
	removeCount  int
	runCtxErr    error
	stopBlocks   chan struct{}
}

func (m *mockContainerRuntime) Type() container.RuntimeType { return m.typ }

func (m *mockContainerRuntime) ImageExists(_ context.Context, _ string) (bool, error) {
	return m.imageExists, nil
}

func (m *mockContainerRuntime) Build(_ context.Context, _ string, _ string, _ io.Writer) error {
	return nil
}

func (m *mockContainerRuntime) Run(ctx context.Context, opts container.RunOptions) (string, error) {
	m.runOpts = opts
	m.runCount++
	m.runCtxErr = ctx.Err()
	if m.runErr != nil {
		return "", m.runErr
	}
	return m.runID, nil
}

func (m *mockContainerRuntime) Stop(_ context.Context, _ string, _ time.Duration) error {
	m.stopCalled = true
	if m.stopBlocks != nil {
		<-m.stopBlocks
		m.stopBlocks = nil
	}
	return m.stopErr
}

func (m *mockContainerRuntime) Remove(_ context.Context, id string) error {
	m.removeCalled = true
	m.removedID = id
	m.removeCount++
	return m.removeErr
}

func (m *mockContainerRuntime) ListContainers(_ context.Context, _ map[string]string) ([]container.ContainerInfo, error) {
	return nil, nil
}

func TestBuildSTRConfig(t *testing.T) {
	cfg := ContainerSTRConfig{
		WorkerID:  "test-worker",
		Namespace: "test-ns",
		ToolsDir:  "/host/tools",
	}

	result := buildSTRConfig(cfg, "127.0.0.1")

	data, err := yaml.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	yamlStr := string(data)
	for _, want := range []string{
		"worker_id: test-worker",
		"namespace: test-ns",
		"volume_root: /volumes",
		"mode: bwrap",
	} {
		if !strings.Contains(yamlStr, want) {
			t.Errorf("missing %q in config YAML:\n%s", want, yamlStr)
		}
	}
	if strings.Contains(yamlStr, "manifest_path") {
		t.Error("manifest_path must not appear in generated config")
	}
}

func TestBuildSTRConfigNoToolsDir(t *testing.T) {
	cfg := ContainerSTRConfig{
		WorkerID:  "test-worker",
		Namespace: "test-ns",
	}

	result := buildSTRConfig(cfg, "127.0.0.1")
	data, err := yaml.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}

	yamlStr := string(data)
	if strings.Contains(yamlStr, "manifest_path") {
		t.Error("manifest_path must not appear when ToolsDir is empty")
	}
}

func TestSTRMountsBinds(t *testing.T) {
	t.Parallel()
	base := strMounts{volumeRoot: "/host/volumes", configPath: "/tmp/str.yaml"}
	withTools := base
	withTools.toolsDir = "/host/tools"
	withScope := base
	withScope.hostMountScope = "/Users/alex"

	tests := []struct {
		name   string
		mounts strMounts
		linked []string
		want   []string
	}{
		{
			name:   "tools dir is bound read-only",
			mounts: withTools,
			want:   []string{"/host/volumes:/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro", "/host/tools:/mnt/tools:ro"},
		},
		{
			name:   "no tools dir and no scope binds only volumes and config",
			mounts: base,
			want:   []string{"/host/volumes:/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro"},
		},
		{
			name:   "host mount scope is bound read-only",
			mounts: withScope,
			want:   []string{"/host/volumes:/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro", "/Users/alex:/host/home:ro"},
		},
		{
			name:   "linked volume under the scope is bound read-write over the read-only scope",
			mounts: withScope,
			linked: []string{"/Users/alex/work:/host/home/work"},
			want: []string{
				"/host/volumes:/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro",
				"/Users/alex:/host/home:ro", "/Users/alex/work:/host/home/work",
			},
		},
		{
			name:   "linked volume at the scope itself replaces the read-only scope bind",
			mounts: withScope,
			linked: []string{"/Users/alex:/host/home"},
			want:   []string{"/host/volumes:/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro", "/Users/alex:/host/home"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := tc.mounts.binds(tc.linked)
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("binds(%v) mismatch (-want +got):\n%s", tc.linked, diff)
			}
		})
	}
}

func writeLinkedVolumeSidecar(t *testing.T, volumeRoot, id, hostPath string) {
	t.Helper()
	dir := filepath.Join(volumeRoot, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", dir, err)
	}
	data := fmt.Sprintf(`{"id":%q,"linked":true,"external_path":%q}`, id, hostPath)
	if err := os.WriteFile(filepath.Join(dir, "volume.json"), []byte(data), 0o600); err != nil {
		t.Fatalf("WriteFile(%s/volume.json): %v", dir, err)
	}
}

func TestLinkedVolumeBinds(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	volumeRoot := t.TempDir()
	outside := t.TempDir()
	project := filepath.Join(scope, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatalf("Mkdir(%s): %v", project, err)
	}
	symlinked := filepath.Join(scope, "symlinked")
	if err := os.Symlink(outside, symlinked); err != nil {
		t.Fatalf("Symlink(%s, %s): %v", outside, symlinked, err)
	}
	colon := filepath.Join(scope, "a:b")
	other := filepath.Join(scope, "other")
	for _, dir := range []string{colon, filepath.Join(outside, "sub"), filepath.Join(other, "sub")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll(%s): %v", dir, err)
		}
	}
	parentToOutside := filepath.Join(scope, "parent-to-outside")
	parentToOther := filepath.Join(scope, "parent-to-other")
	for link, target := range map[string]string{parentToOutside: outside, parentToOther: other} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("Symlink(%s, %s): %v", target, link, err)
		}
	}
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-outside", outside)
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-symlink", symlinked)
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-missing", filepath.Join(scope, "gone"))
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-colon", colon)
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-parent-to-outside", filepath.Join(parentToOutside, "sub"))
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-parent-to-other", filepath.Join(parentToOther, "sub"))

	got, err := linkedVolumeBinds(volumeRoot, scope)

	want := []string{project + ":/host/home/project"}
	if diff := cmp.Diff(want, got); err != nil || diff != "" {
		t.Errorf("linkedVolumeBinds(%s, %s) error = %v, mismatch (-want +got):\n%s", volumeRoot, scope, err, diff)
	}
	if got, err := linkedVolumeBinds(volumeRoot, ""); got != nil || err != nil {
		t.Errorf("linkedVolumeBinds with no scope = %v, %v; want nil, nil", got, err)
	}
	unreadableRoot := filepath.Join(volumeRoot, "vol-project", "volume.json")
	if got, err := linkedVolumeBinds(unreadableRoot, scope); got != nil || err == nil {
		t.Errorf("linkedVolumeBinds(%s) with a volume root that is a file = %v, %v; want nil and an error", unreadableRoot, got, err)
	}
}

func TestLinkedVolumeBindsMapsAPathThroughASymlinkedScope(t *testing.T) {
	t.Parallel()
	realScope := t.TempDir()
	scope := filepath.Join(t.TempDir(), "scope")
	if err := os.Symlink(realScope, scope); err != nil {
		t.Fatalf("Symlink(%s, %s): %v", realScope, scope, err)
	}
	project, err := filepath.EvalSymlinks(realScope)
	if err != nil {
		t.Fatalf("EvalSymlinks(%s): %v", realScope, err)
	}
	project = filepath.Join(project, "project")
	if mkdirErr := os.Mkdir(project, 0o755); mkdirErr != nil {
		t.Fatalf("Mkdir(%s): %v", project, mkdirErr)
	}
	volumeRoot := t.TempDir()
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)

	got, err := linkedVolumeBinds(volumeRoot, scope)

	want := []string{project + ":/host/home/project"}
	if diff := cmp.Diff(want, got); err != nil || diff != "" {
		t.Errorf("linkedVolumeBinds(%s, %s) error = %v, mismatch (-want +got):\n%s", volumeRoot, scope, err, diff)
	}
}

func TestStartContainerSTR(t *testing.T) {
	t.Parallel()
	errRun := errors.New("container start failed")
	tests := []struct {
		name     string
		toolsDir string
		runErr   error
		wantCmd  []string
	}{
		{
			name:     "home scope is bound read-only and a linked volume under it read-write",
			toolsDir: "/host/tools",
			wantCmd:  []string{"--config", "/mnt/config/str.yaml", "--tools-dir", "/mnt/tools"},
		},
		{
			name:    "run failure returns the error and removes the generated config",
			runErr:  errRun,
			wantCmd: []string{"--config", "/mnt/config/str.yaml"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scope := t.TempDir()
			volumeRoot := t.TempDir()
			project := filepath.Join(scope, "project")
			if err := os.Mkdir(project, 0o755); err != nil {
				t.Fatalf("Mkdir(%s): %v", project, err)
			}
			writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
			rt := &mockContainerRuntime{typ: container.RuntimeDocker, imageExists: true, runID: "container-1", runErr: tc.runErr}
			cfg := ContainerSTRConfig{ImageTag: "sam-str:test", ToolsDir: tc.toolsDir, VolumeRoot: volumeRoot, HostMountScope: scope}

			cstr, err := startContainerSTR(t.Context(), rt, cfg, slog.Default(), time.Hour)

			if len(rt.runOpts.Binds) < 2 {
				t.Fatalf("Run binds = %v, want the volume root and config binds first", rt.runOpts.Binds)
			}
			configPath := strings.TrimSuffix(rt.runOpts.Binds[1], ":/mnt/config/str.yaml:ro")
			wantBinds := []string{volumeRoot + ":/volumes", configPath + ":/mnt/config/str.yaml:ro"}
			if tc.toolsDir != "" {
				wantBinds = append(wantBinds, tc.toolsDir+":/mnt/tools:ro")
			}
			wantBinds = append(wantBinds, scope+":/host/home:ro", project+":/host/home/project")
			if diff := cmp.Diff(wantBinds, rt.runOpts.Binds); diff != "" {
				t.Errorf("Run binds mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantCmd, rt.runOpts.Cmd); diff != "" {
				t.Errorf("Run cmd mismatch (-want +got):\n%s", diff)
			}
			if rt.runOpts.Name != "sam-str-container-worker" || rt.runOpts.Image != "sam-str:test" {
				t.Errorf("Run name=%q image=%q, want sam-str-container-worker and sam-str:test", rt.runOpts.Name, rt.runOpts.Image)
			}

			if tc.runErr != nil {
				if !errors.Is(err, tc.runErr) || cstr != nil {
					t.Fatalf("startContainerSTR = %v, %v; want nil and an error wrapping %v", cstr, err, tc.runErr)
				}
				if _, statErr := os.Stat(configPath); !os.IsNotExist(statErr) {
					t.Errorf("Stat(%s) after a failed run = %v, want not exist", configPath, statErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("startContainerSTR: %v", err)
			}
			cstr.Stop(time.Second)
			if rt.removedID != "container-1" {
				t.Errorf("Stop removed container %q, want container-1", rt.removedID)
			}
			if _, statErr := os.Stat(configPath); !os.IsNotExist(statErr) {
				t.Errorf("Stat(%s) after Stop = %v, want not exist", configPath, statErr)
			}
		})
	}
}

func TestStartContainerSTRRestartsWhenAVolumeIsLinked(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		scope := t.TempDir()
		volumeRoot := t.TempDir()
		project := filepath.Join(scope, "project")
		if err := os.Mkdir(project, 0o755); err != nil {
			t.Fatalf("Mkdir(%s): %v", project, err)
		}
		rt := &mockContainerRuntime{typ: container.RuntimeDocker, imageExists: true, runID: "container-1"}
		cfg := ContainerSTRConfig{ImageTag: "sam-str:test", VolumeRoot: volumeRoot, HostMountScope: scope}
		const interval = time.Second

		cstr, err := startContainerSTR(t.Context(), rt, cfg, slog.Default(), interval)
		if err != nil {
			t.Fatalf("startContainerSTR: %v", err)
		}
		writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
		time.Sleep(interval)
		synctest.Wait()
		cstr.Stop(time.Second)

		if rt.runCount != 2 {
			t.Fatalf("Run called %d times, want the start and one restart after linking", rt.runCount)
		}
		wantTail := []string{scope + ":/host/home:ro", project + ":/host/home/project"}
		if got := rt.runOpts.Binds[len(rt.runOpts.Binds)-2:]; !cmp.Equal(wantTail, got) {
			t.Errorf("restarted container scope binds = %v, want %v", got, wantTail)
		}
	})
}

func TestRestartIfLinkedVolumesChanged(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	volumeRoot := t.TempDir()
	project := filepath.Join(scope, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatalf("Mkdir(%s): %v", project, err)
	}
	rt := &mockContainerRuntime{typ: container.RuntimeDocker, runID: "container-new"}
	cstr := &ContainerSTR{
		rt:          rt,
		logger:      slog.Default(),
		runOpts:     container.RunOptions{Image: "sam-str:test", Name: "sam-str-w"},
		mounts:      strMounts{volumeRoot: volumeRoot, configPath: "/tmp/str.yaml", hostMountScope: scope},
		containerID: "container-old",
	}

	cstr.restartIfLinkedVolumesChanged(t.Context())
	if rt.runCount != 0 || rt.stopCalled {
		t.Fatalf("restartIfLinkedVolumesChanged with no linked volumes: runCount=%d stopCalled=%v, want no restart", rt.runCount, rt.stopCalled)
	}

	writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
	cstr.restartIfLinkedVolumesChanged(t.Context())

	if !rt.stopCalled || !rt.removeCalled || rt.runCount != 1 {
		t.Fatalf("restartIfLinkedVolumesChanged after linking: stop=%v remove=%v runCount=%d, want old container replaced once",
			rt.stopCalled, rt.removeCalled, rt.runCount)
	}
	wantBinds := []string{
		volumeRoot + ":/volumes", "/tmp/str.yaml:/mnt/config/str.yaml:ro",
		scope + ":/host/home:ro", project + ":/host/home/project",
	}
	if diff := cmp.Diff(wantBinds, rt.runOpts.Binds); diff != "" {
		t.Errorf("restarted container binds mismatch (-want +got):\n%s", diff)
	}
	if rt.runOpts.Name != "sam-str-w" || cstr.containerID != "container-new" {
		t.Errorf("restarted container name=%q id=%q, want sam-str-w and container-new", rt.runOpts.Name, cstr.containerID)
	}

	cstr.restartIfLinkedVolumesChanged(t.Context())
	if rt.runCount != 1 {
		t.Errorf("restartIfLinkedVolumesChanged with unchanged linked volumes: runCount=%d, want 1", rt.runCount)
	}
}

func TestRestartIfLinkedVolumesChangedRetriesAfterFailedRun(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	volumeRoot := t.TempDir()
	project := filepath.Join(scope, "project")
	if err := os.Mkdir(project, 0o755); err != nil {
		t.Fatalf("Mkdir(%s): %v", project, err)
	}
	writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
	rt := &mockContainerRuntime{typ: container.RuntimeDocker, runID: "container-new", runErr: errors.New("daemon unavailable")}
	cstr := &ContainerSTR{
		rt:          rt,
		logger:      slog.Default(),
		mounts:      strMounts{volumeRoot: volumeRoot, configPath: "/tmp/str.yaml", hostMountScope: scope},
		containerID: "container-old",
	}

	cstr.restartIfLinkedVolumesChanged(t.Context())
	if rt.removedID != "container-old" || cstr.containerID != "" {
		t.Fatalf("after a failed restart: removed=%q containerID=%q, want container-old removed and no container", rt.removedID, cstr.containerID)
	}

	rt.runErr = nil
	rt.removedID = ""
	cstr.restartIfLinkedVolumesChanged(t.Context())
	if rt.runCount != 2 || cstr.containerID != "container-new" || rt.removedID != "" {
		t.Errorf("retry after a failed restart: runCount=%d containerID=%q removed=%q, want 2, container-new and nothing removed",
			rt.runCount, cstr.containerID, rt.removedID)
	}
}

func TestRestartIfLinkedVolumesChangedKeepsTheContainerWhenLinkedVolumesCannotBeListed(t *testing.T) {
	t.Parallel()
	scope := t.TempDir()
	volumeRoot := filepath.Join(t.TempDir(), "root-is-a-file")
	if err := os.WriteFile(volumeRoot, nil, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", volumeRoot, err)
	}
	rt := &mockContainerRuntime{typ: container.RuntimeDocker, runID: "container-new"}
	cstr := &ContainerSTR{
		rt:          rt,
		logger:      slog.Default(),
		mounts:      strMounts{volumeRoot: volumeRoot, configPath: "/tmp/str.yaml", hostMountScope: scope},
		containerID: "container-old",
		linkedBinds: []string{scope + "/project:/host/home/project"},
	}

	cstr.restartIfLinkedVolumesChanged(t.Context())

	if rt.stopCalled || rt.runCount != 0 || cstr.containerID != "container-old" {
		t.Errorf("restartIfLinkedVolumesChanged with an unreadable volume root: stop=%v runCount=%d containerID=%q, want container-old kept",
			rt.stopCalled, rt.runCount, cstr.containerID)
	}
}

func TestStopDuringARestartRemovesTheRestartedContainer(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		scope := t.TempDir()
		volumeRoot := t.TempDir()
		project := filepath.Join(scope, "project")
		if err := os.Mkdir(project, 0o755); err != nil {
			t.Fatalf("Mkdir(%s): %v", project, err)
		}
		release := make(chan struct{})
		rt := &mockContainerRuntime{typ: container.RuntimeDocker, imageExists: true, runID: "container-1", stopBlocks: release}
		cfg := ContainerSTRConfig{ImageTag: "sam-str:test", VolumeRoot: volumeRoot, HostMountScope: scope}
		const interval = time.Second

		cstr, err := startContainerSTR(t.Context(), rt, cfg, slog.Default(), interval)
		if err != nil {
			t.Fatalf("startContainerSTR: %v", err)
		}
		writeLinkedVolumeSidecar(t, volumeRoot, "vol-project", project)
		time.Sleep(interval)
		synctest.Wait()
		stopped := make(chan struct{})
		go func() {
			cstr.Stop(time.Second)
			close(stopped)
		}()
		synctest.Wait()
		close(release)
		<-stopped

		if rt.runCount != 2 || rt.runCtxErr != nil || rt.removeCount != 2 {
			t.Errorf("Stop during a restart: runCount=%d runCtxErr=%v removeCount=%d, want the restart run on a live context and both containers removed",
				rt.runCount, rt.runCtxErr, rt.removeCount)
		}
	})
}

func TestResolveBrokerConnectivity(t *testing.T) {
	rt := &mockContainerRuntime{typ: container.RuntimePodman}
	network, host := resolveBrokerConnectivity(rt)

	if host == "" {
		t.Error("brokerHost should not be empty")
	}
	_ = network
}

func TestWriteSTRConfigFile(t *testing.T) {
	cfg := map[string]any{
		"app_config": map[string]any{
			"worker_id": "test",
		},
	}

	path, err := writeSTRConfigFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(path) }()

	if path == "" {
		t.Fatal("expected non-empty path")
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("generated config is not valid YAML: %v", err)
	}
}

func TestContainerSTRStop(t *testing.T) {
	rt := &mockContainerRuntime{
		typ:   container.RuntimeDocker,
		runID: "container-123",
	}

	cstr := &ContainerSTR{
		rt:          rt,
		containerID: "container-123",
		logger:      slog.Default(),
	}

	cstr.Stop(5 * time.Second)

	if !rt.stopCalled {
		t.Error("Stop should call runtime.Stop")
	}
	if !rt.removeCalled {
		t.Error("Stop should call runtime.Remove")
	}
}

func TestContainerSTRStopCleansTempFiles(t *testing.T) {
	rt := &mockContainerRuntime{
		typ:   container.RuntimeDocker,
		runID: "container-123",
	}

	cfg := map[string]any{"test": true}
	tmpPath, err := writeSTRConfigFile(cfg)
	if err != nil {
		t.Fatal(err)
	}

	cstr := &ContainerSTR{
		rt:          rt,
		containerID: "container-123",
		logger:      slog.Default(),
		tempFiles:   []string{tmpPath},
	}

	cstr.Stop(5 * time.Second)

	if _, err := os.Stat(tmpPath); err == nil {
		t.Error("temp file should have been removed")
	}
}

func TestContainerSTRStopRuntimeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		stopErr   error
		removeErr error
	}{
		{name: "stop failure still removes the container", stopErr: errors.New("stop failed")},
		{name: "remove failure still cleans the temp config", removeErr: errors.New("remove failed")},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tmpPath, err := writeSTRConfigFile(map[string]any{"test": true})
			if err != nil {
				t.Fatalf("writeSTRConfigFile: %v", err)
			}
			rt := &mockContainerRuntime{typ: container.RuntimeDocker, stopErr: tc.stopErr, removeErr: tc.removeErr}
			cstr := &ContainerSTR{rt: rt, containerID: "container-123", logger: slog.Default(), tempFiles: []string{tmpPath}}

			cstr.Stop(time.Second)

			if rt.removedID != "container-123" {
				t.Errorf("Stop removed container %q, want container-123", rt.removedID)
			}
			if _, statErr := os.Stat(tmpPath); !os.IsNotExist(statErr) {
				t.Errorf("Stat(%s) after Stop = %v, want not exist", tmpPath, statErr)
			}
		})
	}
}

func TestContainerSTRRunError(t *testing.T) {
	rt := &mockContainerRuntime{
		typ:         container.RuntimeDocker,
		imageExists: true,
		runErr:      fmt.Errorf("container start failed"),
	}

	_, err := rt.Run(context.Background(), container.RunOptions{})
	if err == nil {
		t.Error("expected error from Run")
	}
}
