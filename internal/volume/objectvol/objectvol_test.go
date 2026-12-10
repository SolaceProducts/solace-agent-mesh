// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

var testVolume = Volume{Owner: "user-1", ID: "vol-1", Generation: "gen-1"}

func testPrefix(t *testing.T) string {
	t.Helper()
	prefix, err := testVolume.prefix()
	if err != nil {
		t.Fatalf("testVolume.prefix(): %v", err)
	}
	return prefix
}

func newTestStore(t *testing.T) (*Store, *objectstore.Store) {
	t.Helper()
	objects := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	return New(objects), objects
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("os.MkdirAll: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("os.WriteFile: %v", err)
		}
	}
}

func readFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		got[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatalf("filepath.WalkDir %s: %v", dir, err)
	}
	return got
}

func restore(t *testing.T, s *Store) (Manifest, string) {
	t.Helper()
	dir := t.TempDir()
	m, err := s.Restore(context.Background(), testVolume, dir, Limits{})
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	return m, dir
}

func save(t *testing.T, s *Store, dir string, base Manifest, writerKey string) SaveResult {
	t.Helper()
	res, err := s.Save(context.Background(), testVolume, dir, base, SaveOptions{WriterKey: writerKey})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	return res
}

func manifestCount(t *testing.T, objects *objectstore.Store) int {
	t.Helper()
	numbers, err := New(objects).manifestNumbers(context.Background(), testPrefix(t))
	if err != nil {
		t.Fatalf("manifestNumbers: %v", err)
	}
	return len(numbers)
}

func TestSaveThenRestoreReproducesTheFolder(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	base, dir := restore(t, s)
	want := map[string]string{"a.txt": "alpha", "nested/deep/b.csv": "1,2", "same.txt": "alpha"}
	writeFiles(t, dir, want)
	if err := os.Chmod(filepath.Join(dir, "a.txt"), 0o700); err != nil {
		t.Fatalf("os.Chmod: %v", err)
	}

	res := save(t, s, dir, base, "call-1")

	if diff := cmp.Diff(SaveResult{Manifest: 1, Status: SaveStatusSaved, TotalBytes: 13, Changed: 3, Uploaded: 2}, res); diff != "" {
		t.Errorf("save result (-want +got):\n%s", diff)
	}
	m, restored := restore(t, s)
	if m.Number != 1 {
		t.Errorf("restored manifest = %d, want 1", m.Number)
	}
	if diff := cmp.Diff(want, readFiles(t, restored)); diff != "" {
		t.Errorf("restored files (-want +got):\n%s", diff)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(restored, "a.txt"))
		if err != nil {
			t.Fatalf("os.Stat: %v", err)
		}
		if info.Mode().Perm()&0o100 == 0 {
			t.Errorf("a.txt mode = %v, want the executable bit kept", info.Mode().Perm())
		}
	}
}

func TestSaveUploadsOnlyChangedFilesAndRecordsDeletes(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"keep.txt": "k", "edit.txt": "v1", "drop.txt": "d"})
	save(t, s, dir, base, "call-1")

	base, dir = restore(t, s)
	unchanged := save(t, s, dir, base, "call-2")
	writeFiles(t, dir, map[string]string{"edit.txt": "v2"})
	if err := os.Remove(filepath.Join(dir, "drop.txt")); err != nil {
		t.Fatalf("os.Remove: %v", err)
	}
	changed := save(t, s, dir, base, "call-3")

	if diff := cmp.Diff(SaveResult{Manifest: 1, Status: SaveStatusUnchanged, TotalBytes: 4}, unchanged); diff != "" {
		t.Errorf("unchanged save (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(SaveResult{Manifest: 2, Status: SaveStatusSaved, TotalBytes: 3, Changed: 2, Uploaded: 1}, changed); diff != "" {
		t.Errorf("changed save (-want +got):\n%s", diff)
	}
	if got := manifestCount(t, objects); got != 2 {
		t.Errorf("manifests = %d, want 2", got)
	}
	_, restored := restore(t, s)
	if diff := cmp.Diff(map[string]string{"keep.txt": "k", "edit.txt": "v2"}, readFiles(t, restored)); diff != "" {
		t.Errorf("restored files (-want +got):\n%s", diff)
	}
}

