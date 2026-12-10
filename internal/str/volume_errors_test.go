// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
)

func logLineContaining(logs, fragment string) string {
	for line := range strings.Lines(logs) {
		if strings.Contains(line, fragment) {
			return line
		}
	}
	return ""
}

func TestExecute_AVolumeCallOnAnSTRWithoutAStoreWarnsAndDoesNotRunTheTool(t *testing.T) {
	skipOnWindows(t)
	cases := []struct {
		name     string
		bindings []remotetool.VolumeBinding
		wantCode remotetool.ErrorCode
		wantRan  bool
	}{
		{
			name: "two bindings",
			bindings: []remotetool.VolumeBinding{
				{VolumeID: "vol-a", MountPath: "/workspace"},
				{VolumeID: "vol-b", MountPath: "/ref", ReadOnly: true},
			},
			wantCode: remotetool.ErrVolumeError,
		},
		{name: "no bindings", wantCode: remotetool.ErrExecutionError, wantRan: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			marker := filepath.Join(dir, "ran")
			script := writeScript(t, dir, "tool.sh", "touch "+shellSingleQuote(marker))
			var logs bytes.Buffer
			runner := NewSandboxRunner(SandboxConfig{
				Mode: "direct", WorkBaseDir: t.TempDir(), DefaultTimeoutSeconds: 10, MaxConcurrentExecutions: 1,
			}, captureLogger(&logs))
			params := minimalParams()
			params.VolumeBindings = tc.bindings

			_, invokeErr := runner.Execute(t.Context(), params, minimalEntry(script), nil, func(string) {})

			if invokeErr == nil || invokeErr.Code != tc.wantCode {
				t.Fatalf("Execute with %d bindings = %+v, want code %s", len(tc.bindings), invokeErr, tc.wantCode)
			}
			if _, err := os.Stat(marker); (err == nil) != tc.wantRan {
				t.Errorf("Execute with %d bindings: tool ran = %v, want %v", len(tc.bindings), err == nil, tc.wantRan)
			}
			line := logLineContaining(logs.String(), `level=WARN msg="volume call refused: this tool runtime has no volume store configured"`)
			wantWarn := len(tc.bindings) > 0
			if (line != "") != wantWarn {
				t.Fatalf("Execute with %d bindings: refusal WARN = %q, want present %v", len(tc.bindings), line, wantWarn)
			}
			if wantWarn && (invokeErr.Message != noVolumeStoreMessage ||
				!strings.Contains(line, "taskID=task-test") || !strings.Contains(line, "bindings=2")) {
				t.Errorf("Execute with 2 bindings = %q, WARN %q; want %q and a WARN with taskID=task-test bindings=2",
					invokeErr.Message, line, noVolumeStoreMessage)
			}
		})
	}
}

func TestRestoreFailure_AFullDiskGivesTheFixedMessageAndAWarn(t *testing.T) {
	t.Parallel()
	diskFull := fmt.Errorf("restore file: %w", &os.PathError{Op: "write", Path: "/work/volumes/0/notes.txt", Err: syscall.ENOSPC})
	cases := []struct {
		name        string
		err         error
		wantReason  string
		wantMessage string
		wantWarn    bool
	}{
		{
			name:        "disk full",
			err:         diskFull,
			wantReason:  volumeReasonDiskFull,
			wantMessage: remotetool.VolumeDiskFullMessage,
			wantWarn:    true,
		},
		{
			name:        "other local failure",
			err:         errors.New("permission denied"),
			wantReason:  "local_folder",
			wantMessage: "restoring volume vol-1: " + objectVolumeProblem(errors.New("permission denied")),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var logs bytes.Buffer
			params := &remotetool.InvokeParams{TaskID: "task-9"}

			reason, invokeErr := restoreFailure(tc.err, params, "vol-1", captureLogger(&logs))

			if reason != tc.wantReason || invokeErr.Code != remotetool.ErrVolumeError || invokeErr.Message != tc.wantMessage {
				t.Fatalf("restoreFailure(%v) = %q, %+v; want %q, %s %q", tc.err, reason, invokeErr, tc.wantReason, remotetool.ErrVolumeError, tc.wantMessage)
			}
			line := logLineContaining(logs.String(), `level=WARN msg="volume not restored: the tool runtime's disk is full"`)
			if (line != "") != tc.wantWarn {
				t.Fatalf("restoreFailure(%v): disk-full WARN = %q, want present %v", tc.err, line, tc.wantWarn)
			}
			if tc.wantWarn && (!strings.Contains(line, "taskID=task-9") || !strings.Contains(line, "volumeID=vol-1") || strings.Contains(line, "notes.txt")) {
				t.Errorf("restoreFailure(%v): WARN = %q, want taskID=task-9 and volumeID=vol-1 without the file path", tc.err, line)
			}
		})
	}
}

func TestSaveFailure_AFullDiskIsAWarnWithTheFixedReason(t *testing.T) {
	t.Parallel()
	err := fmt.Errorf("stage upload: %w", &os.PathError{Op: "write", Path: "/work/staging/blob", Err: syscall.ENOSPC})

	failure := volumeFailure(err)
	problem := objectVolumeProblem(err)

	if failure != (volumeFailureClass{volumeOutcomeFailed, volumeReasonDiskFull, false}) || problem != remotetool.VolumeDiskFullMessage {
		t.Errorf("volumeFailure, objectVolumeProblem of a disk-full save = %+v, %q; want failed/%s at WARN, %q",
			failure, problem, volumeReasonDiskFull, remotetool.VolumeDiskFullMessage)
	}
}

