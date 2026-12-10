// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

const (
	testVolumeOwner = "user-1"
	testVolumeID    = "vol-1"
	testMountPath   = "/workspace"
)

const testVolumeGeneration = "gen-1"

var testObjectVolume = objectvol.Volume{Owner: testVolumeOwner, ID: testVolumeID, Generation: testVolumeGeneration}

func objectVolumeParams(readOnly bool) *remotetool.InvokeParams {
	params := minimalParams()
	params.UserID = testVolumeOwner
	params.VolumeBindings = []remotetool.VolumeBinding{{
		VolumeID:   testVolumeID,
		MountPath:  testMountPath,
		ReadOnly:   readOnly,
		Generation: testVolumeGeneration,
	}}
	return params
}

func seedObjectVolume(t *testing.T, store *objectvol.Store, files map[string]string) {
	t.Helper()
	dir := t.TempDir()
	base, err := store.Restore(context.Background(), testObjectVolume, dir, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore before seeding: %v", err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("os.WriteFile %s: %v", name, err)
		}
	}
	if _, err := store.Save(context.Background(), testObjectVolume, dir, base, objectvol.SaveOptions{}); err != nil {
		t.Fatalf("Save while seeding: %v", err)
	}
}

func objectVolumeFiles(t *testing.T, store *objectvol.Store) (int64, map[string]string) {
	t.Helper()
	dir := t.TempDir()
	m, err := store.Restore(context.Background(), testObjectVolume, dir, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	got := map[string]string{}
	for name := range m.Files {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("os.ReadFile %s: %v", name, err)
		}
		got[name] = string(data)
	}
	return m.Number, got
}

func newObjectVolumeRunner(t *testing.T) (*SandboxRunner, *objectvol.Store) {
	t.Helper()
	store := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	runner := newDirectRunner(t)
	runner.objectVolumes = ObjectVolumes{Store: store, SingleUser: true}
	return runner, store
}

func recordVolumeMetrics(runner *SandboxRunner) *recordingMetrics {
	rec := &recordingMetrics{}
	runner.metrics = newSTRMetrics(rec)
	return rec
}

func volumeCounters(rec *recordingMetrics) []recordedSample {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var got []recordedSample
	for _, c := range rec.counters {
		if c.name == metricVolumeSaves || c.name == metricVolumeRestores {
			got = append(got, c)
		}
	}
	return got
}

func volumeRestoreSample(outcome, reason string) recordedSample {
	return recordedSample{name: metricVolumeRestores, value: 1, labels: []string{"outcome", outcome, "reason", reason}}
}

func volumeSaveSample(outcome, reason string) recordedSample {
	return recordedSample{name: metricVolumeSaves, value: 1, labels: []string{"outcome", outcome, "reason", reason}}
}

func checkVolumeCounters(t *testing.T, rec *recordingMetrics, want []recordedSample) {
	t.Helper()
	if diff := cmp.Diff(want, volumeCounters(rec), cmp.AllowUnexported(recordedSample{})); diff != "" {
		t.Errorf("volume counters (-want +got):\n%s", diff)
	}
}

func volumeNotSavedLogLine(t *testing.T, logs string) string {
	t.Helper()
	for line := range strings.Lines(logs) {
		if strings.Contains(line, `msg="volume not saved after a successful tool call"`) {
			return line
		}
	}
	t.Fatalf("no volume-not-saved log line in:\n%s", logs)
	return ""
}

func TestSandboxObjectVolumeSavesOnlyAfterASuccessfulCall(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	tests := []struct {
		name         string
		script       string
		readOnly     bool
		quotaLeft    *int64
		wantCode     remotetool.ErrorCode
		wantOutcomes []remotetool.VolumeOutcome
		wantVersion  int64
		wantFiles    map[string]string
		wantSave     []recordedSample
	}{
		{
			name:         "success saves the changed files",
			script:       `cat volumes/0/notes.txt > volumes/0/copy.txt; echo second >> volumes/0/notes.txt; echo '{"result":"ok"}' > result.json`,
			wantOutcomes: []remotetool.VolumeOutcome{{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeSaved, Manifest: 2, TotalBytes: 19}},
			wantVersion:  2,
			wantFiles:    map[string]string{"notes.txt": "first\nsecond\n", "copy.txt": "first\n"},
			wantSave:     []recordedSample{volumeSaveSample("ok", "saved")},
		},
		{
			name:         "success without changes saves no version",
			script:       `echo '{"result":"ok"}' > result.json`,
			wantOutcomes: []remotetool.VolumeOutcome{{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeUnchanged, Manifest: 1, TotalBytes: 6}},
			wantVersion:  1,
			wantFiles:    map[string]string{"notes.txt": "first\n"},
			wantSave:     []recordedSample{volumeSaveSample("ok", "unchanged")},
		},
		{
			name:        "non-zero exit saves nothing",
			script:      `echo lost > volumes/0/notes.txt; exit 3`,
			wantCode:    remotetool.ErrToolExitNonzero,
			wantVersion: 1,
			wantFiles:   map[string]string{"notes.txt": "first\n"},
		},
		{
			name:        "tool error saves nothing",
			script:      `echo lost > volumes/0/notes.txt; echo '{"error":"bad input"}' > result.json`,
			wantCode:    remotetool.ErrToolError,
			wantVersion: 1,
			wantFiles:   map[string]string{"notes.txt": "first\n"},
		},
		{
			name:   "tool that reports an error status saves nothing",
			script: `echo lost > volumes/0/notes.txt; echo '{"result":{"status":"error","message":"no"}}' > result.json`,
			wantOutcomes: []remotetool.VolumeOutcome{{
				VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeNotSaved, Manifest: 1,
				Reason: "the tool reported an error, so its file changes were not saved",
			}},
			wantVersion: 1,
			wantFiles:   map[string]string{"notes.txt": "first\n"},
		},
		{
			name:      "a save past the quota left saves nothing",
			script:    `echo second >> volumes/0/notes.txt; echo '{"result":"ok"}' > result.json`,
			quotaLeft: new(int64(0)),
			wantOutcomes: []remotetool.VolumeOutcome{{
				VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeNotSaved, Manifest: 1,
				Reason: "quota: saving would add 7 bytes, more than the 0 bytes left in the user's volume storage quota",
			}},
			wantVersion: 1,
			wantFiles:   map[string]string{"notes.txt": "first\n"},
			wantSave:    []recordedSample{volumeSaveSample("failed", "quota_exceeded")},
		},
		{
			name:         "read-only binding saves nothing and reports the volume unchanged",
			script:       `echo changed > volumes/0/notes.txt; echo '{"result":"ok"}' > result.json`,
			readOnly:     true,
			wantOutcomes: []remotetool.VolumeOutcome{{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeUnchanged, Manifest: 1, TotalBytes: 6}},
			wantVersion:  1,
			wantFiles:    map[string]string{"notes.txt": "first\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runner, store := newObjectVolumeRunner(t)
			rec := recordVolumeMetrics(runner)
			seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
			script := writeScript(t, t.TempDir(), "tool.sh", tt.script)

			params := objectVolumeParams(tt.readOnly)
			params.VolumeBindings[0].QuotaBytesLeft = tt.quotaLeft
			result, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

			var gotCode remotetool.ErrorCode
			var gotOutcomes []remotetool.VolumeOutcome
			if invokeErr != nil {
				gotCode = invokeErr.Code
			} else {
				gotOutcomes = result.Volumes
			}
			if gotCode != tt.wantCode {
				t.Errorf("error code = %q, want %q (err %v)", gotCode, tt.wantCode, invokeErr)
			}
			if diff := cmp.Diff(tt.wantOutcomes, gotOutcomes); diff != "" {
				t.Errorf("volume outcomes (-want +got):\n%s", diff)
			}
			version, files := objectVolumeFiles(t, store)
			if version != tt.wantVersion {
				t.Errorf("stored version = %d, want %d", version, tt.wantVersion)
			}
			if diff := cmp.Diff(tt.wantFiles, files); diff != "" {
				t.Errorf("stored files (-want +got):\n%s", diff)
			}
			checkVolumeCounters(t, rec, append([]recordedSample{volumeRestoreSample("ok", "restored")}, tt.wantSave...))
		})
	}
}

