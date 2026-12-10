// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build unix

package str

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
)

const stderrMarker = "customer-stderr-marker"

func failingSchemaProbe(t *testing.T) error {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "tool.sh")
	script := "#!/bin/sh\necho " + stderrMarker + " >&2\nexit 1\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := probeSchema(nil, exe, dir, "", nil, "--schema")
	if err == nil {
		t.Fatal("probeSchema succeeded on a failing tool")
	}
	return err
}

func TestProbeSchemaFailureKeepsStderrOutOfLogs(t *testing.T) {
	err := failingSchemaProbe(t)
	if !strings.Contains(err.Error(), stderrMarker) {
		t.Fatalf("the error lost the stderr the owner-facing discovery error needs: %q", err.Error())
	}
	for _, format := range []string{"json", "text"} {
		var buf bytes.Buffer
		log := slog.New(logging.NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, format))
		log.Warn("custom tool", failureLogAttrs(false, err)...)
		log.Warn("raw attr", "error", err)
		if strings.Contains(buf.String(), stderrMarker) {
			t.Fatalf("%s: customer stderr reached the log: %s", format, buf.String())
		}
	}
}

func TestProbeSchemaFailureForOurToolLogsText(t *testing.T) {
	err := failingSchemaProbe(t)
	var buf bytes.Buffer
	slog.New(logging.NewHandler(&buf, nil, "json")).Warn("builtin tool", failureLogAttrs(true, err)...)
	if !strings.Contains(buf.String(), stderrMarker) {
		t.Fatalf("our own tool's stderr was masked: %s", buf.String())
	}
}

func TestLogCustomToolOutputSwitch(t *testing.T) {
	err := failingSchemaProbe(t)
	custom := &ManifestEntry{ToolName: "t", Origin: ToolOriginCustom}
	t.Cleanup(func() { SetLogCustomToolOutput(false) })
	for _, on := range []bool{false, true} {
		SetLogCustomToolOutput(on)
		var buf bytes.Buffer
		log := slog.New(logging.NewHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}, "json"))
		log.Warn("custom tool", failureLogAttrs(custom.logsInFull(), err)...)
		log.Warn("raw attr", "error", err)
		if got := strings.Count(buf.String(), stderrMarker); (got > 0) != on {
			t.Fatalf("switch %v: stderr appeared %d times: %s", on, got, buf.String())
		}
	}
}

func TestCallFailureLevel(t *testing.T) {
	t.Cleanup(func() { SetLogCustomToolOutput(false) })
	ours := &ManifestEntry{IsBuiltin: true}
	custom := &ManifestEntry{Origin: ToolOriginCustom}
	cases := []struct {
		name     string
		entry    *ManifestEntry
		code     remotetool.ErrorCode
		switchOn bool
		canceled bool
		want     slog.Level
	}{
		{"ours", ours, remotetool.ErrSandboxFailed, false, false, slog.LevelWarn},
		{"ours, caller's fault", ours, remotetool.ErrArtifactNotFound, false, false, slog.LevelInfo},
		{"custom", custom, remotetool.ErrToolExitNonzero, false, false, slog.LevelDebug},
		{"custom, caller's fault", custom, remotetool.ErrInvalidRequest, false, false, slog.LevelDebug},
		{"custom with switch", custom, remotetool.ErrToolExitNonzero, true, false, slog.LevelWarn},
		{"canceled", ours, remotetool.ErrSandboxFailed, false, true, slog.LevelInfo},
	}
	for _, tc := range cases {
		SetLogCustomToolOutput(tc.switchOn)
		if got := callFailureLevel(tc.entry, tc.code, tc.canceled); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestUnservableReasonAttrs(t *testing.T) {
	if got := unservableReasonAttrs(true, "reason", "boom"); len(got) != 2 || got[0] != "reason" || got[1] != "boom" {
		t.Fatalf("ours: got %v", got)
	}
	if got := unservableReasonAttrs(false, "reason", "boom"); len(got) != 2 || got[0] != "reasonLen" || got[1] != 4 {
		t.Fatalf("custom: got %v", got)
	}
}
