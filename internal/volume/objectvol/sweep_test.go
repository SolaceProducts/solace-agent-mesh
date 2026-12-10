// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

func savedVolume(t *testing.T, s *Store, vol Volume, files map[string]string) Manifest {
	t.Helper()
	dir := t.TempDir()
	base, err := s.Restore(context.Background(), vol, dir, Limits{})
	if err != nil {
		t.Fatalf("Restore %s: %v", vol.ID, err)
	}
	writeFiles(t, dir, files)
	if _, err = s.Save(context.Background(), vol, dir, base, SaveOptions{}); err != nil {
		t.Fatalf("Save %s: %v", vol.ID, err)
	}
	restored, err := s.Restore(context.Background(), vol, t.TempDir(), Limits{})
	if err != nil {
		t.Fatalf("Restore %s after save: %v", vol.ID, err)
	}
	return restored
}

func putObject(t *testing.T, objects *objectstore.Store, key, content string) {
	t.Helper()
	if err := objects.Put(context.Background(), key, strings.NewReader(content)); err != nil {
		t.Fatalf("Put %s: %v", key, err)
	}
}

func storedKeys(t *testing.T, objects *objectstore.Store) []string {
	t.Helper()
	keys, err := objects.List(context.Background(), KeyRoot)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return keys
}

func hasKey(keys []string, key string) bool {
	for _, k := range keys {
		if k == key || strings.HasPrefix(k, key) {
			return true
		}
	}
	return false
}

func storedModified(t *testing.T, objects *objectstore.Store, key string) time.Time {
	t.Helper()
	listed, err := objects.ListObjects(context.Background(), key)
	if err != nil {
		t.Fatalf("ListObjects %s: %v", key, err)
	}
	for _, o := range listed {
		if o.Key == key {
			return o.Modified
		}
	}
	t.Fatalf("%s is not stored", key)
	return time.Time{}
}

const unusedSum = "0000000000000000000000000000000000000000000000000000000000000000"

func TestSweepRemovesStaleUploadsAndUnusedContentAndKeepsEveryVolume(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		now      time.Time
		want     SweepResult
		wantGone []string
		wantKept []string
	}{
		{
			name:     "within the grace period nothing is removed",
			now:      time.Now(),
			wantKept: []string{"unlisted", "staged", "unused", "used"},
		},
		{
			name:     "after the grace period staged uploads and unused content go",
			now:      time.Now().Add(SweepGrace + time.Hour),
			want:     SweepResult{StagedUploads: 1, UnusedBlobs: 1},
			wantGone: []string{"staged", "unused"},
			wantKept: []string{"unlisted", "used"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			m := savedVolume(t, s, testVolume, map[string]string{"a.txt": "kept"})
			unlisted := Volume{Owner: "user-2", ID: "vol-without-a-row", Generation: "gen-1"}
			savedVolume(t, s, unlisted, map[string]string{"b.txt": "kept too"})
			prefix := testPrefix(t)
			keys := map[string]string{
				"unlisted": unlisted.key().prefix(),
				"staged":   prefix + stagingDir + "left-by-a-killed-pod",
				"unused":   blobKey(prefix, unusedSum),
				"used":     blobKey(prefix, m.Files["a.txt"].SHA256),
			}
			putObject(t, objects, keys["staged"], "partial")
			putObject(t, objects, keys["unused"], "old")

			got, err := s.Sweep(context.Background(), tc.now)
			if err != nil {
				t.Fatalf("Sweep: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Sweep result (-want +got):\n%s", diff)
			}
			after := storedKeys(t, objects)
			for _, name := range tc.wantKept {
				if !hasKey(after, keys[name]) {
					t.Errorf("%s object %s was removed", name, keys[name])
				}
			}
			for _, name := range tc.wantGone {
				if hasKey(after, keys[name]) {
					t.Errorf("%s object %s is still stored", name, keys[name])
				}
			}

			again, err := s.Sweep(context.Background(), tc.now)
			if err != nil {
				t.Fatalf("second Sweep: %v", err)
			}
			if diff := cmp.Diff(SweepResult{}, again); diff != "" {
				t.Errorf("second Sweep removed more (-want +got):\n%s", diff)
			}
		})
	}
}

type storesAgainAfterListing struct {
	Objects
	key     string
	content string
	done    bool
}

func (s *storesAgainAfterListing) ListObjects(ctx context.Context, prefix string) ([]objectstore.ObjectInfo, error) {
	listed, err := s.Objects.ListObjects(ctx, prefix)
	if prefix == KeyRoot && !s.done {
		s.done = true
		if putErr := s.Put(ctx, s.key, strings.NewReader(s.content)); putErr != nil {
			return nil, putErr
		}
	}
	return listed, err
}