func TestSaveRecordsTheSaveTimeOfChangedFilesAndIgnoresAnMtimeOnlyChange(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	prefix := testPrefix(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"a.txt": "a", "b.txt": "b"})
	setMtime := func(t *testing.T, dir, name string, at time.Time) {
		t.Helper()
		if err := os.Chtimes(filepath.Join(dir, name), at, at); err != nil {
			t.Fatalf("os.Chtimes(%s): %v", name, err)
		}
	}
	setMtime(t, dir, "a.txt", time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC))
	save(t, s, dir, base, "call-1")
	first, err := s.readManifest(context.Background(), prefix, 1)
	if err != nil {
		t.Fatalf("readManifest(1): %v", err)
	}

	base, dir = restore(t, s)
	setMtime(t, dir, "a.txt", time.Date(2002, 1, 1, 0, 0, 0, 0, time.UTC))
	touched := save(t, s, dir, base, "call-2")
	writeFiles(t, dir, map[string]string{"b.txt": "b2"})
	save(t, s, dir, base, "call-3")
	second, err := s.readManifest(context.Background(), prefix, 2)
	if err != nil {
		t.Fatalf("readManifest(2): %v", err)
	}

	if touched.Status != SaveStatusUnchanged {
		t.Errorf("save after only an mtime change = %+v, want status unchanged", touched)
	}
	got := map[string]time.Time{}
	for name, m := range map[string]Manifest{"first": first, "second": second} {
		for p, entry := range m.Files {
			got[name+" "+p] = entry.ModifiedAt
		}
	}
	want := map[string]time.Time{
		"first a.txt": first.CreatedAt, "first b.txt": first.CreatedAt,
		"second a.txt": first.CreatedAt, "second b.txt": second.CreatedAt,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("recorded modified times (-want +got):\n%s", diff)
	}
}

func TestParallelSavesMergeByPath(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		first, second map[string]string
		secondDeletes string
		wantConflict  []string
		wantFiles     map[string]string
	}{
		{
			name:      "different files merge",
			first:     map[string]string{"a.txt": "from first"},
			second:    map[string]string{"b.txt": "from second"},
			wantFiles: map[string]string{"shared.txt": "base", "a.txt": "from first", "b.txt": "from second"},
		},
		{
			name:         "same file with different content conflicts",
			first:        map[string]string{"shared.txt": "first"},
			second:       map[string]string{"shared.txt": "second", "b.txt": "b"},
			wantConflict: []string{"shared.txt"},
			wantFiles:    map[string]string{"shared.txt": "first"},
		},
		{
			name:      "same file with the same content merges",
			first:     map[string]string{"shared.txt": "agreed"},
			second:    map[string]string{"shared.txt": "agreed"},
			wantFiles: map[string]string{"shared.txt": "agreed"},
		},
		{
			name:          "delete against an edit conflicts",
			first:         map[string]string{"shared.txt": "edited"},
			secondDeletes: "shared.txt",
			wantConflict:  []string{"shared.txt"},
			wantFiles:     map[string]string{"shared.txt": "edited"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"shared.txt": "base"})
			save(t, s, dir, base, "seed")

			firstBase, firstDir := restore(t, s)
			secondBase, secondDir := restore(t, s)
			writeFiles(t, firstDir, tt.first)
			writeFiles(t, secondDir, tt.second)
			if tt.secondDeletes != "" {
				if err := os.Remove(filepath.Join(secondDir, tt.secondDeletes)); err != nil {
					t.Fatalf("os.Remove: %v", err)
				}
			}
			save(t, s, firstDir, firstBase, "first")
			_, err := s.Save(context.Background(), testVolume, secondDir, secondBase, SaveOptions{WriterKey: "second"})

			var gotConflict []string
			if conflict, ok := errors.AsType[*ConflictError](err); ok {
				gotConflict = conflict.Paths
			} else if err != nil {
				t.Fatalf("second Save: %v", err)
			}
			if diff := cmp.Diff(tt.wantConflict, gotConflict); diff != "" {
				t.Errorf("conflicting paths (-want +got):\n%s", diff)
			}
			_, restored := restore(t, s)
			if diff := cmp.Diff(tt.wantFiles, readFiles(t, restored)); diff != "" {
				t.Errorf("restored files (-want +got):\n%s", diff)
			}
		})
	}
}

const parallelToolCalls = 14

func TestParallelSavesFromOneBase(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		sameFile       bool
		wantSaved      int
		wantConflicted int
	}{
		{name: "different files all land", wantSaved: parallelToolCalls},
		{name: "the same file lands once and every other call is told it was not saved", sameFile: true, wantSaved: 1, wantConflicted: parallelToolCalls - 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"shared.txt": "base"})
			save(t, s, dir, base, "seed")
			seeded, _ := restore(t, s)

			dirs := make([]string, parallelToolCalls)
			want := map[string]string{"shared.txt": "base"}
			for i := range dirs {
				_, dirs[i] = restore(t, s)
				name, content := "call-"+strconv.Itoa(i)+".txt", "from call "+strconv.Itoa(i)
				if tt.sameFile {
					name = "shared.txt"
				}
				writeFiles(t, dirs[i], map[string]string{name: content})
				want[name] = content
			}

			errs := make([]error, parallelToolCalls)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range dirs {
				wg.Go(func() {
					<-start
					_, errs[i] = s.Save(context.Background(), testVolume, dirs[i], seeded, SaveOptions{WriterKey: "call-" + strconv.Itoa(i)})
				})
			}
			close(start)
			wg.Wait()

			saved, conflicted, winner := 0, 0, -1
			for i, err := range errs {
				conflict, isConflict := errors.AsType[*ConflictError](err)
				switch {
				case err == nil:
					saved++
					winner = i
				case isConflict && slices.Equal(conflict.Paths, []string{"shared.txt"}):
					conflicted++
				default:
					t.Errorf("call %d Save: %v", i, err)
				}
			}
			if saved != tt.wantSaved || conflicted != tt.wantConflicted {
				t.Errorf("saved %d, conflicted on shared.txt %d; want %d and %d", saved, conflicted, tt.wantSaved, tt.wantConflicted)
			}
			if tt.sameFile && winner >= 0 {
				want = map[string]string{"shared.txt": "from call " + strconv.Itoa(winner)}
			}
			latest, restored := restore(t, s)
			if diff := cmp.Diff(want, readFiles(t, restored)); diff != "" {
				t.Errorf("restored files (-want +got):\n%s", diff)
			}
			if wantManifest := seeded.Number + int64(tt.wantSaved); latest.Number != wantManifest {
				t.Errorf("latest manifest = %d, want %d", latest.Number, wantManifest)
			}
		})
	}
}

