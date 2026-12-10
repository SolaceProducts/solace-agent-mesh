// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volume

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/volume/objectvol"
)

type bucket struct {
	objects *objectstore.Store
	stored  *objectvol.Store
}

func newBucket(t *testing.T) bucket {
	t.Helper()
	objects := objectstore.NewStore(objectstore.NewFilesystemClient(t.TempDir()))
	return bucket{objects: objects, stored: objectvol.New(objects)}
}

func openObjectBackedStore(t *testing.T, root, databaseURL string, stored *objectvol.Store) *FilesystemStore {
	t.Helper()
	store, err := OpenFilesystemStore(t.Context(), FilesystemConfig{Root: root, Objects: stored, DatabaseURL: databaseURL})
	if err != nil {
		t.Fatalf("OpenFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func newObjectBackedStore(t *testing.T) (*FilesystemStore, bucket) {
	t.Helper()
	b := newBucket(t)
	return openObjectBackedStore(t, t.TempDir(), cloneVolumeListDatabase(t), b.stored), b
}

func storedVolume(t *testing.T, store *FilesystemStore, id string) objectvol.Volume {
	t.Helper()
	v, err := store.Get(t.Context(), id)
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	if v.Generation == "" {
		t.Fatalf("volume %s has no storage generation", id)
	}
	return objectvol.Volume{Owner: v.UserID, ID: v.ID, Generation: v.Generation}
}

func saveToVolume(t *testing.T, stored *objectvol.Store, vol objectvol.Volume, files map[string]string) objectvol.SaveResult {
	t.Helper()
	dir := t.TempDir()
	base, err := stored.Restore(context.Background(), vol, dir, objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore %s: %v", vol.ID, err)
	}
	for name, content := range files {
		if err = os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatalf("os.WriteFile: %v", err)
		}
	}
	res, err := stored.Save(context.Background(), vol, dir, base, objectvol.SaveOptions{})
	if err != nil {
		t.Fatalf("Save %s: %v", vol.ID, err)
	}
	return res
}

func restoredFiles(t *testing.T, stored *objectvol.Store, vol objectvol.Volume) map[string]int64 {
	t.Helper()
	m, err := stored.Restore(context.Background(), vol, t.TempDir(), objectvol.Limits{})
	if err != nil {
		t.Fatalf("Restore %s: %v", vol.ID, err)
	}
	files := map[string]int64{}
	for p, f := range m.Files {
		files[p] = f.Size
	}
	return files
}

func pendingDeletionCount(t *testing.T, store *FilesystemStore) int {
	t.Helper()
	pending, err := store.pendingDeletions(t.Context())
	if err != nil {
		t.Fatalf("pendingDeletions: %v", err)
	}
	return len(pending)
}

func lastUsedBeforeTheInUseGrace(t *testing.T, store *FilesystemStore, id string) {
	t.Helper()
	backdated := time.Now().Add(-storedVolumeInUseGrace - time.Minute).Unix()
	if _, err := store.db.ExecContext(t.Context(), "UPDATE volumes SET last_access = ? WHERE id = ?", backdated, id); err != nil {
		t.Fatalf("backdate the last use of volume %s: %v", id, err)
	}
}

func TestObjectBackedStoreRemovesStoredFilesWithTheVolume(t *testing.T) {
	t.Parallel()
	ttl := time.Nanosecond
	tests := []struct {
		name string
		ttl  *time.Duration
	}{
		{name: "deleted by the user"},
		{name: "expired", ttl: &ttl},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, b := newObjectBackedStore(t)
			id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman, TTL: tc.ttl})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			vol := storedVolume(t, store, id)
			saveToVolume(t, b.stored, vol, map[string]string{"a.txt": "data"})
			lastUsedBeforeTheInUseGrace(t, store, id)

			if tc.ttl == nil {
				err = store.Delete(t.Context(), id, CallerHuman)
			} else {
				_, err = store.CleanupExpired(t.Context())
			}
			if err != nil {
				t.Fatalf("remove: %v", err)
			}
			if got := restoredFiles(t, b.stored, vol); len(got) != 0 {
				t.Errorf("removed volume still stores %v", got)
			}
			if n := pendingDeletionCount(t, store); n != 1 {
				t.Errorf("deletion records after a delete that reached the bucket = %d, want 1 kept for late saves", n)
			}
			if _, err := store.Get(t.Context(), id); !errors.Is(err, ErrNotFound) {
				t.Errorf("Get after removal = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestObjectBackedStoreExpirySweepKeepsAnExpiredVolumeWhileItsWriteLockIsHeld(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	ttl := time.Nanosecond
	id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman, TTL: &ttl})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vol := storedVolume(t, store, id)
	saveToVolume(t, b.stored, vol, map[string]string{"a.txt": "data"})
	lastUsedBeforeTheInUseGrace(t, store, id)
	if err = store.AcquireWriteLock(t.Context(), id, "task-1", time.Hour); err != nil {
		t.Fatalf("AcquireWriteLock: %v", err)
	}

	removed, err := store.CleanupExpired(t.Context())
	if err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if len(removed) != 0 {
		t.Errorf("CleanupExpired removed %d volumes, want 0 while the write lock is held", len(removed))
	}
	if _, err := store.Get(t.Context(), id); err != nil {
		t.Errorf("Get after the sweep = %v, want the locked volume kept", err)
	}
	if diff := cmp.Diff(map[string]int64{"a.txt": 4}, restoredFiles(t, b.stored, vol)); diff != "" {
		t.Errorf("stored files after the sweep (-want +got):\n%s", diff)
	}
	if n := pendingDeletionCount(t, store); n != 0 {
		t.Errorf("deletion records after the sweep = %d, want 0", n)
	}
}