func TestSandboxObjectVolumeConflictReportsToolOkFilesNotSaved(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	rec := recordVolumeMetrics(runner)
	var logs bytes.Buffer
	runner.logger = captureLogger(&logs)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	release := filepath.Join(dir, "release")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	script := writeScript(t, t.TempDir(), "tool.sh",
		"touch "+ready+"; while [ ! -f "+release+" ]; do sleep 0.01; done; echo mine > volumes/0/notes.txt; echo '{\"result\":\"done\"}' > result.json")

	type execOutcome struct {
		result *remotetool.InvokeResult
		err    *remotetool.InvokeError
	}
	done := make(chan execOutcome, 1)
	go func() {
		result, invokeErr := runner.Execute(ctx, objectVolumeParams(false), minimalEntry(script), nil, func(string) {})
		done <- execOutcome{result, invokeErr}
	}()
	waitForVolumeTool(ctx, t, ready)

	seedObjectVolume(t, store, map[string]string{"notes.txt": "theirs\n"})
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatalf("release tool: %v", err)
	}
	var got execOutcome
	select {
	case got = <-done:
	case <-ctx.Done():
		t.Fatalf("Execute did not finish: %v", ctx.Err())
	}

	if got.err != nil {
		t.Fatalf("Execute error = %v, want the tool to succeed", got.err)
	}
	want := []remotetool.VolumeOutcome{{
		VolumeID:  testVolumeID,
		MountPath: testMountPath,
		Status:    remotetool.VolumeNotSaved,
		Manifest:  1,
		Reason:    "another call changed the same files since this call started (volume now at manifest 2): notes.txt",
	}}
	if diff := cmp.Diff(want, got.result.Volumes); diff != "" {
		t.Errorf("volume outcomes (-want +got):\n%s", diff)
	}
	if status := got.result.ToolResult["status"]; status != "partial" {
		t.Errorf("tool result status = %v, want partial", status)
	}
	_, files := objectVolumeFiles(t, store)
	if diff := cmp.Diff(map[string]string{"notes.txt": "theirs\n"}, files); diff != "" {
		t.Errorf("stored files (-want +got):\n%s", diff)
	}
	checkVolumeCounters(t, rec, []recordedSample{volumeRestoreSample("ok", "restored"), volumeSaveSample("conflict", "changed_paths")})
	if line := volumeNotSavedLogLine(t, logs.String()); !strings.Contains(line, "level=INFO") || !strings.Contains(line, "reason=changed_paths") {
		t.Errorf("volume-not-saved log line = %q, want level INFO with reason changed_paths", line)
	}
}

func TestSandboxObjectVolumeStoreFailureOnSaveWarnsWithTheReason(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	if os.Geteuid() == 0 {
		t.Skip("root writes through read-only permissions")
	}
	storeDir := t.TempDir()
	store := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(storeDir)))
	runner := newDirectRunner(t)
	runner.objectVolumes = ObjectVolumes{Store: store, SingleUser: true}
	rec := recordVolumeMetrics(runner)
	var logs bytes.Buffer
	runner.logger = captureLogger(&logs)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	t.Cleanup(func() {
		if err := restoreOwnerWrite(storeDir); err != nil {
			t.Errorf("restore write permission on the store: %v", err)
		}
	})
	script := writeScript(t, t.TempDir(), "tool.sh",
		"chmod -R a-w "+storeDir+"; echo changed > volumes/0/notes.txt; echo '{\"result\":\"ok\"}' > result.json")

	result, invokeErr := runner.Execute(t.Context(), objectVolumeParams(false), minimalEntry(script), nil, func(string) {})

	if invokeErr != nil {
		t.Fatalf("Execute error = %v, want the tool to succeed", invokeErr)
	}
	want := []remotetool.VolumeOutcome{{
		VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeNotSaved, Manifest: 1,
		Reason: "the volume store could not be reached",
	}}
	if diff := cmp.Diff(want, result.Volumes); diff != "" {
		t.Errorf("volume outcomes (-want +got):\n%s", diff)
	}
	checkVolumeCounters(t, rec, []recordedSample{volumeRestoreSample("ok", "restored"), volumeSaveSample("failed", "store_unavailable")})
	if line := volumeNotSavedLogLine(t, logs.String()); !strings.Contains(line, "level=WARN") || !strings.Contains(line, "reason=store_unavailable") {
		t.Errorf("volume-not-saved log line = %q, want level WARN with reason store_unavailable", line)
	}
}

const wantVolumeIsolationError = "object-store volumes require per-call filesystem isolation on a multi-user deployment (bwrap with fresh_proc enabled)"