type rivalsCommitFirstStore struct {
	Objects
	rivalsLeft int
	rival      func(n int)
}

func (s *rivalsCommitFirstStore) PutIfAbsent(ctx context.Context, key string, rd io.Reader) error {
	if s.rivalsLeft > 0 && strings.Contains(key, "/"+manifestDir) {
		s.rivalsLeft--
		s.rival(s.rivalsLeft)
	}
	return s.Objects.PutIfAbsent(ctx, key, rd)
}

func TestASaveThatLosesTheManifestRaceToEveryOtherParallelCallStillLands(t *testing.T) {
	t.Parallel()
	plain, objects := newTestStore(t)
	want := map[string]string{"mine.txt": "mine"}
	racing := &rivalsCommitFirstStore{Objects: objects, rivalsLeft: parallelToolCalls - 1, rival: func(n int) {
		name := "rival-" + strconv.Itoa(n) + ".txt"
		want[name] = name
		base, dir := restore(t, plain)
		writeFiles(t, dir, map[string]string{name: name})
		save(t, plain, dir, base, name)
	}}
	s := &Store{objects: racing}
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"mine.txt": "mine"})

	got, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "mine"})

	if err != nil || got.Manifest != parallelToolCalls || !got.Merged {
		t.Errorf("Save = %+v, %v; want merged at manifest %d", got, err, parallelToolCalls)
	}
	_, restored := restore(t, plain)
	if diff := cmp.Diff(want, readFiles(t, restored)); diff != "" {
		t.Errorf("restored files (-want +got):\n%s", diff)
	}
}

func TestSaveRetriedWithTheSameWriterKeyKeepsTheFirstCommit(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"out.txt": "result"})
	first := save(t, s, dir, base, "invocation-1")

	retried := save(t, s, dir, base, "invocation-1")

	if retried.Manifest != first.Manifest || retried.Status != SaveStatusSaved {
		t.Errorf("retried save = %+v, want manifest %d saved", retried, first.Manifest)
	}
	if got := manifestCount(t, objects); got != 1 {
		t.Errorf("manifests = %d, want 1", got)
	}
}

func putManifest(t *testing.T, objects *objectstore.Store, m Manifest) {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if err := objects.PutIfAbsent(context.Background(), manifestKey(testPrefix(t), m.Number), bytes.NewReader(data)); err != nil {
		t.Fatalf("objects.PutIfAbsent: %v", err)
	}
}

func TestRestoreRefusesUnsafeOrOversizedVolumes(t *testing.T) {
	t.Parallel()
	const helloSum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	hello := FileEntry{SHA256: helloSum, Size: 5}
	tests := []struct {
		name        string
		files       map[string]FileEntry
		blob        string
		limits      Limits
		wantErr     any
		wantNoFiles bool
	}{
		{"parent traversal", map[string]FileEntry{"../escape.txt": hello}, "hello", Limits{}, new(*UnsafePathError), true},
		{"absolute path", map[string]FileEntry{"/etc/passwd": hello}, "hello", Limits{}, new(*UnsafePathError), true},
		{"unclean path", map[string]FileEntry{"a/../b": hello}, "hello", Limits{}, new(*UnsafePathError), true},
		{"checksum used as a key path", map[string]FileEntry{"a.txt": {SHA256: "../../other/b/x", Size: 5}}, "hello", Limits{}, new(*UnsafePathError), true},
		{"file under a file", map[string]FileEntry{"a": hello, "a/b": hello}, "hello", Limits{}, new(*UnsafePathError), true},
		{"too many files", map[string]FileEntry{"a": hello, "b": hello}, "hello", Limits{MaxFiles: 1}, new(*LimitError), true},
		{"too many bytes", map[string]FileEntry{"a": hello}, "hello", Limits{MaxBytes: 4}, new(*LimitError), true},
		{"blob does not match its checksum", map[string]FileEntry{"a": hello}, "HELLO", Limits{}, new(*CorruptBlobError), false},
		{"blob longer than recorded", map[string]FileEntry{"a": hello}, "hello world", Limits{}, new(*CorruptBlobError), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			if err := objects.Put(context.Background(), blobKey(testPrefix(t), helloSum), strings.NewReader(tt.blob)); err != nil {
				t.Fatalf("objects.Put: %v", err)
			}
			putManifest(t, objects, Manifest{Format: manifestFormat, Number: 1, Files: tt.files})
			parent := t.TempDir()

			_, err := s.Restore(context.Background(), testVolume, filepath.Join(parent, "vol"), tt.limits)

			if !errors.As(err, tt.wantErr) {
				t.Fatalf("Restore error = %v, want %T", err, tt.wantErr)
			}
			if got := readFiles(t, parent); tt.wantNoFiles && len(got) != 0 {
				t.Errorf("files written before the refusal: %v", got)
			}
		})
	}
}