func TestObjectBackedStoreExpiryKeepsAnExpiredVolumeUsedWithinTheInUseGrace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		viaSweep bool
		wantErr  error
	}{
		{name: "the hourly sweep", viaSweep: true},
		{name: "replacing an expired session slot volume", wantErr: ErrLocked},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store, b := newObjectBackedStore(t)
			lapsed := -time.Hour
			id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerAgent, TTL: &lapsed})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			vol := storedVolume(t, store, id)
			saveToVolume(t, b.stored, vol, map[string]string{"a.txt": "data"})
			lastUsedBeforeTheInUseGrace(t, store, id)
			if err = store.RecordAccess(t.Context(), id); err != nil {
				t.Fatalf("RecordAccess: %v", err)
			}

			var removed bool
			if tc.viaSweep {
				var swept []*Volume
				swept, err = store.CleanupExpired(t.Context())
				removed = len(swept) > 0
			} else {
				removed, err = store.RemoveIfExpired(t.Context(), id)
			}
			if removed || !errors.Is(err, tc.wantErr) {
				t.Errorf("remove = %v, %v; want false, %v", removed, err, tc.wantErr)
			}
			if got := storedVolume(t, store, id); got != vol {
				t.Errorf("volume after the removal attempt = %+v, want %+v", got, vol)
			}
			if diff := cmp.Diff(map[string]int64{"a.txt": 4}, restoredFiles(t, b.stored, vol)); diff != "" {
				t.Errorf("stored files after the removal attempt (-want +got):\n%s", diff)
			}
		})
	}
}