func TestSandboxRefusesObjectVolumeCallsItCannotRun(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	store := objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
	tests := []struct {
		name        string
		mode        string
		freshProc   bool
		volumes     ObjectVolumes
		userID      string
		verifiedID  string
		generation  string
		wantMessage string
	}{
		{
			name:        "store unavailable with volumes off",
			mode:        "direct",
			volumes:     ObjectVolumes{Unavailable: "the volumes feature is off", Disabled: true},
			userID:      testVolumeOwner,
			wantMessage: "the volume store is unavailable on this tool runtime: the volumes feature is off",
		},
		{
			name:        "store unavailable with volumes on",
			mode:        "bwrap",
			freshProc:   true,
			volumes:     ObjectVolumes{Unavailable: "the artifact store could not be checked for conditional writes at startup"},
			userID:      testVolumeOwner,
			wantMessage: "the volume store is unavailable on this tool runtime: the artifact store could not be checked for conditional writes at startup",
		},
		{
			name:        "unverified user on a deployment that is not single-user",
			mode:        "bwrap",
			freshProc:   true,
			volumes:     ObjectVolumes{Store: store},
			userID:      testVolumeOwner,
			wantMessage: "a volume needs a verified user, and this call carried none; volumes without one work only on a single-user deployment",
		},
		{
			name:        "verified user without per-call isolation",
			mode:        "direct",
			volumes:     ObjectVolumes{Store: store},
			userID:      testVolumeOwner,
			verifiedID:  testVolumeOwner,
			generation:  testVolumeGeneration,
			wantMessage: wantVolumeIsolationError,
		},
		{
			name:        "verified user with process limits only",
			mode:        "prlimit-only",
			volumes:     ObjectVolumes{Store: store},
			userID:      testVolumeOwner,
			verifiedID:  testVolumeOwner,
			generation:  testVolumeGeneration,
			wantMessage: wantVolumeIsolationError,
		},
		{
			name:        "verified user under bwrap without fresh proc",
			mode:        "bwrap",
			volumes:     ObjectVolumes{Store: store},
			userID:      testVolumeOwner,
			verifiedID:  testVolumeOwner,
			generation:  testVolumeGeneration,
			wantMessage: wantVolumeIsolationError,
		},
		{
			name:        "no volume store configured",
			mode:        "direct",
			userID:      testVolumeOwner,
			wantMessage: "this tool runtime has no volume store configured, so it cannot run a call bound to a volume",
		},
		{
			name:        "no user on a single-user deployment",
			mode:        "direct",
			volumes:     ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient())), SingleUser: true},
			generation:  testVolumeGeneration,
			wantMessage: "a volume needs the user the call runs for",
		},
		{
			name:        "a linked folder has no stored copy",
			mode:        "direct",
			volumes:     ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient())), SingleUser: true},
			userID:      testVolumeOwner,
			wantMessage: "volume " + testVolumeID + " has no copy in the volume store because it was created before this storage format or is a linked folder, so re-create it or use it with the directory volume store",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			script := writeScript(t, t.TempDir(), "tool.sh", `echo '{"result":"ok"}' > result.json`)
			runner := newDirectRunner(t)
			runner.cfg.Mode = tt.mode
			runner.freshProc = tt.freshProc
			runner.objectVolumes = tt.volumes
			params := objectVolumeParams(false)
			params.UserID = tt.userID
			params.VerifiedUserID = tt.verifiedID
			params.VolumeBindings[0].Generation = tt.generation

			_, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

			if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || invokeErr.Message != tt.wantMessage {
				t.Errorf("Execute error = %v, want %s %q", invokeErr, remotetool.ErrVolumeError, tt.wantMessage)
			}
		})
	}
}

func TestWorkerObjectVolumeUsesTheVerifiedUserAsOwner(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	store := objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
	seedObjectVolume(t, store, map[string]string{"notes.txt": "mine\n"})
	manifest := writeTestManifest(t)
	writeScript(t, filepath.Dir(manifest), "echo_tool", `echo '{"result":"ok"}' > result.json; echo appended >> volumes/0/notes.txt`)
	brk := newTestBroker(t)
	svc := &testServices{
		brk:           brk,
		authenticator: &fakeAuthenticator{identity: &auth.Identity{UserID: testVolumeOwner}},
	}
	worker := NewWorker(svc, WorkerConfig{
		WorkerID: "volume-owner-worker", Namespace: "test-ns",
		ManifestPaths: []string{manifest},
		Sandbox:       SandboxConfig{Mode: "direct"},
		ObjectVolumes: ObjectVolumes{Store: store, SingleUser: true},
	})
	if err := worker.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init worker: %v", err)
	}
	worker.runner.volumesOff = false
	if err := worker.Start(t.Context()); err != nil {
		t.Fatalf("Start worker: %v", err)
	}
	t.Cleanup(func() { _ = worker.Stop(context.Background()) })
	params := objectVolumeParams(false)
	params.ToolName = "echo_tool"
	params.UserID = "USER-1"
	params.VolumeBindings[0].OwnerUserID = testVolumeOwner

	(&spendSTR{brk: brk}).invoke(t, *params, map[string]string{remotetool.PropAuthToken: "test-token"})

	_, files := objectVolumeFiles(t, store)
	if diff := cmp.Diff(map[string]string{"notes.txt": "mine\nappended\n"}, files); diff != "" {
		t.Errorf("verified user's stored files (-want +got):\n%s", diff)
	}
}

func TestSandboxRefusesAnotherUsersObjectVolume(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		userID string
	}{
		{name: "another user", userID: "another-user"},
		{name: "case variant is a different storage owner", userID: "USER-1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
			seedObjectVolume(t, store, map[string]string{"notes.txt": "private data\n"})
			runner := NewSandboxRunner(SandboxConfig{Mode: "bwrap", WorkBaseDir: t.TempDir()}, testLogger())
			runner.freshProc = true
			runner.objectVolumes = ObjectVolumes{Store: store}
			params := objectVolumeParams(false)
			params.UserID = tc.userID
			params.VerifiedUserID = params.UserID
			params.VolumeBindings[0].OwnerUserID = testVolumeOwner

			_, invokeErr := runner.Execute(t.Context(), params, minimalEntry("/unused-tool"), nil, func(string) {})

			wantMessage := "volume " + testVolumeID + " is not available to the call's user"
			if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || invokeErr.Message != wantMessage {
				t.Errorf("Execute error = %v, want %s %q", invokeErr, remotetool.ErrVolumeError, wantMessage)
			}
		})
	}
}