func TestSaveRefusesSymlinksAndEnforcesLimits(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	tests := []struct {
		name     string
		link     string
		target   string
		limits   Limits
		wantErr  any
		wantPath string
	}{
		{"file symlink", "link.txt", outside, Limits{}, new(*UnsafePathError), "link.txt"},
		{"folder symlink", "linkdir", filepath.Dir(outside), Limits{}, new(*UnsafePathError), "linkdir"},
		{"over the byte limit", "", "", Limits{MaxBytes: 3}, new(*LimitError), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"real.txt": "real"})
			if tt.link != "" {
				if err := os.Symlink(tt.target, filepath.Join(dir, tt.link)); err != nil {
					t.Fatalf("os.Symlink: %v", err)
				}
			}

			_, err := s.Save(context.Background(), testVolume, dir, base, SaveOptions{Limits: tt.limits})

			if !errors.As(err, tt.wantErr) {
				t.Fatalf("Save error = %v, want %T", err, tt.wantErr)
			}
			if unsafe, ok := errors.AsType[*UnsafePathError](err); ok && unsafe.Path != tt.wantPath {
				t.Errorf("refused path = %q, want %q", unsafe.Path, tt.wantPath)
			}
			if got := manifestCount(t, objects); got != 0 {
				t.Errorf("manifests = %d, want 0", got)
			}
		})
	}
}

func TestStoreRejectsVolumesThatAreNotSafeKeySegments(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	for _, vol := range []Volume{
		{Owner: "", ID: "vol-1", Generation: "gen-1"},
		{Owner: "u", ID: "", Generation: "gen-1"},
		{Owner: "u", ID: "a/b", Generation: "gen-1"},
		{Owner: "u", ID: "..", Generation: "gen-1"},
		{Owner: "u", ID: strings.Repeat("a", 129), Generation: "gen-1"},
		{Owner: "u", ID: "vol-1"},
		{Owner: "u", ID: "vol-1", Generation: "a/b"},
	} {
		_, restoreErr := s.Restore(context.Background(), vol, t.TempDir(), Limits{})
		_, saveErr := s.Save(context.Background(), vol, t.TempDir(), Manifest{}, SaveOptions{})
		if !errors.Is(restoreErr, ErrInvalidKey) || !errors.Is(saveErr, ErrInvalidKey) {
			t.Errorf("volume %+v: Restore err = %v, Save err = %v, want ErrInvalidKey", vol, restoreErr, saveErr)
		}
	}
}

func TestOwnersGetSeparatePrefixesUnderTheReservedRoot(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	mine := Volume{Owner: "alice", ID: "vol-1", Generation: "gen-1"}
	theirs := Volume{Owner: "bob", ID: "vol-1", Generation: "gen-1"}
	dir := t.TempDir()
	base, err := s.Restore(context.Background(), mine, dir, Limits{})
	if err != nil {
		t.Fatalf("Restore(%+v): %v", mine, err)
	}
	writeFiles(t, dir, map[string]string{"private.txt": "alice only"})
	if _, saveErr := s.Save(context.Background(), mine, dir, base, SaveOptions{}); saveErr != nil {
		t.Fatalf("Save(%+v): %v", mine, saveErr)
	}

	theirDir := t.TempDir()
	if _, restoreErr := s.Restore(context.Background(), theirs, theirDir, Limits{}); restoreErr != nil {
		t.Fatalf("Restore(%+v): %v", theirs, restoreErr)
	}

	if got := readFiles(t, theirDir); len(got) != 0 {
		t.Errorf("another owner's restore of the same volume id = %v, want empty", got)
	}
	keys, err := objects.List(context.Background(), "")
	if err != nil {
		t.Fatalf("objects.List: %v", err)
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, KeyRoot) || strings.Contains(k, "alice") {
			t.Errorf("stored key %q, want it under %q with the owner hashed", k, KeyRoot)
		}
	}
}

