// Copyright Solace Corporation
//
// Use of this software is governed by the Apache License, Version 2.0
// (Apache-2.0) included in the LICENSE-APACHE file.

package samtoolsdk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func writeRunnerArgs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "runner_args.json")
	data, err := json.Marshal(runnerArgs{
		ToolName:   "noop",
		Args:       map[string]any{},
		ToolConfig: map[string]any{"github_token": "secret"},
		ResultFile: filepath.Join(dir, "result.json"),
	})
	if err != nil {
		t.Fatalf("json.Marshal(runnerArgs): %v", err)
	}
	if err := os.WriteFile(argsFile, data, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%s): %v", argsFile, err)
	}
	return argsFile
}

func noopTool() *ToolDef {
	type emptyParams struct{}
	return NewTool("noop", "Does nothing", func(_ context.Context, _ emptyParams, _ *ToolContext) (*Result, error) {
		return OK("done"), nil
	})
}

func TestExecute_RemovesRunnerArgsWhenTheSTRLaunchedTheTool(t *testing.T) {
	t.Setenv(RunnerArgsEphemeralEnv, "1")
	argsFile := writeRunnerArgs(t)

	if err := execute([]*ToolDef{noopTool()}, argsFile); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(argsFile); !os.IsNotExist(err) {
		t.Fatalf("runner_args.json still exists after the tool read it (stat err %v)", err)
	}
}

func TestExecute_KeepsRunnerArgsWhenRunByHand(t *testing.T) {
	t.Setenv(RunnerArgsEphemeralEnv, "")
	argsFile := writeRunnerArgs(t)

	if err := execute([]*ToolDef{noopTool()}, argsFile); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if _, err := os.Stat(argsFile); err != nil {
		t.Fatalf("runner_args.json was removed outside the STR: %v", err)
	}
}

func TestExecute_DoesNotRunTheToolWhenRunnerArgsCannotBeDeleted(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory the test user cannot delete from")
	}
	t.Setenv(RunnerArgsEphemeralEnv, "1")
	argsDir := t.TempDir()
	resultFile := filepath.Join(t.TempDir(), "result.json")
	argsFile := filepath.Join(argsDir, "runner_args.json")
	data, err := json.Marshal(runnerArgs{ToolName: "noop", Args: map[string]any{}, ResultFile: resultFile})
	if err != nil {
		t.Fatalf("json.Marshal(runnerArgs): %v", err)
	}
	if err = os.WriteFile(argsFile, data, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%s): %v", argsFile, err)
	}
	if err = os.Chmod(argsDir, 0o500); err != nil {
		t.Fatalf("os.Chmod(%s, 0o500): %v", argsDir, err)
	}
	t.Cleanup(func() { _ = os.Chmod(argsDir, 0o700) })
	type emptyParams struct{}
	ran := false
	tool := NewTool("noop", "Records that it ran", func(_ context.Context, _ emptyParams, _ *ToolContext) (*Result, error) {
		ran = true
		return OK("done"), nil
	})

	if err = execute([]*ToolDef{tool}, argsFile); err != nil {
		t.Fatalf("execute: %v", err)
	}

	if ran {
		t.Error("execute ran the handler although runner_args.json could not be deleted")
	}
	raw, err := os.ReadFile(resultFile)
	if err != nil {
		t.Fatalf("os.ReadFile(result.json): %v", err)
	}
	var result resultJSON
	if err = json.Unmarshal(raw, &result); err != nil {
		t.Fatalf("json.Unmarshal(result.json): %v", err)
	}
	if !strings.Contains(result.Error, "could not delete "+argsFile) {
		t.Errorf("execute result.json error = %q, want it to name %s as not deleted", result.Error, argsFile)
	}
}