func TestSandboxObjectVolumeSaveAgainstAnotherInvocationWithTheSameToolCallID(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	tests := []struct {
		name        string
		parentTask  string
		otherParent string
		want        remotetool.VolumeOutcome
		wantFiles   map[string]string
		wantSave    recordedSample
	}{
		{
			name:        "another task's call merges",
			parentTask:  "agent-task-b",
			otherParent: "agent-task-a",
			want:        remotetool.VolumeOutcome{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeSaved, Manifest: 3, TotalBytes: 18},
			wantFiles:   map[string]string{"notes.txt": "first\n", "theirs.txt": "theirs\n", "mine.txt": "mine\n"},
			wantSave:    volumeSaveSample("merged", "saved"),
		},
		{
			name:        "a retry of the same task's call reports the earlier save",
			parentTask:  "agent-task-a",
			otherParent: "agent-task-a",
			want:        remotetool.VolumeOutcome{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeSaved, Manifest: 2, TotalBytes: 13},
			wantFiles:   map[string]string{"notes.txt": "first\n", "theirs.txt": "theirs\n"},
			wantSave:    volumeSaveSample("ok", "saved"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runner, store := newObjectVolumeRunner(t)
			rec := recordVolumeMetrics(runner)
			seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
			dir := t.TempDir()
			ready := filepath.Join(dir, "ready")
			release := filepath.Join(dir, "release")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			script := writeScript(t, t.TempDir(), "tool.sh",
				"touch "+ready+"; while [ ! -f "+release+" ]; do sleep 0.01; done; echo mine > volumes/0/mine.txt; echo '{\"result\":\"done\"}' > result.json")
			params := objectVolumeParams(false)
			params.TaskID = "task-b"
			params.ParentTaskID = tt.parentTask
			params.ToolCallID = "call-1"
			otherTask := objectVolumeParams(false)
			otherTask.TaskID = "task-a"
			otherTask.ParentTaskID = tt.otherParent
			otherTask.ToolCallID = params.ToolCallID

			type execOutcome struct {
				result *remotetool.InvokeResult
				err    *remotetool.InvokeError
			}
			done := make(chan execOutcome, 1)
			go func() {
				result, invokeErr := runner.Execute(ctx, params, minimalEntry(script), nil, func(string) {})
				done <- execOutcome{result, invokeErr}
			}()
			waitForVolumeTool(ctx, t, ready)

			otherDir := t.TempDir()
			otherBase, err := store.Restore(context.Background(), testObjectVolume, otherDir, objectvol.Limits{})
			if err != nil {
				t.Fatalf("Restore for the other invocation: %v", err)
			}
			if err := os.WriteFile(filepath.Join(otherDir, "theirs.txt"), []byte("theirs\n"), 0o600); err != nil {
				t.Fatalf("os.WriteFile theirs.txt: %v", err)
			}
			if _, err := store.Save(context.Background(), testObjectVolume, otherDir, otherBase, objectvol.SaveOptions{WriterKey: volumeWriterKey(otherTask)}); err != nil {
				t.Fatalf("Save for the other invocation: %v", err)
			}
			if err := os.WriteFile(release, nil, 0o600); err != nil {
				t.Fatalf("release tool: %v", err)
			}
			var got execOutcome
			select {
			case got = <-done:
			case <-ctx.Done():
				t.Fatalf("Execute did not finish: %v", ctx.Err())
			}

			if got.err != nil {
				t.Fatalf("Execute error = %v, want the tool to succeed", got.err)
			}
			if diff := cmp.Diff([]remotetool.VolumeOutcome{tt.want}, got.result.Volumes); diff != "" {
				t.Errorf("volume outcomes (-want +got):\n%s", diff)
			}
			_, files := objectVolumeFiles(t, store)
			if diff := cmp.Diff(tt.wantFiles, files); diff != "" {
				t.Errorf("stored files (-want +got):\n%s", diff)
			}
			checkVolumeCounters(t, rec, []recordedSample{volumeRestoreSample("ok", "restored"), tt.wantSave})
		})
	}
}

func TestSandboxObjectVolumeRefusesAManifestFormatItDoesNotKnow(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	objects := objectstore.NewStore(objectstore.NewMemoryClient())
	ownerSum := sha256.Sum256([]byte(testVolumeOwner))
	manifestKey := objectvol.KeyRoot + hex.EncodeToString(ownerSum[:]) + "/" + testVolumeID + "/" + testVolumeGeneration + "/v/0000000001.json"
	if err := objects.PutIfAbsent(t.Context(), manifestKey, strings.NewReader(`{"format":2,"number":1,"files":{}}`)); err != nil {
		t.Fatalf("objects.PutIfAbsent: %v", err)
	}
	runner := newDirectRunner(t)
	runner.objectVolumes = ObjectVolumes{Store: objectvol.New(objects), SingleUser: true}
	script := writeScript(t, t.TempDir(), "tool.sh", `echo '{"result":"ok"}' > result.json`)

	_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(false), minimalEntry(script), nil, func(string) {})

	const want = "restoring volume vol-1: volume manifest 1 uses format 2, which this release cannot read; it reads only format 1"
	if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || invokeErr.Message != want {
		t.Errorf("Execute error = %v, want %s %q", invokeErr, remotetool.ErrVolumeError, want)
	}
}

func TestHealthIsDegradedWithTheReasonWhenTheVolumeStoreIsUnavailable(t *testing.T) {
	t.Parallel()
	const warn = `level=WARN msg="object-store volumes are unavailable without per-call isolation"`
	store := objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
	tests := []struct {
		name        string
		mode        string
		freshProc   string
		volumes     ObjectVolumes
		wantErr     string
		wantWarning string
	}{
		{name: "object store not configured"},
		{
			name: "volume store unavailable",
			mode: "bwrap", freshProc: freshProcAlways,
			volumes: ObjectVolumes{Unavailable: "the artifact store could not be checked for conditional writes at startup"},
			wantErr: "volume store unavailable: the artifact store could not be checked for conditional writes at startup: degraded",
		},
		{
			name:    "volumes feature off",
			volumes: ObjectVolumes{Unavailable: "the volumes feature is off", Disabled: true},
		},
		{
			name: "multi-user bwrap without fresh proc is degraded",
			mode: "bwrap", freshProc: freshProcNever,
			volumes:     ObjectVolumes{Store: store},
			wantErr:     "volume store unavailable: " + wantVolumeIsolationError + ": degraded",
			wantWarning: "mode=bwrap freshProc=false",
		},
		{
			name:        "multi-user direct mode with an unavailable store names both reasons",
			mode:        "direct",
			volumes:     ObjectVolumes{Unavailable: "the artifact store could not be checked for conditional writes at startup"},
			wantErr:     "volume store unavailable: " + wantVolumeIsolationError + "; the artifact store could not be checked for conditional writes at startup: degraded",
			wantWarning: "mode=direct freshProc=false",
		},
		{
			name: "multi-user bwrap with fresh proc is healthy",
			mode: "bwrap", freshProc: freshProcAlways,
			volumes: ObjectVolumes{Store: store},
		},
		{
			name:    "single-user direct mode is healthy",
			volumes: ObjectVolumes{Store: store, SingleUser: true},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
			w := NewWorker(&testServices{brk: newTestBroker(t), logger: logger}, WorkerConfig{
				WorkerID:      "volume-health-worker",
				Namespace:     "test-ns",
				Sandbox:       SandboxConfig{Mode: tt.mode, FreshProc: tt.freshProc, MaxConcurrentExecutions: 1, MaxInFlight: 1},
				ObjectVolumes: tt.volumes,
			})
			if err := w.Init(t.Context(), nil); err != nil {
				t.Fatalf("Init: %v", err)
			}
			gotWarnings := strings.Count(logs.String(), warn)
			if tt.wantWarning == "" {
				if gotWarnings != 0 {
					t.Errorf("Init logged %d volume isolation warnings, want none", gotWarnings)
				}
			} else if gotWarnings != 1 || !strings.Contains(logs.String(), tt.wantWarning) {
				t.Errorf("Init logged %d volume isolation warnings in %q, want one with %q", gotWarnings, logs.String(), tt.wantWarning)
			}
			if err := w.Start(t.Context()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { _ = w.Stop(context.Background()) })

			err := w.Health()

			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("Health() = %v, want healthy", err)
				}
				return
			}
			if err == nil || err.Error() != tt.wantErr || !errors.Is(err, runtime.ErrDegraded) {
				t.Errorf("Health() = %v, want %q wrapping runtime.ErrDegraded", err, tt.wantErr)
			}
		})
	}
}