func TestSaveKeepsTheNewestManifestsAndReportsADeletedVolume(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	for i := range keptManifests + 3 {
		base, dir := restore(t, s)
		writeFiles(t, dir, map[string]string{"counter.txt": strconv.Itoa(i)})
		save(t, s, dir, base, "")
	}
	base, dir := restore(t, s)
	if got := manifestCount(t, objects); got != keptManifests {
		t.Errorf("manifests after %d saves = %d, want %d", keptManifests+3, got, keptManifests)
	}
	if _, err := objects.DeletePrefix(context.Background(), testPrefix(t)); err != nil {
		t.Fatalf("DeletePrefix: %v", err)
	}
	writeFiles(t, dir, map[string]string{"counter.txt": "after delete"})

	_, err := s.Save(context.Background(), testVolume, dir, base, SaveOptions{})

	if !errors.Is(err, ErrVolumeDeleted) {
		t.Errorf("Save after the volume was deleted error = %v, want ErrVolumeDeleted", err)
	}
}

func TestRelPathProblemRefusesWindowsReservedNamesOnlyOnWindows(t *testing.T) {
	t.Parallel()
	tests := []struct {
		path    string
		windows bool
		want    string
	}{
		{"docs/con.txt", true, "uses a name Windows reserves"},
		{"docs/a:b", true, "uses a name Windows reserves"},
		{"docs/con.txt", false, ""},
		{"docs/console.txt", true, ""},
	}
	for _, tt := range tests {
		if got := relPathProblem(tt.path, tt.windows); got != tt.want {
			t.Errorf("relPathProblem(%q, windows %t) = %q, want %q", tt.path, tt.windows, got, tt.want)
		}
	}
}

func TestSaveReportsSavedWhenPruningOldManifestsFails(t *testing.T) {
	t.Parallel()
	storeDir := t.TempDir()
	s := New(objectstore.NewStore(objectstore.NewFilesystemClient(storeDir)))
	for i := range keptManifests {
		base, dir := restore(t, s)
		writeFiles(t, dir, map[string]string{"counter.txt": strconv.Itoa(i)})
		save(t, s, dir, base, "")
	}
	stuck := filepath.Join(storeDir, filepath.FromSlash(manifestKey(testPrefix(t), 1))+".sam-meta")
	writeFiles(t, stuck, map[string]string{"pin": "keeps the sidecar folder from being removed"})
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"counter.txt": "latest"})

	res, err := s.Save(context.Background(), testVolume, dir, base, SaveOptions{})

	if err != nil {
		t.Fatalf("Save with a failing prune error = %v, want nil", err)
	}
	if res.Status != SaveStatusSaved || res.Manifest != keptManifests+1 || res.PruneError == nil {
		t.Errorf("Save = %+v, want saved at manifest %d with the prune failure reported", res, keptManifests+1)
	}
	_, restored := restore(t, s)
	if diff := cmp.Diff(map[string]string{"counter.txt": "latest"}, readFiles(t, restored)); diff != "" {
		t.Errorf("restored files (-want +got):\n%s", diff)
	}
}

func TestSaveFromAPrunedBaseReturnsBaseTooOld(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	seedBase, seedDir := restore(t, s)
	writeFiles(t, seedDir, map[string]string{"shared.txt": "seed"})
	save(t, s, seedDir, seedBase, "seed")
	staleBase, staleDir := restore(t, s)
	for i := range keptManifests + 1 {
		base, dir := restore(t, s)
		writeFiles(t, dir, map[string]string{"counter.txt": strconv.Itoa(i)})
		save(t, s, dir, base, "")
	}
	writeFiles(t, staleDir, map[string]string{"mine.txt": "late"})

	_, err := s.Save(context.Background(), testVolume, staleDir, staleBase, SaveOptions{})

	if !errors.Is(err, ErrBaseTooOld) {
		t.Errorf("Save from manifest %d error = %v, want ErrBaseTooOld", staleBase.Number, err)
	}
}