func TestObjectBackedStoreExpiryCandidateRemovesOnlyTheGenerationItListed(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	lapsed := -time.Hour
	slot := CreateOptions{ID: "vol-0123456789abcdef", Name: "slot", UserID: "u", CreatorType: CallerAgent, TTL: &lapsed}
	if _, err := store.Create(t.Context(), slot); err != nil {
		t.Fatalf("Create: %v", err)
	}
	listed, err := store.expiredVolumes(t.Context())
	if err != nil || len(listed) != 1 {
		t.Fatalf("expiredVolumes = %v (err %v), want the slot", listed, err)
	}
	lastUsedBeforeTheInUseGrace(t, store, slot.ID)
	if removed, err := store.RemoveIfExpired(t.Context(), slot.ID); err != nil || !removed {
		t.Fatalf("RemoveIfExpired: removed=%v err=%v", removed, err)
	}
	if _, err := store.Create(t.Context(), slot); err != nil {
		t.Fatalf("Create again: %v", err)
	}
	recreated := storedVolume(t, store, slot.ID)
	saveToVolume(t, b.stored, recreated, map[string]string{"a.txt": "data"})
	lastUsedBeforeTheInUseGrace(t, store, slot.ID)

	if removed := store.removeThoseStillExpired(t.Context(), listed); len(removed) != 0 {
		t.Errorf("removeThoseStillExpired removed %d volumes, want 0: the listed generation is gone", len(removed))
	}
	if got := storedVolume(t, store, slot.ID); got != recreated {
		t.Errorf("volume after the sweep = %+v, want the recreated %+v", got, recreated)
	}
	if diff := cmp.Diff(map[string]int64{"a.txt": 4}, restoredFiles(t, b.stored, recreated)); diff != "" {
		t.Errorf("recreated files after the sweep (-want +got):\n%s", diff)
	}
}

func TestObjectBackedStoreSweepDeletesOnlyRecordedVolumes(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	root, databaseURL := t.TempDir(), cloneVolumeListDatabase(t)
	noBucket, err := OpenFilesystemStore(t.Context(), FilesystemConfig{Root: root, DatabaseURL: databaseURL})
	if err != nil {
		t.Fatalf("OpenFilesystemStore: %v", err)
	}
	t.Cleanup(func() { _ = noBucket.Close() })
	noBucket.SetObjectStoreBacked(true)
	leader := openObjectBackedStore(t, root, databaseURL, b.stored)

	const slotID = "vol-0123456789abcdef"
	slot := CreateOptions{ID: slotID, Name: "slot", UserID: "u", CreatorType: CallerAgent}
	if _, err := leader.Create(t.Context(), slot); err != nil {
		t.Fatalf("Create: %v", err)
	}
	old := storedVolume(t, leader, slotID)
	saveToVolume(t, b.stored, old, map[string]string{"old.txt": "old"})
	unrecorded := objectvol.Volume{Owner: "u2", ID: "vol-no-row", Generation: "gen-1"}
	saveToVolume(t, b.stored, unrecorded, map[string]string{"kept.txt": "kept"})

	if err := noBucket.Delete(t.Context(), slotID, CallerAgent); err != nil {
		t.Fatalf("Delete without a bucket: %v", err)
	}
	if n := pendingDeletionCount(t, leader); n != 1 {
		t.Fatalf("deletion records after a delete that could not reach the bucket = %d, want 1", n)
	}
	if _, err := leader.Create(t.Context(), slot); err != nil {
		t.Fatalf("recreate the slot volume: %v", err)
	}
	recreated := storedVolume(t, leader, slotID)
	if got := restoredFiles(t, b.stored, recreated); len(got) != 0 {
		t.Errorf("recreated slot volume starts with %v, want empty", got)
	}
	saveToVolume(t, b.stored, recreated, map[string]string{"new.txt": "new"})

	for pass := range 2 {
		if _, err := leader.CleanupExpired(t.Context()); err != nil {
			t.Fatalf("CleanupExpired pass %d: %v", pass, err)
		}
		got := map[string]map[string]int64{
			"old":        restoredFiles(t, b.stored, old),
			"recreated":  restoredFiles(t, b.stored, recreated),
			"unrecorded": restoredFiles(t, b.stored, unrecorded),
		}
		want := map[string]map[string]int64{
			"old":        {},
			"recreated":  {"new.txt": 3},
			"unrecorded": {"kept.txt": 4},
		}
		if diff := cmp.Diff(want, got); diff != "" {
			t.Errorf("stored files after pass %d (-want +got):\n%s", pass, diff)
		}
		if n := pendingDeletionCount(t, leader); n != 1 {
			t.Errorf("deletion records after pass %d = %d, want 1 kept for late saves", pass, n)
		}
	}
}