func waitForVolumeTool(ctx context.Context, t *testing.T, ready string) {
	t.Helper()
	poll := time.NewTicker(10 * time.Millisecond)
	defer poll.Stop()
	for {
		if _, err := os.Stat(ready); err == nil {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("tool did not signal readiness: %v", ctx.Err())
		case <-poll.C:
		}
	}
}

func TestSandboxObjectVolumeSavesTheMountedDirectoryAfterARename(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	script := writeScript(t, t.TempDir(), "tool.sh", `mv volumes/0 volumes/mounted
mkdir volumes/0
echo mounted > volumes/mounted/marker.txt
echo replacement > volumes/0/marker.txt
echo '{"result":"ok"}' > result.json`)

	_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(false), minimalEntry(script), nil, func(string) {})

	if invokeErr != nil {
		t.Fatalf("Execute: %v", invokeErr)
	}
	version, files := objectVolumeFiles(t, store)
	if version != 1 {
		t.Errorf("stored manifest = %d, want 1", version)
	}
	if diff := cmp.Diff(map[string]string{"marker.txt": "mounted\n"}, files); diff != "" {
		t.Errorf("stored files (-want +got):\n%s", diff)
	}
}

func TestSandboxObjectVolumeRefusesDuplicateWrites(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	params := objectVolumeParams(false)
	params.VolumeBindings = append(params.VolumeBindings, remotetool.VolumeBinding{
		VolumeID:   testVolumeID,
		MountPath:  "/other",
		Generation: testVolumeGeneration,
	})
	script := writeScript(t, t.TempDir(), "tool.sh", `echo changed > volumes/0/marker.txt; echo '{"result":"ok"}' > result.json`)

	_, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

	const want = "volume vol-1 is mounted for writing more than once in this call"
	if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || invokeErr.Message != want {
		t.Errorf("Execute = %v, want %s %q", invokeErr, remotetool.ErrVolumeError, want)
	}
	if version, _ := objectVolumeFiles(t, store); version != 0 {
		t.Errorf("stored manifest = %d, want 0", version)
	}
}

func TestSandboxObjectVolumeLimitsApplyToRestoreAndSave(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	runner.objectVolumes.Limits = objectvol.Limits{MaxFiles: 1}
	rec := recordVolumeMetrics(runner)
	script := writeScript(t, t.TempDir(), "tool.sh", `echo changed > volumes/0/extra.txt; echo '{"result":"ok"}' > result.json`)
	params := objectVolumeParams(false)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})

	res, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

	if invokeErr != nil {
		t.Fatalf("Execute with an oversized save: %v", invokeErr)
	}
	outcomes := res.Volumes
	if len(outcomes) != 1 || outcomes[0].Status != remotetool.VolumeNotSaved || outcomes[0].Manifest != 1 {
		t.Errorf("Execute volume outcomes = %+v, want not saved at manifest 1", outcomes)
	}
	seedObjectVolume(t, store, map[string]string{"extra.txt": "allowed during seeding"})

	_, invokeErr = runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

	if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || !strings.Contains(invokeErr.Message, "found 2 files") {
		t.Errorf("Execute with an oversized restore = %v, want volume limit error", invokeErr)
	}
	checkVolumeCounters(t, rec, []recordedSample{
		volumeRestoreSample("ok", "restored"),
		volumeSaveSample("failed", "limit_exceeded"),
		volumeRestoreSample("failed", "limit_exceeded"),
	})
}

func TestVolumeStoreProbeRetriesATransientFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		rec := &recordingMetrics{}
		objects := objectstore.NewStore(objectstore.NewMemoryClient())
		probe := NewVolumeStoreProbe(func(ctx context.Context) error {
			attempts++
			if attempts == 1 {
				return errors.New("transient backend error")
			}
			return objects.ProbeConditionalWrite(ctx)
		}, newDirectRunner(t).logger, rec)
		const transient = "the artifact store could not be checked for conditional writes"
		if got := probe.Check(t.Context()); got != transient {
			t.Errorf("first Check = %q, want %q", got, transient)
		}
		if got := probe.Check(t.Context()); got != transient {
			t.Errorf("Check during backoff = %q, want %q", got, transient)
		}

		<-time.After(volumeProbeRetry)
		if got := probe.Check(t.Context()); got != "" {
			t.Errorf("Check after backoff = %q, want available", got)
		}
		if got := probe.unavailable(); got != "" {
			t.Errorf("probe unavailable = %q, want available", got)
		}
		wantGauges := []recordedSample{
			{name: metricVolumeStoreAvailable, value: 0},
			{name: metricVolumeStoreAvailable, value: 1},
		}
		if diff := cmp.Diff(wantGauges, rec.gauges, cmp.AllowUnexported(recordedSample{})); diff != "" {
			t.Errorf("volume store gauges (-want +got):\n%s", diff)
		}
	})
}

type slowVolumeObjects struct {
	objectvol.Objects
	getDelay time.Duration
	putDelay time.Duration
}

func (s slowVolumeObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := storeLatency(ctx, s.getDelay); err != nil {
		return nil, err
	}
	return s.Objects.Get(ctx, key)
}

func (s slowVolumeObjects) Put(ctx context.Context, key string, rd io.Reader) error {
	if err := storeLatency(ctx, s.putDelay); err != nil {
		return err
	}
	return s.Objects.Put(ctx, key, rd)
}