func TestUploadBlobPublishesOnlyContentThatMatchesItsChecksum(t *testing.T) {
	t.Parallel()
	const helloSum = "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824"
	tests := []struct {
		name        string
		content     string
		wantErr     bool
		wantBlobKey bool
	}{
		{"content matches", "hello", false, true},
		{"content changed after the scan", "HELLO", true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			dir := t.TempDir()
			writeFiles(t, dir, map[string]string{"a.txt": tt.content})
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatalf("os.OpenRoot: %v", err)
			}
			t.Cleanup(func() { _ = root.Close() })
			prefix := testPrefix(t)

			_, _, err = s.uploadBlob(context.Background(), root, prefix, "a.txt", FileEntry{SHA256: helloSum, Size: 5}, t.TempDir())

			if _, corrupt := errors.AsType[*CorruptBlobError](err); corrupt != tt.wantErr || (err != nil) != tt.wantErr {
				t.Errorf("uploadBlob(a.txt=%q) error = %v, want CorruptBlobError %v", tt.content, err, tt.wantErr)
			}
			keys, err := objects.List(context.Background(), prefix)
			if err != nil {
				t.Fatalf("objects.List: %v", err)
			}
			var want []string
			if tt.wantBlobKey {
				want = []string{blobKey(prefix, helloSum)}
			}
			if diff := cmp.Diff(want, keys, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("stored keys (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSaveRefusesGrowthPastTheQuotaLeftBeforeWritingAManifest(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		files    map[string]string
		left     *int64
		wantErr  *QuotaError
		wantSave SaveStatus
	}{
		{name: "growth within the quota left is saved", files: map[string]string{"a.txt": "0123456789", "b.txt": "12345"}, left: new(int64(5)), wantSave: SaveStatusSaved},
		{name: "growth past the quota left is refused", files: map[string]string{"a.txt": "0123456789", "b.txt": "123456"}, left: new(int64(5)), wantErr: &QuotaError{GrowthBytes: 6, LeftBytes: 5}},
		{name: "shrinking is saved with no quota left", files: map[string]string{"a.txt": "01234"}, left: new(int64(0)), wantSave: SaveStatusSaved},
		{name: "no quota sent means no limit", files: map[string]string{"a.txt": "0123456789", "b.txt": "0123456789"}, wantSave: SaveStatusSaved},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"a.txt": "0123456789"})
			first := save(t, s, dir, base, "")
			base, dir = restore(t, s)
			if err := os.Remove(filepath.Join(dir, "a.txt")); err != nil {
				t.Fatalf("os.Remove: %v", err)
			}
			writeFiles(t, dir, tc.files)

			res, err := s.Save(context.Background(), testVolume, dir, base, SaveOptions{MaxGrowthBytes: tc.left})
			if tc.wantErr != nil {
				quota, ok := errors.AsType[*QuotaError](err)
				if !ok {
					t.Fatalf("Save error = %v, want *QuotaError", err)
				}
				if diff := cmp.Diff(tc.wantErr, quota); diff != "" {
					t.Errorf("QuotaError (-want +got):\n%s", diff)
				}
				if latest, _ := restore(t, s); latest.Number != first.Manifest {
					t.Errorf("manifest after a refused save = %d, want %d", latest.Number, first.Manifest)
				}
				return
			}
			if err != nil {
				t.Fatalf("Save: %v", err)
			}
			if res.Status != tc.wantSave {
				t.Errorf("Save status = %q, want %q", res.Status, tc.wantSave)
			}
		})
	}
}

func readVolume(t *testing.T, s *Store, operation string) error {
	t.Helper()
	ctx := context.Background()
	switch operation {
	case "restore":
		_, err := s.Restore(ctx, testVolume, t.TempDir(), Limits{})
		return err
	case "save":
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{"new.txt": "n"})
		_, err := s.Save(ctx, testVolume, dir, emptyManifest(), SaveOptions{})
		return err
	case "list files":
		_, err := s.LatestFiles(ctx, testVolume, 0, 0)
		return err
	case "open file":
		_, _, err := s.OpenFile(ctx, testVolume, "a.txt", Limits{})
		return err
	}
	t.Fatalf("unknown operation %q", operation)
	return nil
}

func TestReadersRefuseAManifestFormatTheyDoNotKnow(t *testing.T) {
	t.Parallel()
	for _, format := range []int{0, manifestFormat + 1} {
		for _, operation := range []string{"restore", "save", "list files", "open file"} {
			t.Run(operation+" format "+strconv.Itoa(format), func(t *testing.T) {
				t.Parallel()
				s, objects := newTestStore(t)
				putManifest(t, objects, Manifest{Format: format, Number: 1, Files: map[string]FileEntry{}})

				err := readVolume(t, s, operation)

				got, ok := errors.AsType[*UnsupportedFormatError](err)
				if !ok {
					t.Fatalf("%s error = %v, want an UnsupportedFormatError", operation, err)
				}
				if diff := cmp.Diff(&UnsupportedFormatError{Manifest: 1, Format: format}, got); diff != "" {
					t.Errorf("%s error (-want +got):\n%s", operation, diff)
				}
				if count := manifestCount(t, objects); count != 1 {
					t.Errorf("manifests after %s = %d, want 1", operation, count)
				}
			})
		}
	}
}

func TestStagingKeysStartWithTheirUploadTime(t *testing.T) {
	t.Parallel()
	at := time.Unix(0, 1_700_000_000_123_456_789)

	first, second := stagingKey("p/", at), stagingKey("p/", at)

	for _, key := range []string{first, second} {
		if rest, ok := strings.CutPrefix(key, "p/staging/1700000000123456789-"); !ok || rest == "" {
			t.Errorf("stagingKey = %q, want p/staging/1700000000123456789-<random>", key)
		}
	}
	if first == second {
		t.Errorf("two staging keys for the same instant are both %q, want distinct keys", first)
	}
}

