// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build unix

package str

import (
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"golang.org/x/sys/unix"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	memstore "github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
)

func TestOutputArtifactRefusals(t *testing.T) {
	t.Parallel()
	const regularName = "ok.txt"
	const refusedName = "refused.txt"
	const invalidTypeMessage = "\"refused.txt\" (symbolic links and special files are refused)"
	for _, tc := range []struct {
		name        string
		wantMessage string
		wantUpload  bool
	}{
		{name: "internal link", wantMessage: invalidTypeMessage, wantUpload: true},
		{name: "external link", wantMessage: invalidTypeMessage, wantUpload: true},
		{name: "fifo", wantMessage: invalidTypeMessage, wantUpload: true},
		{name: "socket", wantMessage: invalidTypeMessage, wantUpload: true},
		{name: "output directory link", wantMessage: "\"output\" (could not open the output directory without following symbolic links)"},
		{name: "output is a file", wantMessage: "\"output\" (could not open the output directory)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workDirPath := t.TempDir()
			workDir, openErr := os.Open(workDirPath)
			if openErr != nil {
				t.Fatal(openErr)
			}
			defer func() { _ = workDir.Close() }()
			output := filepath.Join(workDirPath, "output")
			if err := os.Mkdir(output, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(output, regularName), []byte("ok"), 0o600); err != nil {
				t.Fatal(err)
			}
			outside := t.TempDir()
			outsideFile := filepath.Join(outside, refusedName)
			if err := os.WriteFile(outsideFile, []byte("outside fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			refusedPath := filepath.Join(output, refusedName)
			var fixtureErr error
			switch tc.name {
			case "internal link":
				fixtureErr = os.Symlink(regularName, refusedPath)
			case "external link":
				fixtureErr = os.Symlink(outsideFile, refusedPath)
			case "fifo":
				fixtureErr = unix.Mkfifo(refusedPath, 0o600)
			case "socket":
				socketDir := shortSocketTempDir(t)
				shortOutput := filepath.Join(socketDir, "o")
				if err := os.Symlink(output, shortOutput); err != nil {
					t.Fatal(err)
				}
				socketPath := filepath.Join(shortOutput, refusedName)
				socket, listenErr := net.ListenUnix("unix", &net.UnixAddr{Name: socketPath, Net: "unix"})
				if listenErr != nil {
					t.Fatal(listenErr)
				}
				t.Cleanup(func() { _ = socket.Close() })
			case "output directory link":
				if err := os.RemoveAll(output); err != nil {
					t.Fatal(err)
				}
				fixtureErr = os.Symlink(outside, output)
			case "output is a file":
				if err := os.RemoveAll(output); err != nil {
					t.Fatalf("RemoveAll(%q) error = %v", output, err)
				}
				fixtureErr = os.WriteFile(output, []byte("not a directory"), 0o600)
			}
			if fixtureErr != nil {
				t.Fatalf("create %q fixture: %v", tc.name, fixtureErr)
			}

			resultFile := filepath.Join(workDirPath, "result.json")
			if err := os.WriteFile(resultFile, []byte(`{"result":{"status":"success","message":"Tool finished."}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			store := memstore.New()
			logger := slog.New(slog.DiscardHandler)
			runner := &SandboxRunner{logger: logger}
			call := toolCall{
				params:      &remotetool.InvokeParams{AppName: "app", UserID: "user", SessionID: "session"},
				entry:       &ManifestEntry{ToolName: "test"},
				artifactSvc: &artifact.ScopedService{Inner: store},
				log:         logger,
				workDir:     workDir,
			}
			got, invokeErr := runner.finishResult(t.Context(), call, 1)
			if invokeErr != nil {
				t.Fatalf("finishResult(%q) error = %v, want nil", tc.name, invokeErr)
			}
			var wantCreated []remotetool.CreatedArtifact
			if tc.wantUpload {
				wantCreated = []remotetool.CreatedArtifact{{Filename: regularName, MIMEType: "text/plain", SizeBytes: 2}}
			}
			if diff := cmp.Diff(wantCreated, got.CreatedArtifacts); diff != "" {
				t.Errorf("finishResult(%q) artifacts mismatch (-want +got):\n%s", tc.name, diff)
			}
			message, _ := got.ToolResult["message"].(string)
			wantMessage := "Tool finished. Did not save artifact(s): " + tc.wantMessage
			if status := got.ToolResult["status"]; status != "partial" || message != wantMessage {
				t.Errorf("finishResult(%q) status and message = %v, %q, want partial with %q", tc.name, status, message, wantMessage)
			}
			loc := call.artifactSvc.Resolve("app", "user", "session", refusedName)
			if data, _, err := store.Load(t.Context(), loc, nil); data != nil || err != nil {
				t.Errorf("Load(%q) = %q, %v, want nil data and nil error", refusedName, data, err)
			}
			if tc.wantUpload {
				loc.Filename = regularName
				if data, mime, err := store.Load(t.Context(), loc, nil); string(data) != "ok" || mime != "text/plain" || err != nil {
					t.Errorf("Load(%q) = %q, %q, %v, want %q, %q, nil", regularName, data, mime, err, "ok", "text/plain")
				}
			}
		})
	}
}

func TestFinishResultRefusesUnsafeResultFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		wantMessage string
	}{
		{name: "fifo", wantMessage: "reading result.json: result.json is not a regular file"},
		{name: "symbolic link", wantMessage: "reading result.json: too many levels of symbolic links"},
		{name: "oversized", wantMessage: "reading result.json: result.json is larger than 64 MiB"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workDirPath := t.TempDir()
			resultFile := filepath.Join(workDirPath, "result.json")
			outsideFile := filepath.Join(t.TempDir(), "host.json")
			if err := os.WriteFile(outsideFile, []byte(`{"error":"outside fixture"}`), 0o600); err != nil {
				t.Fatalf("WriteFile(%q) error = %v", outsideFile, err)
			}
			var fixtureErr error
			switch tc.name {
			case "fifo":
				fixtureErr = unix.Mkfifo(resultFile, 0o600)
			case "symbolic link":
				fixtureErr = os.Symlink(outsideFile, resultFile)
			case "oversized":
				if err := os.WriteFile(resultFile, []byte(`{"result":{}}`), 0o600); err != nil {
					t.Fatalf("WriteFile(%q) error = %v", resultFile, err)
				}
				fixtureErr = os.Truncate(resultFile, maxResultFileBytes+1)
			}
			if fixtureErr != nil {
				t.Fatalf("create %q result.json fixture: %v", tc.name, fixtureErr)
			}
			workDir, err := os.Open(workDirPath)
			if err != nil {
				t.Fatalf("Open(%q) error = %v", workDirPath, err)
			}
			defer func() { _ = workDir.Close() }()
			logger := slog.New(slog.DiscardHandler)
			runner := &SandboxRunner{logger: logger}
			call := toolCall{
				params:  &remotetool.InvokeParams{AppName: "app", UserID: "user", SessionID: "session"},
				entry:   &ManifestEntry{ToolName: "test"},
				log:     logger,
				workDir: workDir,
			}
			got, invokeErr := runner.finishResult(t.Context(), call, 1)
			if got != nil || invokeErr == nil || invokeErr.Code != remotetool.ErrExecutionError || invokeErr.Message != tc.wantMessage {
				t.Errorf("finishResult(%q) = %v, %+v, want nil and %s %q", tc.name, got, invokeErr, remotetool.ErrExecutionError, tc.wantMessage)
			}
		})
	}
}

func TestReadOutputArtifactRechecksOpenedEntry(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		replacement string
		wantErr     error
		wantReason  string
	}{
		{replacement: "symbolic link", wantErr: unix.ELOOP, wantReason: "could not read a regular file without following symbolic links"},
		{replacement: "fifo", wantErr: errOutputArtifactNotRegular, wantReason: "symbolic links and special files are refused"},
		{replacement: "directory", wantErr: errOutputArtifactNotRegular, wantReason: "symbolic links and special files are refused"},
		{replacement: "removed", wantErr: unix.ENOENT, wantReason: "could not read the file"},
	} {
		t.Run(tc.replacement, func(t *testing.T) {
			t.Parallel()
			path := t.TempDir()
			file := filepath.Join(path, "artifact")
			if err := os.WriteFile(file, []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			dir, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dir.Close() }()
			entries, err := dir.ReadDir(-1)
			if err != nil || len(entries) != 1 {
				t.Fatalf("ReadDir(-1) = %v, %v, want one entry", entries, err)
			}
			if renameErr := os.Rename(file, filepath.Join(path, "target")); renameErr != nil {
				t.Fatal(renameErr)
			}
			switch tc.replacement {
			case "symbolic link":
				err = os.Symlink("target", file)
			case "fifo":
				err = unix.Mkfifo(file, 0o600)
			case "directory":
				err = os.Mkdir(file, 0o700)
			}
			if err != nil {
				t.Fatal(err)
			}
			data, err := readOutputArtifact(dir, entries[0])
			if data != nil || !errors.Is(err, tc.wantErr) {
				t.Errorf("readOutputArtifact(%q) = %q, %v, want nil data and %v", tc.replacement, data, err, tc.wantErr)
			}
			if reason := outputArtifactReadReason(err); reason != tc.wantReason {
				t.Errorf("outputArtifactReadReason(%v) = %q, want %q", err, reason, tc.wantReason)
			}
		})
	}
}