func storeLatency(ctx context.Context, d time.Duration) error {
	if d == 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func TestSandboxObjectVolumeRestoreAndSaveHaveTheirOwnBounds(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	const timedOut = "the call was cancelled or timed out during volume processing"
	tests := []struct {
		name           string
		getDelay       time.Duration
		putDelay       time.Duration
		restoreTimeout time.Duration
		saveTimeout    time.Duration
		readOnly       bool
		script         string
		wantErr        string
		wantOutcomes   []remotetool.VolumeOutcome
		wantVersion    int64
		wantFailureLog []string
	}{
		{
			name:     "a slow restore leaves the tool its whole timeout",
			getDelay: 300 * time.Millisecond,
			readOnly: true,
			script:   "sleep 0.8; echo '{\"result\":\"ok\"}' > result.json",
			wantOutcomes: []remotetool.VolumeOutcome{{
				VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeUnchanged, Manifest: 1, TotalBytes: 6,
			}},
			wantVersion: 1,
		},
		{
			name:     "a tool that runs close to its timeout still saves its files",
			putDelay: 400 * time.Millisecond,
			script:   "sleep 0.8; echo second >> volumes/0/notes.txt; echo '{\"result\":\"ok\"}' > result.json",
			wantOutcomes: []remotetool.VolumeOutcome{{
				VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeSaved, Manifest: 2, TotalBytes: 13,
			}},
			wantVersion: 2,
		},
		{
			name:           "a restore that outlasts its bound fails the call",
			getDelay:       time.Minute,
			restoreTimeout: 100 * time.Millisecond,
			script:         "echo '{\"result\":\"ok\"}' > result.json",
			wantErr:        "restoring volume vol-1: " + timedOut,
			wantVersion:    1,
			wantFailureLog: []string{"WARN timeout"},
		},
		{
			name:        "a save that outlasts its bound reports the files not saved",
			putDelay:    time.Minute,
			saveTimeout: 100 * time.Millisecond,
			script:      "echo second >> volumes/0/notes.txt; echo '{\"result\":\"ok\"}' > result.json",
			wantOutcomes: []remotetool.VolumeOutcome{{
				VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeNotSaved, Manifest: 1, Reason: timedOut,
			}},
			wantVersion:    1,
			wantFailureLog: []string{"WARN timeout"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			objects := objectstore.NewStore(objectstore.NewMemoryClient())
			store := objectvol.New(objects)
			seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
			runner := newDirectRunner(t)
			runner.objectVolumes = ObjectVolumes{
				Store:          objectvol.New(slowVolumeObjects{Objects: objects, getDelay: tt.getDelay, putDelay: tt.putDelay}),
				SingleUser:     true,
				RestoreTimeout: tt.restoreTimeout,
				SaveTimeout:    tt.saveTimeout,
			}
			var logs bytes.Buffer
			runner.logger = captureLogger(&logs)
			params := objectVolumeParams(tt.readOnly)
			params.TimeoutSeconds = 1
			script := writeScript(t, t.TempDir(), "tool.sh", tt.script)

			result, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

			var gotErr string
			var gotOutcomes []remotetool.VolumeOutcome
			if invokeErr != nil {
				gotErr = invokeErr.Message
			} else {
				gotOutcomes = result.Volumes
			}
			if gotErr != tt.wantErr {
				t.Errorf("Execute error = %q, want %q", gotErr, tt.wantErr)
			}
			if diff := cmp.Diff(tt.wantOutcomes, gotOutcomes); diff != "" {
				t.Errorf("Execute volume outcomes (-want +got):\n%s", diff)
			}
			if version, _ := objectVolumeFiles(t, store); version != tt.wantVersion {
				t.Errorf("stored manifest = %d, want %d", version, tt.wantVersion)
			}
			if diff := cmp.Diff(tt.wantFailureLog, volumeFailureLogLines(logs.String())); diff != "" {
				t.Errorf("volume failure log level and reason (-want +got):\n%s", diff)
			}
		})
	}
}

func volumeFailureLogLines(logs string) []string {
	var got []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, `msg="volume restore failed"`) || strings.Contains(line, `msg="volume not saved after a successful tool call"`) {
			got = append(got, logFieldValue(line, "level")+" "+logFieldValue(line, "reason"))
		}
	}
	return got
}

func logFieldValue(line, key string) string {
	for field := range strings.FieldsSeq(line) {
		if value, ok := strings.CutPrefix(field, key+"="); ok {
			return value
		}
	}
	return ""
}

func TestSandboxObjectVolumeCallStopsWaitingForComputeAfterItsBound(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	runner.objectVolumes.ComputeWaitTimeout = 100 * time.Millisecond
	runner.compute = newComputeBudget(1)
	if err := runner.compute.acquire(t.Context()); err != nil {
		t.Fatalf("acquire the only compute slot: %v", err)
	}
	t.Cleanup(runner.compute.release)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	script := writeScript(t, dir, "tool.sh", "touch "+shellSingleQuote(marker))

	_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(true), minimalEntry(script), nil, func(string) {})

	const wantErr = `tool "test_tool" did not start: no compute slot freed up within 100ms after its volumes were restored. Run fewer calls at the same time`
	var gotErr string
	if invokeErr != nil {
		gotErr = invokeErr.Message
	}
	if gotErr != wantErr {
		t.Errorf("Execute error = %q, want %q", gotErr, wantErr)
	}
	if _, err := os.Stat(marker); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(tool marker) error = %v, want the tool not to have run", err)
	}
}

type snapshotWatchingObjects struct {
	objectvol.Objects
	onStagedPut func()
}

func (s snapshotWatchingObjects) Put(ctx context.Context, key string, rd io.Reader) error {
	if strings.Contains(key, "staging/") {
		s.onStagedPut()
	}
	return s.Objects.Put(ctx, key, rd)
}

func uploadSnapshotsInWorkDirs(t *testing.T, workBase string) int {
	t.Helper()
	count := 0
	err := filepath.WalkDir(workBase, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "sam-volume-blob-") && strings.HasPrefix(filepath.Base(filepath.Dir(path)), workDirPrefix) {
			count++
		}
		return nil
	})
	if err != nil {
		t.Errorf("walk the work base dir: %v", err)
	}
	return count
}

func TestSandboxObjectVolumeSnapshotsUploadsInTheCallWorkDir(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	objects := objectstore.NewStore(objectstore.NewMemoryClient())
	store := objectvol.New(objects)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	runner := newDirectRunner(t)
	workBase := runner.cfg.WorkBaseDir
	var mu sync.Mutex
	var duringUpload []int
	watched := snapshotWatchingObjects{Objects: objects, onStagedPut: func() {
		found := uploadSnapshotsInWorkDirs(t, workBase)
		mu.Lock()
		duringUpload = append(duringUpload, found)
		mu.Unlock()
	}}
	runner.objectVolumes = ObjectVolumes{Store: objectvol.New(watched), SingleUser: true}
	script := writeScript(t, t.TempDir(), "tool.sh", "echo second >> volumes/0/notes.txt; echo '{\"result\":\"ok\"}' > result.json")

	_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(false), minimalEntry(script), nil, func(string) {})

	if invokeErr != nil {
		t.Fatalf("Execute error = %v, want the tool to succeed", invokeErr)
	}
	mu.Lock()
	defer mu.Unlock()
	if diff := cmp.Diff([]int{1}, duringUpload); diff != "" {
		t.Errorf("upload snapshots in the call work dir at each staged upload (-want +got):\n%s", diff)
	}
	if after := uploadSnapshotsInWorkDirs(t, workBase); after != 0 {
		t.Errorf("upload snapshots left in work dirs after the call = %d, want 0", after)
	}
}