func TestSaveRefusesAnUnrestorableMerge(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		first     string
		second    string
		limits    Limits
		wantLimit bool
	}{
		{name: "file over directory", first: "out/item", second: "out"},
		{name: "directory over file", first: "out", second: "out/item"},
		{name: "file count", first: "first", second: "second", limits: Limits{MaxFiles: 1}, wantLimit: true},
		{name: "bytes", first: "first", second: "second", limits: Limits{MaxBytes: 1}, wantLimit: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s, _ := newTestStore(t)
			firstBase, firstDir := restore(t, s)
			secondBase, secondDir := restore(t, s)
			writeFiles(t, firstDir, map[string]string{tt.first: "a"})
			writeFiles(t, secondDir, map[string]string{tt.second: "b"})
			opts := SaveOptions{Limits: tt.limits}
			if _, err := s.Save(t.Context(), testVolume, firstDir, firstBase, opts); err != nil {
				t.Fatalf("first Save: %v", err)
			}

			_, err := s.Save(t.Context(), testVolume, secondDir, secondBase, opts)

			_, limit := errors.AsType[*LimitError](err)
			conflict, structural := errors.AsType[*ConflictError](err)
			if tt.wantLimit && !limit || !tt.wantLimit && (!structural || conflict.PathError == nil) {
				t.Errorf("second Save error = %v, want a limit error = %t, otherwise a structural conflict", err, tt.wantLimit)
			}
			dir := t.TempDir()
			m, err := s.Restore(t.Context(), testVolume, dir, tt.limits)
			if err != nil || m.Number != 1 {
				t.Fatalf("Restore after rejected merge = manifest %d, %v, want manifest 1", m.Number, err)
			}
			if diff := cmp.Diff(map[string]string{tt.first: "a"}, readFiles(t, dir)); diff != "" {
				t.Errorf("Restore files (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSaveRedeliveryKeepsTheFirstCommitAcrossLaterWrites(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"out.txt": "once"})
	save(t, s, dir, base, "task-1/legacy-call")
	base, dir = restore(t, s)
	writeFiles(t, dir, map[string]string{"other.txt": "later"})
	save(t, s, dir, base, "task-2")
	base, dir = restore(t, s)
	writeFiles(t, dir, map[string]string{"out.txt": "once twice"})

	got, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "task-1", Redelivered: true})

	if err != nil || got.Manifest != 1 || got.Status != SaveStatusSaved {
		t.Errorf("redelivered Save = %+v, %v, want saved at manifest 1", got, err)
	}
	latest, restored := restore(t, s)
	if latest.Number != 2 {
		t.Errorf("Restore manifest = %d, want 2", latest.Number)
	}
	if diff := cmp.Diff(map[string]string{"out.txt": "once", "other.txt": "later"}, readFiles(t, restored)); diff != "" {
		t.Errorf("Restore files (-want +got):\n%s", diff)
	}
}

func TestSaveWhoseBaseIsItsOwnCommitKeepsThatCommit(t *testing.T) {
	t.Parallel()
	for _, redelivered := range []bool{false, true} {
		t.Run("redelivered "+strconv.FormatBool(redelivered), func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"out.txt": "once"})
			save(t, s, dir, base, "task-1")
			base, dir = restore(t, s)
			writeFiles(t, dir, map[string]string{"out.txt": "once twice"})

			got, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "task-1", Redelivered: redelivered})

			if err != nil || got.Manifest != 1 || got.Status != SaveStatusSaved {
				t.Errorf("Save from its own commit = %+v, %v, want saved at manifest 1", got, err)
			}
			if count := manifestCount(t, objects); count != 1 {
				t.Errorf("manifests = %d, want 1", count)
			}
			_, restored := restore(t, s)
			if diff := cmp.Diff(map[string]string{"out.txt": "once"}, readFiles(t, restored)); diff != "" {
				t.Errorf("Restore files (-want +got):\n%s", diff)
			}
		})
	}
}

type snapshotWatchingObjects struct {
	*objectstore.Store
	snapshotDir string
	mu          sync.Mutex
	seen        []int
}

func (o *snapshotWatchingObjects) Put(ctx context.Context, key string, rd io.Reader) error {
	entries, err := os.ReadDir(o.snapshotDir)
	if err != nil {
		return err
	}
	o.mu.Lock()
	o.seen = append(o.seen, len(entries))
	o.mu.Unlock()
	return o.Store.Put(ctx, key, rd)
}

func TestSaveFailsWhenTheSnapshotDirDoesNotExist(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"out.txt": "payload"})

	_, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "task-1", SnapshotDir: filepath.Join(t.TempDir(), "missing")})

	if err == nil {
		t.Errorf("Save with a missing snapshot dir = nil error, want the snapshot failure")
	}
}

func TestSaveSnapshotsUploadsInTheGivenDirectoryAndRemovesThem(t *testing.T) {
	t.Parallel()
	snapshotDir := t.TempDir()
	objects := &snapshotWatchingObjects{Store: objectstore.NewStore(objectstore.NewMemoryClient()), snapshotDir: snapshotDir}
	s := New(objects)
	base, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"out.txt": "result"})

	if _, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "task-1", SnapshotDir: snapshotDir}); err != nil {
		t.Fatalf("Save: %v", err)
	}

	if diff := cmp.Diff([]int{1}, objects.seen); diff != "" {
		t.Errorf("snapshots in %s during each upload (-want +got):\n%s", snapshotDir, diff)
	}
	left, err := os.ReadDir(snapshotDir)
	if err != nil {
		t.Fatalf("os.ReadDir(%s): %v", snapshotDir, err)
	}
	if len(left) != 0 {
		t.Errorf("snapshots left in %s after Save = %d, want 0", snapshotDir, len(left))
	}
}

