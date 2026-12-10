// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

func TestOpenArtifactEntry_Windows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		link    bool
		wantErr error
	}{
		{name: "regular file"},
		{name: "symbolic link", link: true, wantErr: errOutputArtifactNotRegular},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			workDir := t.TempDir()
			output := filepath.Join(workDir, "output")
			if err := os.Mkdir(output, 0o700); err != nil {
				t.Fatal(err)
			}
			const name = "artifact.txt"
			if tc.link {
				target := filepath.Join(workDir, "target.txt")
				if err := os.WriteFile(target, []byte("fixture"), 0o600); err != nil {
					t.Fatal(err)
				}
				err := os.Symlink(target, filepath.Join(output, name))
				if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
					t.Skip("creating symlinks requires a Windows privilege unavailable on this runner")
				}
				if err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(filepath.Join(output, name), []byte("fixture"), 0o600); err != nil {
				t.Fatal(err)
			}
			dir, err := os.Open(output)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = dir.Close() }()

			file, err := openArtifactEntry(dir, name, false)
			if file != nil {
				defer func() { _ = file.Close() }()
			}
			if !errors.Is(err, tc.wantErr) || (file != nil) != (tc.wantErr == nil) {
				t.Errorf("openArtifactEntry(%q, false) = %v, %v, want error %v and a file only on success", name, file, err, tc.wantErr)
			}
		})
	}
}