func TestObjectBackedStoreCreatesNoVolumeDirectory(t *testing.T) {
	t.Parallel()
	store, _ := newObjectBackedStore(t)
	id, err := store.Create(t.Context(), CreateOptions{ID: "vol-0123456789abcdef", Name: "v", UserID: "u", CreatorType: CallerAgent})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := os.Stat(store.volumePath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stat of the volume directory = %v, want it absent", err)
	}
}

func TestObjectBackedStoreSeedsACopyIntoTheBucketAndCountsItsBytes(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	src := makeSizedSource(t, "seed", 300)

	id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman, CopyFromPath: src})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if diff := cmp.Diff(map[string]int64{"f": 300}, restoredFiles(t, b.stored, storedVolume(t, store, id))); diff != "" {
		t.Errorf("seeded files (-want +got):\n%s", diff)
	}
	if usage, err := store.UserUsage(t.Context(), "u"); err != nil || usage != 300 {
		t.Errorf("UserUsage = %d, %v; want 300", usage, err)
	}
}

func TestObjectBackedStoreSeedPastTheQuotaLeavesNoVolumeOrFiles(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	store.SetPerUserQuotaBytes(100)
	src := makeSizedSource(t, "seed", 300)

	_, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman, CopyFromPath: src})
	if !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("Create error = %v, want ErrQuotaExceeded", err)
	}
	if keys, listErr := b.objects.List(t.Context(), objectvol.KeyRoot); listErr != nil || len(keys) != 0 {
		t.Errorf("stored keys after a refused seed = %v, %v; want none", keys, listErr)
	}
}

func TestObjectBackedStoreRecordedSizesOnlyMoveForward(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vol := storedVolume(t, store, id)
	first := saveToVolume(t, b.stored, vol, map[string]string{"a.txt": "12345"})
	second := saveToVolume(t, b.stored, vol, map[string]string{"b.txt": "1234567890"})

	steps := []struct {
		name       string
		generation string
		report     objectvol.SaveResult
		want       int64
	}{
		{name: "the newer save is recorded", generation: vol.Generation, report: second, want: second.TotalBytes},
		{name: "a late report of the older save is ignored", generation: vol.Generation, report: first, want: second.TotalBytes},
		{name: "a report for another generation is ignored", generation: "gen-other", report: objectvol.SaveResult{Manifest: 99, TotalBytes: 1}, want: second.TotalBytes},
	}
	for _, step := range steps {
		if err := store.RecordSavedSize(t.Context(), id, step.generation, step.report.Manifest, step.report.TotalBytes); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		v, err := store.Get(t.Context(), id)
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if v.SizeBytes != step.want {
			t.Errorf("%s: size = %d, want %d", step.name, v.SizeBytes, step.want)
		}
	}
}