func TestSweepRemovesOnlyContentNoRetainedManifestUses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		pruneFirst  bool
		storedAgain bool
		want        SweepResult
		wantOldKept bool
	}{
		{name: "content of an older retained manifest is kept", wantOldKept: true},
		{name: "content only a pruned manifest used goes", pruneFirst: true, want: SweepResult{UnusedBlobs: 1}},
		{name: "content a save stores again after the sweep listed it is kept", pruneFirst: true, storedAgain: true, wantOldKept: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			objects := objectstore.NewStore(objectstore.NewFilesystemClient(base))
			s := New(objects)
			first := savedVolume(t, s, testVolume, map[string]string{"a.txt": "old"})
			latest := savedVolume(t, s, testVolume, map[string]string{"a.txt": "new"})
			prefix := testPrefix(t)
			oldKey := blobKey(prefix, first.Files["a.txt"].SHA256)
			newKey := blobKey(prefix, latest.Files["a.txt"].SHA256)
			if tc.pruneFirst {
				if err := objects.Delete(context.Background(), manifestKey(prefix, first.Number)); err != nil {
					t.Fatalf("prune manifest %d: %v", first.Number, err)
				}
			}
			ageStoredObjects(t, base, SweepGrace+time.Hour)
			if tc.storedAgain {
				s.objects = &storesAgainAfterListing{Objects: objects, key: oldKey, content: "old"}
			}

			got, err := s.Sweep(context.Background(), time.Now())
			if err != nil {
				t.Fatalf("Sweep: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Sweep result (-want +got):\n%s", diff)
			}
			after := storedKeys(t, objects)
			if kept := hasKey(after, oldKey); kept != tc.wantOldKept {
				t.Errorf("old content %s kept = %v, want %v", oldKey, kept, tc.wantOldKept)
			}
			if !hasKey(after, newKey) {
				t.Errorf("content of the latest manifest %s was removed", newKey)
			}
		})
	}
}

func TestDeleteVolumeRemovesOnlyThatGeneration(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	next := Volume{Owner: testVolume.Owner, ID: testVolume.ID, Generation: "gen-2"}
	savedVolume(t, s, testVolume, map[string]string{"a.txt": "old"})
	savedVolume(t, s, next, map[string]string{"b.txt": "new"})

	if _, err := s.DeleteVolume(context.Background(), testVolume); err != nil {
		t.Fatalf("DeleteVolume: %v", err)
	}
	if hasKey(storedKeys(t, objects), testPrefix(t)) {
		t.Errorf("deleted generation still stores files under %s", testPrefix(t))
	}
	dir := t.TempDir()
	if _, err := s.Restore(context.Background(), next, dir, Limits{}); err != nil {
		t.Fatalf("Restore of the next generation: %v", err)
	}
	if diff := cmp.Diff(map[string]string{"b.txt": "new"}, readFiles(t, dir)); diff != "" {
		t.Errorf("next generation after deleting the old one (-want +got):\n%s", diff)
	}
}

func TestManifestNewerThanReportsOnlyAManifestPastTheKnownNumber(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	saved := savedVolume(t, s, testVolume, map[string]string{"a.txt": "12345"})

	for _, tc := range []struct {
		known     int64
		wantNewer bool
	}{
		{known: 0, wantNewer: true},
		{known: saved.Number, wantNewer: false},
	} {
		m, newer, err := s.ManifestNewerThan(context.Background(), testVolume, tc.known)
		if err != nil {
			t.Fatalf("ManifestNewerThan(%d): %v", tc.known, err)
		}
		if newer != tc.wantNewer {
			t.Errorf("ManifestNewerThan(%d) newer = %v, want %v", tc.known, newer, tc.wantNewer)
		}
		if newer && (m.Number != saved.Number || m.TotalBytes != 5) {
			t.Errorf("ManifestNewerThan(%d) = manifest %d with %d bytes, want %d with 5", tc.known, m.Number, m.TotalBytes, saved.Number)
		}
	}
}

func ageStoredObjects(t *testing.T, base string, age time.Duration) {
	t.Helper()
	old := time.Now().Add(-age)
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		return os.Chtimes(p, old, old)
	})
	if err != nil {
		t.Fatalf("age stored objects: %v", err)
	}
}

func TestSaveThatReusesOldContentStoresItAgain(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	objects := objectstore.NewStore(objectstore.NewFilesystemClient(base))
	s := New(objects)
	m := savedVolume(t, s, testVolume, map[string]string{"a.txt": "reused"})
	reusedKey := blobKey(testPrefix(t), m.Files["a.txt"].SHA256)
	ageStoredObjects(t, base, SweepGrace)
	cutoff := time.Now().Add(-SweepGrace / 2)

	latest, dir := restore(t, s)
	writeFiles(t, dir, map[string]string{"copy.txt": "reused"})
	save(t, s, dir, latest, "")

	if modified := storedModified(t, objects, reusedKey); !modified.After(cutoff) {
		t.Errorf("reused content %s was last stored at %v, want after %v", reusedKey, modified, cutoff)
	}
}
