// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

func contentSum(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestLatestFilesReturnsOnePageOfTheNewestManifestSortedByPath(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"b.txt": "bb", "a.txt": "a", "dir/c.txt": "ccc", "gone.txt": "g"})
	save(t, s, dir, base, "call-1")
	base, dir = restore(t, s)
	if err := os.Remove(filepath.Join(dir, "gone.txt")); err != nil {
		t.Fatalf("os.Remove: %v", err)
	}
	save(t, s, dir, base, "call-2")
	a := FileInfo{Path: "a.txt", Size: 1, SHA256: contentSum("a")}
	b := FileInfo{Path: "b.txt", Size: 2, SHA256: contentSum("bb")}
	c := FileInfo{Path: "dir/c.txt", Size: 3, SHA256: contentSum("ccc")}
	tests := []struct {
		name          string
		offset, limit int
		want          []FileInfo
	}{
		{"middle page", 1, 1, []FileInfo{b}},
		{"no limit returns every file", 0, 0, []FileInfo{a, b, c}},
		{"limit past the largest page is capped", 0, MaxFilePageSize + 1, []FileInfo{a, b, c}},
		{"negative offset starts at the first file", -1, 1, []FileInfo{a}},
		{"offset past the end", 5, 2, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			page, err := s.LatestFiles(context.Background(), testVolume, tt.offset, tt.limit)

			if err != nil {
				t.Fatalf("LatestFiles(%d, %d): %v", tt.offset, tt.limit, err)
			}
			want := FilePage{Manifest: 2, TotalFiles: 3, TotalBytes: 6, Files: tt.want}
			if diff := cmp.Diff(want, page, cmpopts.EquateEmpty(), cmpopts.IgnoreFields(FileInfo{}, "ModifiedAt")); diff != "" {
				t.Errorf("LatestFiles(%d, %d) (-want +got):\n%s", tt.offset, tt.limit, diff)
			}
		})
	}
}

func TestOpenFileServesOnlyFilesTheNewestManifestRecords(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"a.txt": "alpha", "old.txt": "x"})
	save(t, s, dir, base, "call-1")
	base, dir = restore(t, s)
	if err := os.Remove(filepath.Join(dir, "old.txt")); err != nil {
		t.Fatalf("os.Remove: %v", err)
	}
	save(t, s, dir, base, "call-2")
	const (
		notFound = "not found"
		unsafe   = "unsafe"
	)
	tests := []struct {
		name        string
		path        string
		wantContent string
		wantRefusal string
	}{
		{"recorded file", "a.txt", "alpha", ""},
		{"file a later save removed", "old.txt", "", notFound},
		{"path leaving the volume", "../a.txt", "", unsafe},
		{"path not in clean form", "./a.txt", "", unsafe},
		{"absolute path", "/a.txt", "", unsafe},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			rc, info, err := s.OpenFile(context.Background(), testVolume, tt.path, Limits{})

			_, isUnsafe := errors.AsType[*UnsafePathError](err)
			switch tt.wantRefusal {
			case notFound:
				if !errors.Is(err, ErrFileNotFound) {
					t.Errorf("OpenFile(%q) error = %v, want ErrFileNotFound", tt.path, err)
				}
				return
			case unsafe:
				if !isUnsafe {
					t.Errorf("OpenFile(%q) error = %v, want an UnsafePathError", tt.path, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("OpenFile(%q): %v", tt.path, err)
			}
			t.Cleanup(func() { _ = rc.Close() })
			data, err := io.ReadAll(rc)
			if err != nil {
				t.Fatalf("read %q: %v", tt.path, err)
			}
			if string(data) != tt.wantContent {
				t.Errorf("OpenFile(%q) content = %q, want %q", tt.path, data, tt.wantContent)
			}
			wantInfo := FileInfo{Path: tt.path, Size: int64(len(tt.wantContent)), SHA256: contentSum(tt.wantContent)}
			if diff := cmp.Diff(wantInfo, info, cmpopts.IgnoreFields(FileInfo{}, "ModifiedAt")); diff != "" {
				t.Errorf("OpenFile(%q) info (-want +got):\n%s", tt.path, diff)
			}
		})
	}
}