func TestObjectBackedStoreRefreshAllSizesCorrectsSizesFromTheLatestManifest(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	saved, err := store.Create(t.Context(), CreateOptions{Name: "saved", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	zeroed, err := store.Create(t.Context(), CreateOptions{Name: "zeroed", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	untouched, err := store.Create(t.Context(), CreateOptions{Name: "untouched", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	res := saveToVolume(t, b.stored, storedVolume(t, store, saved), map[string]string{"a.txt": "1234567"})
	zeroedRes := saveToVolume(t, b.stored, storedVolume(t, store, zeroed), map[string]string{"b.txt": "123"})
	if err = store.RecordSavedSize(t.Context(), zeroed, storedVolume(t, store, zeroed).Generation, zeroedRes.Manifest, zeroedRes.TotalBytes); err != nil {
		t.Fatalf("RecordSavedSize: %v", err)
	}
	if _, err = store.db.ExecContext(t.Context(), "UPDATE volumes SET size_bytes = 0 WHERE id = ?", zeroed); err != nil {
		t.Fatalf("zero the size as an old release's refresh would: %v", err)
	}

	n, err := store.RefreshAllSizes(t.Context())
	if err != nil {
		t.Fatalf("RefreshAllSizes: %v", err)
	}
	if n != 2 {
		t.Errorf("RefreshAllSizes corrected %d volumes, want 2", n)
	}
	sizes := map[string]int64{}
	for _, id := range []string{saved, zeroed, untouched} {
		v, err := store.Get(t.Context(), id)
		if err != nil {
			t.Fatalf("Get %s: %v", id, err)
		}
		sizes[id] = v.SizeBytes
	}
	if diff := cmp.Diff(map[string]int64{saved: res.TotalBytes, zeroed: 3, untouched: 0}, sizes); diff != "" {
		t.Errorf("sizes after refresh (-want +got):\n%s", diff)
	}
}

func TestObjectBackedStoreRefreshSizeTakesTheSizeOfTheLatestManifest(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	store.SetObjectStoreBacked(true)
	id, err := store.Create(t.Context(), CreateOptions{Name: "saved", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	saveToVolume(t, b.stored, storedVolume(t, store, id), map[string]string{"a.txt": "1234567"})

	if size, err := store.RefreshSize(t.Context(), id); err != nil || size != 7 {
		t.Errorf("RefreshSize = %d, %v, want 7, nil", size, err)
	}
	if usage, err := store.UserUsage(t.Context(), "u"); err != nil || usage != 7 {
		t.Errorf("UserUsage after RefreshSize = %d, %v, want 7, nil", usage, err)
	}
}

func TestObjectBackedStoreRefreshReportsAnUnavailableBucket(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bucket")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("create bucket root: %v", err)
	}
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(root)))
	store := openObjectBackedStore(t, t.TempDir(), cloneVolumeListDatabase(t), objects)
	store.SetObjectStoreBacked(true)
	id, err := store.Create(t.Context(), CreateOptions{Name: "work", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	saveToVolume(t, objects, storedVolume(t, store, id), map[string]string{"a.txt": "data"})
	t.Cleanup(interruptFilesystemBucket(t, root))

	if _, err := store.RefreshSize(t.Context(), id); !errors.Is(err, ErrStoreUnavailable) {
		t.Errorf("RefreshSize while the bucket is unavailable = %v, want ErrStoreUnavailable", err)
	}
	if _, err := store.RefreshAllSizes(t.Context()); !errors.Is(err, ErrStoreUnavailable) {
		t.Errorf("RefreshAllSizes while the bucket is unavailable = %v, want ErrStoreUnavailable", err)
	}
}

func TestObjectBackedStoreLeavesTheSeedOfAVolumeWhoseRowWasNotWritten(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	store := openObjectBackedStore(t, t.TempDir(), "", b.stored)
	if _, err := store.db.ExecContext(t.Context(),
		"CREATE TRIGGER refuse_volume_rows BEFORE INSERT ON volumes BEGIN SELECT RAISE(ABORT, 'refused'); END"); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	src := makeSizedSource(t, "seed", 300)

	if _, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman, CopyFromPath: src}); err == nil {
		t.Fatal("Create succeeded although the row insert was refused")
	}
	if _, err := store.CleanupExpired(t.Context()); err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if n := pendingDeletionCount(t, store); n != 0 {
		t.Errorf("deletion records after a failed seed = %d, want 0", n)
	}
	keys, err := b.objects.List(t.Context(), objectvol.KeyRoot)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(keys) == 0 {
		t.Error("the seed was removed although the row insert may still have committed")
	}
}

func TestObjectBackedStoreCheckedDeleteOfAnOlderGenerationRemovesNothing(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	slot := CreateOptions{ID: "vol-0123456789abcdef", Name: "slot", UserID: "u", CreatorType: CallerHuman}
	if _, err := store.Create(t.Context(), slot); err != nil {
		t.Fatalf("Create: %v", err)
	}
	checked, err := store.Get(t.Context(), slot.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if err := store.Delete(t.Context(), slot.ID, CallerHuman); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Create(t.Context(), slot); err != nil {
		t.Fatalf("Create again: %v", err)
	}
	recreated := storedVolume(t, store, slot.ID)
	saveToVolume(t, b.stored, recreated, map[string]string{"a.txt": "data"})

	if err := DeleteChecked(t.Context(), store, checked, CallerHuman); !errors.Is(err, ErrNotFound) {
		t.Errorf("DeleteChecked of the older generation = %v, want ErrNotFound", err)
	}
	if got := storedVolume(t, store, slot.ID); got != recreated {
		t.Errorf("volume after the stale delete = %+v, want the recreated %+v", got, recreated)
	}
	if diff := cmp.Diff(map[string]int64{"a.txt": 4}, restoredFiles(t, b.stored, recreated)); diff != "" {
		t.Errorf("recreated files after the stale delete (-want +got):\n%s", diff)
	}
}

func recordDeletionsAsOlderThanTheSweepGrace(t *testing.T, store *FilesystemStore) {
	t.Helper()
	backdated := time.Now().Add(-objectvol.SweepGrace - time.Minute).Unix()
	if _, err := store.db.ExecContext(t.Context(), "UPDATE volume_deletions SET deleted_at = ?", backdated); err != nil {
		t.Fatalf("backdate deletion records: %v", err)
	}
}

func TestObjectBackedStoreSweepDeletesALateSaveToADeletedVolumeUntilTheRecordPassesTheGrace(t *testing.T) {
	t.Parallel()
	store, b := newObjectBackedStore(t)
	id, err := store.Create(t.Context(), CreateOptions{Name: "v", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vol := storedVolume(t, store, id)
	saveToVolume(t, b.stored, vol, map[string]string{"a.txt": "data"})
	if err := store.Delete(t.Context(), id, CallerHuman); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	saveToVolume(t, b.stored, vol, map[string]string{"late.txt": "late"})

	if _, err := store.CleanupExpired(t.Context()); err != nil {
		t.Fatalf("CleanupExpired: %v", err)
	}
	if got := restoredFiles(t, b.stored, vol); len(got) != 0 {
		t.Errorf("files of a save that landed after the delete, after the sweep = %v, want none", got)
	}
	if n := pendingDeletionCount(t, store); n != 1 {
		t.Errorf("deletion records within the grace = %d, want 1", n)
	}

	recordDeletionsAsOlderThanTheSweepGrace(t, store)
	if _, err := store.CleanupExpired(t.Context()); err != nil {
		t.Fatalf("CleanupExpired past the grace: %v", err)
	}
	if n := pendingDeletionCount(t, store); n != 0 {
		t.Errorf("deletion records past the grace = %d, want 0", n)
	}
}

func TestDirectorySizeRefreshPreservesObjectVolumeUsage(t *testing.T) {
	t.Parallel()
	b := newBucket(t)
	root, databaseURL := t.TempDir(), cloneVolumeListDatabase(t)
	objectStore := openObjectBackedStore(t, root, databaseURL, b.stored)
	directoryStore, err := OpenFilesystemStore(t.Context(), FilesystemConfig{Root: root, DatabaseURL: databaseURL})
	if err != nil {
		t.Fatalf("OpenFilesystemStore for directories: %v", err)
	}
	t.Cleanup(func() { _ = directoryStore.Close() })
	id, err := objectStore.Create(t.Context(), CreateOptions{Name: "work", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vol := storedVolume(t, objectStore, id)
	if err := objectStore.RecordSavedSize(t.Context(), id, vol.Generation, 1, 400); err != nil {
		t.Fatalf("RecordSavedSize: %v", err)
	}

	if count, err := directoryStore.RefreshAllSizes(t.Context()); err != nil || count != 0 {
		t.Errorf("RefreshAllSizes = %d, %v, want 0, nil", count, err)
	}
	if size, err := directoryStore.RefreshSize(t.Context(), id); err != nil || size != 400 {
		t.Errorf("RefreshSize = %d, %v, want 400, nil", size, err)
	}
	if usage, err := objectStore.UserUsage(t.Context(), "u"); err != nil || usage != 400 {
		t.Errorf("UserUsage = %d, %v, want 400, nil", usage, err)
	}
}

func interruptFilesystemBucket(t *testing.T, root string) func() {
	t.Helper()
	saved := root + ".offline"
	if err := os.Rename(root, saved); err != nil {
		t.Fatalf("rename bucket root: %v", err)
	}
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatalf("block bucket access: %v", err)
	}
	return func() {
		if err := os.Remove(root); err != nil {
			t.Fatalf("remove bucket blocker: %v", err)
		}
		if err := os.Rename(saved, root); err != nil {
			t.Fatalf("restore bucket root: %v", err)
		}
	}
}

func TestObjectBackedStoreRetriesDeletionAfterGraceWhenBucketRecovers(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "bucket")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("create bucket root: %v", err)
	}
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(root)))
	store := openObjectBackedStore(t, t.TempDir(), cloneVolumeListDatabase(t), objects)
	id, err := store.Create(t.Context(), CreateOptions{Name: "work", UserID: "u", CreatorType: CallerHuman})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	vol := storedVolume(t, store, id)
	saveToVolume(t, objects, vol, map[string]string{"a.txt": "data"})
	recoverBucket := interruptFilesystemBucket(t, root)
	if err := store.Delete(t.Context(), id, CallerHuman); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	recordDeletionsAsOlderThanTheSweepGrace(t, store)

	if _, err := store.CleanupExpired(t.Context()); !errors.Is(err, ErrStoreUnavailable) {
		t.Errorf("CleanupExpired while the bucket is unavailable = %v, want ErrStoreUnavailable", err)
	}
	recoverBucket()
	if _, err := store.CleanupExpired(t.Context()); err != nil {
		t.Fatalf("CleanupExpired after the bucket recovers: %v", err)
	}
	if files := restoredFiles(t, objects, vol); len(files) != 0 {
		t.Errorf("Restore after the retry = %v, want no files", files)
	}
	if count := pendingDeletionCount(t, store); count != 0 {
		t.Errorf("pending deletions after the retry = %d, want 0", count)
	}
}

func TestObjectBackedStoreRecordsCleanupWhenTheSeedAndDeleteFail(t *testing.T) {
	t.Parallel()
	root := filepath.Join(t.TempDir(), "unavailable")
	if err := os.WriteFile(root, nil, 0o600); err != nil {
		t.Fatalf("block bucket access: %v", err)
	}
	objects := objectvol.New(objectstore.NewStore(objectstore.NewFilesystemClient(root)))
	store := openObjectBackedStore(t, t.TempDir(), cloneVolumeListDatabase(t), objects)
	src := makeSizedSource(t, "seed", 300)

	_, err := store.Create(t.Context(), CreateOptions{Name: "work", UserID: "u", CreatorType: CallerHuman, CopyFromPath: src})
	if !errors.Is(err, ErrStoreUnavailable) {
		t.Fatalf("Create = %v, want ErrStoreUnavailable", err)
	}
	if count := pendingDeletionCount(t, store); count != 1 {
		t.Errorf("pending deletions after a failed seed = %d, want 1", count)
	}
}