func TestSandboxObjectVolumeChecksTheStoreBeforeRestoring(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	tests := []struct {
		name     string
		probeErr error
		wantErr  string
	}{
		{"the store passes the probe", nil, ""},
		{"the store fails the probe", errors.New("bucket unreachable"),
			"the volume store is unavailable on this tool runtime: the artifact store could not be checked for conditional writes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			runner, store := newObjectVolumeRunner(t)
			runner.objectVolumes.Probe = NewVolumeStoreProbe(func(context.Context) error { return tt.probeErr }, runner.logger, &recordingMetrics{})
			seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
			script := writeScript(t, t.TempDir(), "tool.sh", `echo '{"result":"ok"}' > result.json`)

			_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(true), minimalEntry(script), nil, func(string) {})

			var gotErr string
			if invokeErr != nil {
				gotErr = invokeErr.Message
			}
			if gotErr != tt.wantErr {
				t.Errorf("Execute error = %q, want %q", gotErr, tt.wantErr)
			}
		})
	}
}

func TestHealthRecoversAfterATransientVolumeStoreProbeFailure(t *testing.T) {
	t.Parallel()
	brk := newTestBroker(t)
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		rec := &recordingMetrics{}
		probe := NewVolumeStoreProbe(func(context.Context) error {
			attempts++
			if attempts == 1 {
				return errors.New("transient backend error")
			}
			return nil
		}, newDirectRunner(t).logger, rec)
		probe.Check(t.Context())
		w := NewWorker(&testServices{brk: brk}, WorkerConfig{
			WorkerID:      "volume-health-worker",
			Namespace:     "test-ns",
			Sandbox:       SandboxConfig{Mode: "direct", MaxConcurrentExecutions: 1, MaxInFlight: 1},
			ObjectVolumes: ObjectVolumes{Store: objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient())), SingleUser: true, Probe: probe},
		})
		if err := w.Init(t.Context(), nil); err != nil {
			t.Fatalf("Init: %v", err)
		}
		const degraded = "volume store unavailable: the artifact store could not be checked for conditional writes: degraded"
		if err := w.Health(); err == nil || err.Error() != degraded {
			t.Errorf("Health() during the probe backoff = %v, want %q", err, degraded)
		}

		<-time.After(volumeProbeRetry)
		_ = w.Health()
		synctest.Wait()

		if err := w.Health(); err != nil {
			t.Errorf("Health() after the probe recovers = %v, want healthy", err)
		}
		wantGauges := []recordedSample{
			{name: metricVolumeStoreAvailable, value: 0},
			{name: metricVolumeStoreAvailable, value: 1},
		}
		if diff := cmp.Diff(wantGauges, rec.gauges, cmp.AllowUnexported(recordedSample{})); diff != "" {
			t.Errorf("volume store gauges (-want +got):\n%s", diff)
		}
	})
}

func deliverVolumeInvoke(t *testing.T, w *Worker, brk broker.Broker, payload []byte, redelivered bool) *remotetool.InvokeResult {
	t.Helper()
	replyTopic := "test-ns/reply/echo_tool/" + idgen.New()
	replyQ, err := brk.CreateQueue(replyTopic, broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("CreateQueue(%s): %v", replyTopic, err)
	}
	if err = brk.Subscribe(replyQ, replyTopic); err != nil {
		t.Fatalf("Subscribe(%s): %v", replyTopic, err)
	}
	msg := broker.NewDeliveredMessage("invoke-msg", remotetool.InvokeTopic("test-ns", "echo_tool"), payload, func() {}, nil)
	msg.Redelivered = redelivered
	msg.UserProperties = map[string]string{
		remotetool.PropReplyTo:  replyTopic,
		remotetool.PropClientID: "test-agent",
		remotetool.PropUserID:   testVolumeOwner,
	}

	w.handleInvocation(t.Context(), msg, w.manifest.GetTool("echo_tool"))

	recvCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	resp, err := brk.Receive(recvCtx, replyQ)
	if err != nil {
		t.Fatalf("Receive invoke response: %v", err)
	}
	resp.Ack()
	var out struct {
		Result *remotetool.InvokeResult `json:"result"`
		Error  *remotetool.InvokeError  `json:"error"`
	}
	if err := json.Unmarshal(resp.Payload, &out); err != nil {
		t.Fatalf("json.Unmarshal invoke response: %v", err)
	}
	if out.Error != nil || out.Result == nil {
		t.Fatalf("invoke response = result %v, error %v, want a result", out.Result, out.Error)
	}
	return out.Result
}

func TestRedeliveredCallKeepsItsFirstVolumeSave(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	store := objectvol.New(objectstore.NewStore(objectstore.NewMemoryClient()))
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	manifest := writeTestManifest(t)
	writeScript(t, filepath.Dir(manifest), "echo_tool", `echo appended >> volumes/0/notes.txt; echo '{"result":"ok"}' > result.json`)
	brk := newTestBroker(t)
	w := NewWorker(&testServices{brk: brk}, WorkerConfig{
		WorkerID: "volume-redelivery-worker", Namespace: "test-ns",
		ManifestPaths: []string{manifest},
		Sandbox:       SandboxConfig{Mode: "direct"},
		ObjectVolumes: ObjectVolumes{Store: store, SingleUser: true},
	})
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init worker: %v", err)
	}
	w.runner.volumesOff = false
	params := objectVolumeParams(false)
	params.ToolName = "echo_tool"
	payload, err := json.Marshal(a2a.NewRequest("invoke-redelivered", remotetool.MethodInvoke, params))
	if err != nil {
		t.Fatalf("json.Marshal invoke: %v", err)
	}
	deliverVolumeInvoke(t, w, brk, payload, false)
	otherBase, otherDir := testVolumeRestore(t, store)
	if err := os.WriteFile(filepath.Join(otherDir, "other.txt"), []byte("later\n"), 0o600); err != nil {
		t.Fatalf("os.WriteFile other.txt: %v", err)
	}
	if _, err := store.Save(t.Context(), testObjectVolume, otherDir, otherBase, objectvol.SaveOptions{WriterKey: "task-other"}); err != nil {
		t.Fatalf("Save for the other task: %v", err)
	}

	result := deliverVolumeInvoke(t, w, brk, payload, true)

	want := []remotetool.VolumeOutcome{{VolumeID: testVolumeID, MountPath: testMountPath, Status: remotetool.VolumeSaved, Manifest: 2, TotalBytes: 15}}
	if diff := cmp.Diff(want, result.Volumes); diff != "" {
		t.Errorf("redelivered call volume outcomes (-want +got):\n%s", diff)
	}
	version, files := objectVolumeFiles(t, store)
	if version != 3 {
		t.Errorf("stored manifest = %d, want 3", version)
	}
	if diff := cmp.Diff(map[string]string{"notes.txt": "first\nappended\n", "other.txt": "later\n"}, files); diff != "" {
		t.Errorf("stored files (-want +got):\n%s", diff)
	}
}

func testVolumeRestore(t *testing.T, store *objectvol.Store) (objectvol.Manifest, string) {
	t.Helper()
	dir := t.TempDir()
	base, err := store.Restore(t.Context(), testObjectVolume, dir, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return base, dir
}

func restoreOwnerWrite(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return os.Chmod(path, info.Mode().Perm()|0o200)
	})
}