func TestFinishResult_AToolReportingAFullDiskIsLoggedWithItsVolumesAndNotItsContent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		errorCode string
		message   string
		wantWarn  bool
	}{
		{name: "disk full", errorCode: string(remotetool.ErrVolumeError), message: remotetool.VolumeDiskFullMessage, wantWarn: true},
		{name: "other volume error", errorCode: string(remotetool.ErrVolumeError), message: "draft of the secret plan"},
		{name: "other tool error", errorCode: "INVALID_QUERY", message: remotetool.VolumeDiskFullMessage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			body := fmt.Sprintf(`{"result":{"status":"error","message":%q,"error_code":%q,"text":"draft of the secret plan"}}`, tc.message, tc.errorCode)
			if err := os.WriteFile(filepath.Join(dir, resultFileName), []byte(body), 0o600); err != nil {
				t.Fatalf("write result file in %s: %v", dir, err)
			}
			workDir, err := os.Open(dir)
			if err != nil {
				t.Fatalf("open %s: %v", dir, err)
			}
			t.Cleanup(func() { _ = workDir.Close() })
			var logs bytes.Buffer
			params := &remotetool.InvokeParams{
				TaskID: "task-7",
				VolumeBindings: []remotetool.VolumeBinding{
					{VolumeID: "vol-a", MountPath: "/workspace"},
					{VolumeID: "vol-b", MountPath: "/ref"},
				},
			}
			call := toolCall{params: params, entry: minimalEntry("volume_write"), log: captureLogger(&logs), workDir: workDir}

			result, invokeErr := newDirectRunner(t).finishResult(t.Context(), call, 1)

			if invokeErr != nil || result.ToolResult["error_code"] != tc.errorCode {
				t.Fatalf("finishResult = %+v, %+v, want the tool's result with error_code %s", result, invokeErr, tc.errorCode)
			}
			line := logLineContaining(logs.String(), `level=WARN msg="tool reported the tool runtime's disk is full"`)
			if (line != "") != tc.wantWarn {
				t.Fatalf("finishResult: disk-full WARN = %q, want present %v", line, tc.wantWarn)
			}
			if tc.wantWarn && (!strings.Contains(line, "taskID=task-7") || !strings.Contains(line, `volumeIDs="[vol-a vol-b]"`)) {
				t.Errorf("finishResult: disk-full WARN = %q, want taskID=task-7 and volumeIDs=[vol-a vol-b]", line)
			}
			if strings.Contains(logs.String(), "secret plan") {
				t.Errorf("finishResult logs carry the tool's output: %s", logs.String())
			}
		})
	}
}

func TestManifestLoad_AnIsolatedSTRDoesNotAdvertiseAToolThatNeedsAVolume(t *testing.T) {
	skipOnWindows(t)
	cases := []struct {
		name       string
		isolated   bool
		wantServed []string
		wantWarns  int
	}{
		{name: "isolated STR", isolated: true, wantServed: []string{"plain"}, wantWarns: 1},
		{name: "sandboxed STR", wantServed: []string{"files", "plain"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			exe := filepath.Join(dir, "stub")
			writeEffectStub(t, exe, map[string]string{"files": "", "plain": ""})
			manifestYAML := "version: 1\ntools:\n" +
				"  files:\n    executable: " + exe + "\n    volume_params:\n" +
				"      - name: workspace\n        mode: readwrite\n        mount_path: /workspace\n" +
				"  plain:\n    executable: " + exe + "\n"
			manifestPath := filepath.Join(dir, "manifest.yaml")
			if err := os.WriteFile(manifestPath, []byte(manifestYAML), 0o600); err != nil {
				t.Fatalf("write %s: %v", manifestPath, err)
			}
			runner := newTestRunner(t)
			if tc.isolated {
				runner.isolated = newFakeBackend(t, &fakeKube{})
			}
			var logs bytes.Buffer
			m := NewManifest(manifestPath, captureLogger(&logs))
			m.SetRunner(runner)
			if err := m.Load(t.Context()); err != nil {
				t.Fatalf("Load: %v", err)
			}

			assertServed := func(when string) {
				t.Helper()
				var served []string
				for name := range m.ToolNames() {
					served = append(served, name)
				}
				slices.Sort(served)
				if !slices.Equal(served, tc.wantServed) {
					t.Errorf("%s: advertised tools = %v, want %v", when, served, tc.wantServed)
				}
			}
			assertServed("after load")
			warns := strings.Count(logs.String(), `level=WARN msg="tool not advertised: it declares volume_params, but isolated pods cannot mount volumes" tool=files`)
			if warns != tc.wantWarns {
				t.Errorf("not-advertised WARNs naming files after load = %d, want %d; logs:\n%s", warns, tc.wantWarns, logs.String())
			}

			refresh, err := m.RefreshToolSchema("files")
			if err != nil || refresh.Recovered {
				t.Fatalf("RefreshToolSchema(files) = %+v, %v, want no recovery", refresh, err)
			}
			assertServed("after a schema refresh")
		})
	}
}