type manifestRaceStore struct {
	*objectstore.Store
	rivalKey  string
	rivalBody []byte
	always    bool
}

func (s *manifestRaceStore) PutIfAbsent(ctx context.Context, key string, rd io.Reader) error {
	if s.always {
		return objectstore.ErrAlreadyExists
	}
	if key == s.rivalKey {
		if err := s.Store.PutIfAbsent(ctx, key, bytes.NewReader(s.rivalBody)); err != nil {
			return err
		}
	}
	return s.Store.PutIfAbsent(ctx, key, rd)
}

func TestSaveLosingTheConditionalWrite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		always       bool
		wantManifest int64
		wantErr      error
		wantFiles    map[string]string
	}{
		{"a rival writes once", false, 2, nil, map[string]string{"rival.txt": "rival", "mine.txt": "mine"}},
		{"the store always reports contention", true, 0, ErrContended, map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			objects := objectstore.NewStore(objectstore.NewMemoryClient())
			prefix := testPrefix(t)
			rival := New(objectstore.NewStore(objectstore.NewMemoryClient()))
			rivalBase, rivalDir := restore(t, rival)
			writeFiles(t, rivalDir, map[string]string{"rival.txt": "rival"})
			save(t, rival, rivalDir, rivalBase, "rival")
			rivalManifest, _ := restore(t, rival)
			rivalEntry := rivalManifest.Files["rival.txt"]
			if err := objects.Put(t.Context(), blobKey(prefix, rivalEntry.SHA256), strings.NewReader("rival")); err != nil {
				t.Fatalf("Put rival blob: %v", err)
			}
			data, err := json.Marshal(rivalManifest)
			if err != nil {
				t.Fatalf("Marshal rival manifest: %v", err)
			}
			s := &Store{objects: &manifestRaceStore{Store: objects, rivalKey: manifestKey(prefix, 1), rivalBody: data, always: tt.always}}
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"mine.txt": "mine"})

			got, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "mine"})

			if !errors.Is(err, tt.wantErr) || got.Manifest != tt.wantManifest {
				t.Errorf("Save = manifest %d, %v, want manifest %d, %v", got.Manifest, err, tt.wantManifest, tt.wantErr)
			}
			_, restored := restore(t, s)
			if diff := cmp.Diff(tt.wantFiles, readFiles(t, restored)); diff != "" {
				t.Errorf("Restore files (-want +got):\n%s", diff)
			}
		})
	}
}

var errManifestWriteUnconfirmed = errors.New("connection reset after the manifest was sent")

type unconfirmedManifestStore struct {
	*objectstore.Store
	failures int
	lands    bool
}

func (s *unconfirmedManifestStore) PutIfAbsent(ctx context.Context, key string, rd io.Reader) error {
	if !strings.Contains(key, "/"+manifestDir) || s.failures == 0 {
		return s.Store.PutIfAbsent(ctx, key, rd)
	}
	s.failures--
	if s.lands {
		if err := s.Store.PutIfAbsent(ctx, key, rd); err != nil {
			return err
		}
	}
	return errManifestWriteUnconfirmed
}

func TestSaveRecoversAManifestWriteWithAnUnknownOutcome(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		failures      int
		lands         bool
		wantManifest  int64
		wantErr       error
		wantManifests int
		wantFiles     map[string]string
	}{
		{"the write landed but reported a failure", 1, true, 1, nil, 1, map[string]string{"mine.txt": "mine"}},
		{"the write failed once without landing", 1, false, 1, nil, 1, map[string]string{"mine.txt": "mine"}},
		{"every write fails", maxCommitAttempts, false, 0, errManifestWriteUnconfirmed, 0, map[string]string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			objects := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
			s := &Store{objects: &unconfirmedManifestStore{Store: objects, failures: tt.failures, lands: tt.lands}}
			base, dir := restore(t, s)
			writeFiles(t, dir, map[string]string{"mine.txt": "mine"})

			got, err := s.Save(t.Context(), testVolume, dir, base, SaveOptions{WriterKey: "mine"})

			if !errors.Is(err, tt.wantErr) || got.Manifest != tt.wantManifest {
				t.Errorf("Save = manifest %d, %v, want manifest %d, %v", got.Manifest, err, tt.wantManifest, tt.wantErr)
			}
			if tt.wantErr != nil && !errors.Is(err, ErrStoreUnavailable) {
				t.Errorf("Save error = %v, want it to wrap %v", err, ErrStoreUnavailable)
			}
			if got := manifestCount(t, objects); got != tt.wantManifests {
				t.Errorf("manifests = %d, want %d", got, tt.wantManifests)
			}
			_, restored := restore(t, s)
			if diff := cmp.Diff(tt.wantFiles, readFiles(t, restored)); diff != "" {
				t.Errorf("Restore files (-want +got):\n%s", diff)
			}
		})
	}
}