func resettableProbe(attempts *int, fails int) *VolumeStoreProbe {
	return NewVolumeStoreProbe(func(context.Context) error {
		*attempts++
		if *attempts <= fails {
			return errors.New("transient backend error")
		}
		return nil
	}, slog.New(slog.DiscardHandler), nil)
}

func (p *VolumeStoreProbe) skipBackoff() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextTry = time.Time{}
}

func TestSandboxObjectVolumeRestoreRecoversAfterATransientProbeFailure(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	runner, store := newObjectVolumeRunner(t)
	seedObjectVolume(t, store, map[string]string{"notes.txt": "first\n"})
	attempts := 0
	probe := resettableProbe(&attempts, 1)
	runner.objectVolumes.Probe = probe
	script := writeScript(t, t.TempDir(), "tool.sh", `echo '{"result":"ok"}' > result.json`)

	_, invokeErr := runner.Execute(t.Context(), objectVolumeParams(true), minimalEntry(script), nil, func(string) {})

	if invokeErr == nil || invokeErr.Code != remotetool.ErrVolumeError || !strings.Contains(invokeErr.Message, "could not be checked for conditional writes") {
		t.Fatalf("Execute during a failed probe = %v, want %s naming the failed check", invokeErr, remotetool.ErrVolumeError)
	}

	probe.skipBackoff()

	if _, invokeErr := runner.Execute(t.Context(), objectVolumeParams(true), minimalEntry(script), nil, func(string) {}); invokeErr != nil {
		t.Errorf("Execute after the probe recovers = %v, want success", invokeErr)
	}
}

func TestSandboxObjectVolumeRestoreFailureIsLoggedWithoutTheErrorText(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	objects := objectstore.NewStore(objectstore.NewMemoryClient())
	ownerSum := sha256.Sum256([]byte(testVolumeOwner))
	manifestKey := objectvol.KeyRoot + hex.EncodeToString(ownerSum[:]) + "/" + testVolumeID + "/" + testVolumeGeneration + "/v/0000000001.json"
	if err := objects.PutIfAbsent(t.Context(), manifestKey, strings.NewReader(`{"format":2,"number":1,"files":{}}`)); err != nil {
		t.Fatalf("objects.PutIfAbsent: %v", err)
	}
	var logs bytes.Buffer
	runner := newDirectRunner(t)
	runner.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelWarn}))
	runner.objectVolumes = ObjectVolumes{Store: objectvol.New(objects), SingleUser: true}
	script := writeScript(t, t.TempDir(), "tool.sh", `echo '{"result":"ok"}' > result.json`)

	if _, invokeErr := runner.Execute(t.Context(), objectVolumeParams(false), minimalEntry(script), nil, func(string) {}); invokeErr == nil {
		t.Fatal("Execute with an unreadable manifest = nil error, want a volume error")
	}

	got := logs.String()
	if n := strings.Count(got, `level=WARN msg="volume restore failed"`); n != 1 {
		t.Errorf("logs = %q has %d WARN volume restore failed lines, want 1", got, n)
	}
	for _, want := range []string{"volumeID=" + testVolumeID, "errorClass=", "errorLen="} {
		if !strings.Contains(got, want) {
			t.Errorf("logs = %q, want %s", got, want)
		}
	}
	for _, leaked := range []string{"format 2", "which this release cannot read"} {
		if strings.Contains(got, leaked) {
			t.Errorf("logs = %q contain the error text %q, want it left out", got, leaked)
		}
	}
}

func TestHandleInvocationPassesRedeliveryToTheVolumeSave(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	brk := newTestBroker(t)
	store := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir())))
	w := NewWorker(&testServices{brk: brk}, WorkerConfig{
		WorkerID:      "redelivery-worker",
		Namespace:     "test-ns",
		ManifestPaths: []string{writeTestManifest(t)},
		Sandbox:       SandboxConfig{Mode: "direct", WorkBaseDir: t.TempDir(), DefaultTimeoutSeconds: 10},
		ObjectVolumes: ObjectVolumes{Store: store, SingleUser: true},
	})
	ctx := t.Context()
	if err := w.Init(ctx, nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	w.runner.volumesOff = false
	script := writeScript(t, t.TempDir(), "tool.sh", `echo run >> volumes/0/log.txt; echo '{"result":"ok"}' > result.json`)
	entry := minimalEntry(script)
	w.manifest.Register(entry.ToolName, entry)
	replyTopic := "test-ns/reply/invoke/redelivery"
	replies := subscribedQueue(t, brk, "redelivery-reply-q", replyTopic)
	payload, err := json.Marshal(a2a.NewRequest("invoke-1", remotetool.MethodInvoke, remotetool.InvokeParams{
		ToolName:       entry.ToolName,
		TaskID:         "task-1",
		UserID:         testVolumeOwner,
		ToolCallID:     "call-1",
		VolumeBindings: objectVolumeParams(false).VolumeBindings,
	}))
	if err != nil {
		t.Fatalf("marshal invoke: %v", err)
	}
	deliver := func(redelivered bool) remotetool.VolumeOutcome {
		t.Helper()
		msg := broker.NewDeliveredMessage("invoke-msg", remotetool.InvokeTopic("test-ns", entry.ToolName), payload, func() {}, nil)
		msg.Redelivered = redelivered
		msg.UserProperties = map[string]string{remotetool.PropReplyTo: replyTopic, remotetool.PropClientID: "test-agent", remotetool.PropUserID: testVolumeOwner}
		w.handleInvocation(ctx, msg, entry)
		var reply struct {
			Result *remotetool.InvokeResult `json:"result"`
			Error  *remotetool.InvokeError  `json:"error"`
		}
		raw := receiveOne(t, brk, replies)
		if decodeErr := json.Unmarshal(raw, &reply); decodeErr != nil || reply.Result == nil || len(reply.Result.Volumes) != 1 {
			t.Fatalf("reply %s = %+v, %v, want one volume outcome", raw, reply, decodeErr)
		}
		return reply.Result.Volumes[0]
	}

	first := deliver(false)
	other := t.TempDir()
	base, err := store.Restore(ctx, testObjectVolume, other, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if err := os.WriteFile(filepath.Join(other, "other.txt"), []byte("later"), 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	if _, err := store.Save(ctx, testObjectVolume, other, base, objectvol.SaveOptions{WriterKey: "someone-else"}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	again := deliver(true)

	if first.Status != remotetool.VolumeSaved || again.Status != remotetool.VolumeSaved || again.Manifest != first.Manifest {
		t.Errorf("redelivered outcome = %+v after first %+v, want saved at the first manifest", again, first)
	}
	if latest, files := objectVolumeFiles(t, store); latest != first.Manifest+1 || files["log.txt"] != "run\n" {
		t.Errorf("stored volume = manifest %d, log %q, want manifest %d with one run", latest, files["log.txt"], first.Manifest+1)
	}
}