func TestOpenFileReportsStoredContentThatDoesNotMatchTheManifest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		stored string
	}{
		{"same length, other bytes", "ALPHA"},
		{"longer than recorded", "alpha and more"},
		{"shorter than recorded", "alp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"a.txt": "alpha"})
			save(t, s, dir, base, "call-1")
			if err := objects.Put(context.Background(), blobKey(testPrefix(t), contentSum("alpha")), strings.NewReader(tt.stored)); err != nil {
				t.Fatalf("objects.Put: %v", err)
			}
			rc, _, err := s.OpenFile(context.Background(), testVolume, "a.txt", Limits{})
			if err != nil {
				t.Fatalf("OpenFile: %v", err)
			}
			t.Cleanup(func() { _ = rc.Close() })

			_, err = io.ReadAll(rc)

			if diff := cmp.Diff(&CorruptBlobError{Path: "a.txt"}, err); diff != "" {
				t.Errorf("read of a.txt stored as %q error (-want +got):\n%s", tt.stored, diff)
			}
		})
	}
}

func TestOpenFileWhoseContentIsGoneAnswersByTheNewestManifest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		path         string
		wantNotFound bool
	}{
		{"a later save removed the file", "a.txt", true},
		{"the newest manifest still records the file", "b.txt", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"a.txt": "alpha", "b.txt": "beta"})
			save(t, s, dir, base, "call-1")
			stale, dir := restore(t, s)
			if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
				t.Fatalf("os.Remove: %v", err)
			}
			save(t, s, dir, stale, "call-2")
			prefix := testPrefix(t)
			if err := objects.Delete(context.Background(), blobKey(prefix, stale.Files[tt.path].SHA256)); err != nil {
				t.Fatalf("objects.Delete: %v", err)
			}

			_, _, err := s.openRecorded(context.Background(), prefix, tt.path, stale, Limits{})

			if tt.wantNotFound {
				if !errors.Is(err, ErrFileNotFound) {
					t.Errorf("openRecorded(%q) error = %v, want ErrFileNotFound", tt.path, err)
				}
				return
			}
			if diff := cmp.Diff(&CorruptBlobError{Path: tt.path}, err); diff != "" {
				t.Errorf("openRecorded(%q) error (-want +got):\n%s", tt.path, diff)
			}
		})
	}
}

func TestReadsFromAFailingStoreReportTheStoreUnavailable(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("a path under a regular file reads as missing on Windows, not as a failure")
	}
	notADir := filepath.Join(t.TempDir(), "bucket")
	if err := os.WriteFile(notADir, nil, 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	s := New(objectstore.NewStore(objectstore.NewFilesystemClient(notADir)))

	_, listErr := s.LatestFiles(context.Background(), testVolume, 0, 0)
	_, _, openErr := s.OpenFile(context.Background(), testVolume, "a.txt", Limits{})

	for name, err := range map[string]error{"LatestFiles": listErr, "OpenFile": openErr} {
		if !errors.Is(err, ErrStoreUnavailable) {
			t.Errorf("%s error = %v, want ErrStoreUnavailable", name, err)
		}
	}
}

func TestOpenFileEnforcesTheDownloadSizeCapBeforeReadingTheBlob(t *testing.T) {
	t.Parallel()
	const oneGiB = 1 << 30
	for _, tc := range []struct {
		name            string
		size            int64
		wantTooLarge    bool
		wantCorruptPath string
	}{
		{"at the cap checks for the recorded blob", oneGiB, false, "large.txt"},
		{"above the cap refuses before opening the blob", oneGiB + 1, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			putManifest(t, objects, Manifest{
				Format: 1, Number: 1, TotalBytes: tc.size,
				Files: map[string]FileEntry{"large.txt": {Size: tc.size, SHA256: contentSum("missing")}},
			})

			_, _, err := s.OpenFile(t.Context(), testVolume, "large.txt", Limits{})

			if tooLarge := errors.Is(err, ErrFileTooLarge); tooLarge != tc.wantTooLarge {
				t.Errorf("OpenFile(large.txt) at size %d returned %v, want size-limit error: %t", tc.size, err, tc.wantTooLarge)
			}
			var corruptPath string
			if corrupt, ok := errors.AsType[*CorruptBlobError](err); ok {
				corruptPath = corrupt.Path
			}
			if corruptPath != tc.wantCorruptPath {
				t.Errorf("OpenFile(large.txt) at size %d returned corrupt path %q, want %q", tc.size, corruptPath, tc.wantCorruptPath)
			}
		})
	}
}
