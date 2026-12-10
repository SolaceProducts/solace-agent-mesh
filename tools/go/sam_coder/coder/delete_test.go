// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package coder

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func TestDeleteRemovesAProbeTheTaskCreatedAndLeavesItOutOfTheDiff(t *testing.T) {
	for _, noExec := range []bool{true, false} {
		t.Run(map[bool]string{true: "in-memory baseline", false: "git baseline"}[noExec], func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "a.go"), "package a\n")
			m := &scriptedModel{replies: []sdk.ChatResult{
				toolTurn(call("1", "write", map[string]any{"path": "pkg/probe_test.go", "content": "package pkg\n"})),
				toolTurn(call("2", "edit", map[string]any{"path": "pkg/probe_test.go", "old_string": "package pkg", "new_string": "package pkg_test"})),
				toolTurn(call("3", "edit", map[string]any{"path": "a.go", "old_string": "package a", "new_string": "package b"})),
				toolTurn(call("4", "delete", map[string]any{"path": "pkg/probe_test.go"})),
				{Content: "done", FinishReason: "stop"},
			}}

			out, err := Run(context.Background(), Options{Dir: dir, Task: "x", NoExec: noExec, Chat: m.chat})
			if err != nil {
				t.Fatalf("Run with a probe written, edited and deleted: %v", err)
			}

			if got := toolResults(m.calls[4])["4"]; got != "deleted pkg/probe_test.go" {
				t.Errorf("delete returned %q", got)
			}
			if _, err := os.Stat(filepath.Join(dir, "pkg", "probe_test.go")); !os.IsNotExist(err) {
				t.Errorf("probe still on disk: %v", err)
			}
			if !slices.Equal(out.Changes.Files, []string{"M a.go"}) || strings.Contains(out.Changes.Diff, "probe") {
				t.Errorf("changes = %+v", out.Changes)
			}
		})
	}
}

func TestDeleteReachesAProbeAnEarlierCallOnTheSameVolumeCreated(t *testing.T) {
	dir := t.TempDir()
	first := &scriptedModel{replies: []sdk.ChatResult{
		toolTurn(call("1", "write", map[string]any{"path": "probe.txt", "content": "x\n"})),
		{Content: "wrote a probe", FinishReason: "stop"},
	}}
	out1, err := Run(context.Background(), Options{Dir: dir, Task: "x", NoExec: true, Chat: first.chat})
	if err != nil {
		t.Fatalf("first Run writing probe.txt: %v", err)
	}
	second := &scriptedModel{replies: []sdk.ChatResult{
		toolTurn(call("2", "delete", map[string]any{"path": "probe.txt"})),
		{Content: "removed it", FinishReason: "stop"},
	}}

	out2, err := Run(context.Background(), Options{Dir: dir, Task: "go on", History: out1.History, NoExec: true, Chat: second.chat})
	if err != nil {
		t.Fatalf("continuation Run deleting probe.txt: %v", err)
	}

	if got := toolResults(second.calls[1])["2"]; got != "deleted probe.txt" {
		t.Errorf("delete returned %q", got)
	}
	if len(out2.Changes.Files) != 0 {
		t.Errorf("changes = %+v", out2.Changes)
	}
}

func TestDeleteRefusesWhatTheTaskDidNotCreate(t *testing.T) {
	cases := []struct {
		name     string
		write    string
		del      string
		absolute bool
		kept     string
		wantErr  string
	}{
		{name: "a file that existed at the start", del: "a.go", kept: "ws/a.go", wantErr: "error: a.go existed before this task started"},
		{name: "a pre-existing file overwritten with write", write: "a.go", del: "a.go", kept: "ws/a.go", wantErr: "error: a.go existed before this task started"},
		{name: "a forged created list naming a pre-existing file", write: stateDirName + "/" + createdFileName, del: "a.go", kept: "ws/a.go", wantErr: "error: a.go existed before this task started"},
		{name: "a list forged through a path with a line break", write: "x\na.go", del: "a.go", kept: "ws/a.go", wantErr: "error: a.go existed before this task started"},
		{name: "a list forged through a case variant of the state directory", write: strings.ToUpper(stateDirName) + "/" + createdFileName, del: "a.go", kept: "ws/a.go", wantErr: "error: a.go existed before this task started"},
		{name: "a relative path outside the checkout", del: "../outside.txt", kept: "outside.txt", wantErr: "is outside the workspace"},
		{name: "an absolute path outside the checkout", del: "outside.txt", absolute: true, kept: "outside.txt", wantErr: "is outside the workspace"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatalf("resolving the temp dir: %v", err)
			}
			root := filepath.Join(parent, "ws")
			writeFile(t, filepath.Join(root, "a.go"), "package a\n")
			writeFile(t, filepath.Join(parent, "outside.txt"), "keep\n")
			ws := &workspace{root: root}
			if tc.write != "" {
				ws.dispatch(context.Background(), call("0", "write", map[string]any{"path": tc.write, "content": "a.go\n"}))
			}
			del := tc.del
			if tc.absolute {
				del = filepath.Join(parent, del)
			}

			got := ws.dispatch(context.Background(), call("1", "delete", map[string]any{"path": del}))

			if !strings.Contains(got, tc.wantErr) {
				t.Errorf("delete %s returned %q, want %q", del, got, tc.wantErr)
			}
			if _, err := os.Stat(filepath.Join(parent, tc.kept)); err != nil {
				t.Errorf("%s was removed: %v", tc.kept, err)
			}
		})
	}
}

func TestWriteRefusesTheCodersStateUnderEveryCaseVariantOfItsName(t *testing.T) {
	for _, dir := range []string{stateDirName, strings.ToUpper(stateDirName), strings.Replace(stateDirName, "s", "\u017f", 1)} {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatalf("resolving the temp dir: %v", err)
		}
		ws := &workspace{root: root}
		path := dir + "/" + createdFileName
		got := ws.dispatch(context.Background(), call("0", "write", map[string]any{"path": path, "content": "a.go\n"}))
		if !strings.Contains(got, "is the coder's own state") {
			t.Errorf("write %q returned %q, want it refused as the coder's own state", path, got)
		}
	}
}

func TestDeleteRefusesADirectoryTheStateDirectoryAndALinkLeadingOutsideTheCheckout(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatalf("resolving the temp dir: %v", err)
	}
	root := filepath.Join(parent, "ws")
	writeFile(t, filepath.Join(root, "sub", "keep.txt"), "keep\n")
	writeFile(t, filepath.Join(parent, "target.txt"), "keep\n")
	if err := os.Symlink(filepath.Join(parent, "target.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("linking: %v", err)
	}
	ws := &workspace{root: root}
	if err := ws.recordCreated(filepath.Join(root, "link.txt")); err != nil {
		t.Fatalf("recording the link as created: %v", err)
	}
	for _, tc := range []struct{ del, wantErr string }{
		{"sub", "is a directory"},
		{stateDirName + "/" + planFileName, "is the coder's own state"},
		{"link.txt", "resolves outside the workspace through a symlink"},
	} {
		if got := ws.dispatch(context.Background(), call("1", "delete", map[string]any{"path": tc.del})); !strings.Contains(got, tc.wantErr) {
			t.Errorf("delete %s returned %q, want %q", tc.del, got, tc.wantErr)
		}
	}
	for _, kept := range []string{"ws/sub/keep.txt", "target.txt"} {
		if _, err := os.Stat(filepath.Join(parent, kept)); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(root, "link.txt")); err != nil {
		t.Errorf("link.txt was removed: %v", err)
	}
}
