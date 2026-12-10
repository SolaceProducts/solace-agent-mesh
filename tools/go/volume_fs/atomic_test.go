// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	sdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestWritingAFileSetsItsModeAndLeavesNoTempFile(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		tool     string
		seedMode os.FileMode
		want     string
		wantMode os.FileMode
	}{
		{name: "volume_write over an existing file", tool: "volume_write", seedMode: 0o640, want: "new", wantMode: 0o640},
		{name: "volume_write of a new file", tool: "volume_write", want: "new", wantMode: 0o644},
		{name: "volume_edit", tool: "volume_edit", seedMode: 0o640, want: "edited", wantMode: 0o640},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ws := t.TempDir()
			target := filepath.Join(ws, "f.txt")
			if c.seedMode != 0 {
				if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
					t.Fatalf("write %s: %v", target, err)
				}
				if err := os.Chmod(target, c.seedMode); err != nil {
					t.Fatalf("chmod %s: %v", target, err)
				}
			}

			var res *sdk.Result
			switch c.tool {
			case "volume_write":
				res, _ = volumeWrite(t.Context(), volumeWriteParams{Path: "f.txt", Content: "new", Overwrite: true}, newCtx(t, ws))
			case "volume_edit":
				res, _ = volumeEdit(t.Context(), volumeEditParams{Path: "f.txt", OldString: "old", NewString: "edited"}, newCtx(t, ws))
			}

			if res.Status != sdk.StatusSuccess {
				t.Fatalf("%s on f.txt = %s %q, want success", c.tool, res.Status, res.Message)
			}
			if got := mustReadString(t, target); got != c.want {
				t.Errorf("content = %q, want %q", got, c.want)
			}
			info, err := os.Stat(target)
			if err != nil {
				t.Fatalf("stat %s: %v", target, err)
			}
			if info.Mode().Perm() != c.wantMode {
				t.Errorf("mode of f.txt = %v, want %v", info.Mode().Perm(), c.wantMode)
			}
			if names := dirNames(t, ws); !slices.Equal(names, []string{"f.txt"}) {
				t.Errorf("workspace holds %v, want only f.txt", names)
			}
		})
	}
}

func TestVolumeWrite_AFailedReplaceLeavesTheTargetAndRemovesTheTempFile(t *testing.T) {
	t.Parallel()
	ws := t.TempDir()
	mustWrite(t, filepath.Join(ws, "d", "child.txt"), "kept")

	res, _ := volumeWrite(t.Context(), volumeWriteParams{Path: "d", Content: "new", Overwrite: true}, newCtx(t, ws))

	if res.Status != sdk.StatusError || res.ErrorCode != "" {
		t.Fatalf("volume_write over a non-empty directory = %s %q code %q, want a plain error", res.Status, res.Message, res.ErrorCode)
	}
	if got := mustReadString(t, filepath.Join(ws, "d", "child.txt")); got != "kept" {
		t.Errorf("d/child.txt = %q, want %q", got, "kept")
	}
	if names := dirNames(t, ws); !slices.Equal(names, []string{"d"}) {
		t.Errorf("workspace holds %v, want only d", names)
	}
}
