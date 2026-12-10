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
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func newTestDirStore(t *testing.T) (*DirectoryStore, string) {
	t.Helper()
	root := t.TempDir()
	store, err := NewDirectoryStore(root, nil)
	if err != nil {
		t.Fatalf("NewDirectoryStore: %v", err)
	}
	id := "vol-1"
	if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
		t.Fatalf("mkdir vol dir: %v", err)
	}
	return store, id
}

func TestDirectoryStore_AcquireWriteLock_NoTOCTOU(t *testing.T) {
	t.Parallel()
	store, id := newTestDirStore(t)
	ctx := context.Background()

	const goroutines = 100
	var success atomic.Int32
	var locked atomic.Int32
	var start sync.WaitGroup
	var done sync.WaitGroup
	start.Add(1)

	for i := range goroutines {
		done.Add(1)
		go func(holder int) {
			defer done.Done()
			start.Wait()
			err := store.AcquireWriteLock(ctx, id, "h-"+strconv.Itoa(holder), time.Hour)
			if err == nil {
				success.Add(1)
				return
			}
			if _, ok := errors.AsType[*LockError](err); ok {
				locked.Add(1)
				return
			}
			t.Errorf("unexpected error: %v", err)
		}(i)
	}
	start.Done()
	done.Wait()

	if success.Load() != 1 {
		t.Errorf("exactly 1 goroutine should acquire the lock, got %d", success.Load())
	}
	if locked.Load() != goroutines-1 {
		t.Errorf("expected %d LockError, got %d", goroutines-1, locked.Load())
	}
}

func TestDirectoryStore_AcquireRelease_Cycle(t *testing.T) {
	t.Parallel()
	store, id := newTestDirStore(t)
	ctx := context.Background()

	if err := store.AcquireWriteLock(ctx, id, "h1", time.Hour); err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	if err := store.AcquireWriteLock(ctx, id, "h2", time.Hour); err == nil {
		t.Fatal("second acquire should have failed while first holds the lock")
	}
	if err := store.ReleaseWriteLock(ctx, id, "h1"); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := store.AcquireWriteLock(ctx, id, "h2", time.Hour); err != nil {
		t.Fatalf("re-acquire after release: %v", err)
	}
}

func TestDirectoryStore_DifferentVolumesDontBlock(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := NewDirectoryStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"vol-a", "vol-b"} {
		if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	if err := store.AcquireWriteLock(ctx, "vol-a", "h", time.Hour); err != nil {
		t.Fatalf("acquire vol-a: %v", err)
	}
	if err := store.AcquireWriteLock(ctx, "vol-b", "h", time.Hour); err != nil {
		t.Fatalf("acquire vol-b should not be blocked by vol-a lock: %v", err)
	}
}

func TestDirectoryStore_AcquireWriteLock_OneWinnerAcrossTwoStoresOnOneRoot(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	const id = "vol-1"
	if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
		t.Fatalf("mkdir vol dir: %v", err)
	}
	stores := make([]*DirectoryStore, 2)
	for i := range stores {
		store, err := NewDirectoryStore(root, nil)
		if err != nil {
			t.Fatalf("NewDirectoryStore: %v", err)
		}
		stores[i] = store
	}

	const contenders = 100
	var acquired, refused atomic.Int32
	var start, done sync.WaitGroup
	start.Add(1)
	for i := range contenders {
		done.Add(1)
		go func(n int) {
			defer done.Done()
			start.Wait()
			err := stores[n%len(stores)].AcquireWriteLock(context.Background(), id, "h-"+strconv.Itoa(n), time.Hour)
			if err == nil {
				acquired.Add(1)
				return
			}
			if errors.Is(err, ErrLocked) {
				refused.Add(1)
				return
			}
			t.Errorf("AcquireWriteLock(%q, h-%d) = %v, want nil or ErrLocked", id, n, err)
		}(i)
	}
	start.Done()
	done.Wait()

	if got := acquired.Load(); got != 1 {
		t.Errorf("AcquireWriteLock from %d contenders on two stores: %d acquired, want 1", contenders, got)
	}
	if got := refused.Load(); got != contenders-1 {
		t.Errorf("AcquireWriteLock from %d contenders on two stores: %d refused, want %d", contenders, got, contenders-1)
	}
}

const (
	lockHeldByH1Until2100    = "h1\n4102444800"
	lockHeldByH1Until2000    = "h1\n946684800"
	lockFileWithoutExpiry    = "h1"
	lockFileWrittenIn2100    = 4102444800
	lockFileWrittenIn2000    = 946684800
	holderRecordedAfterTaken = "h2"
)

func TestDirectoryStore_AcquireWriteLock_AgainstExistingLockFile(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		lockFile       string
		writtenUnix    int64
		wantRefusedFor string
		wantFileHolder string
	}{
		{name: "unexpired lock of another holder is refused and kept", lockFile: lockHeldByH1Until2100, writtenUnix: lockFileWrittenIn2000, wantRefusedFor: "h1", wantFileHolder: "h1"},
		{name: "expired lock of another holder is taken over", lockFile: lockHeldByH1Until2000, writtenUnix: lockFileWrittenIn2000, wantRefusedFor: "", wantFileHolder: holderRecordedAfterTaken},
		{name: "lock file still being written is refused", lockFile: lockFileWithoutExpiry, writtenUnix: lockFileWrittenIn2100, wantRefusedFor: unknownLockHolder, wantFileHolder: ""},
		{name: "unreadable lock file left long ago is taken over", lockFile: lockFileWithoutExpiry, writtenUnix: lockFileWrittenIn2000, wantRefusedFor: "", wantFileHolder: holderRecordedAfterTaken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store, id := newTestDirStore(t)
			lockPath := store.lockPath(id)
			if err := os.WriteFile(lockPath, []byte(tt.lockFile), 0o600); err != nil {
				t.Fatalf("write lock file: %v", err)
			}
			written := time.Unix(tt.writtenUnix, 0)
			if err := os.Chtimes(lockPath, written, written); err != nil {
				t.Fatalf("set lock file time: %v", err)
			}

			err := store.AcquireWriteLock(context.Background(), id, "h2", time.Hour)

			gotRefusedFor := ""
			if lockErr, ok := errors.AsType[*LockError](err); ok {
				gotRefusedFor = lockErr.Holder
			} else if err != nil {
				t.Fatalf("AcquireWriteLock(%q, h2) = %v, want nil or *LockError", id, err)
			}
			if gotRefusedFor != tt.wantRefusedFor {
				t.Errorf("AcquireWriteLock(%q, h2) refused for holder %q, want %q", id, gotRefusedFor, tt.wantRefusedFor)
			}
			data, readErr := os.ReadFile(lockPath)
			if readErr != nil {
				t.Fatalf("read lock file: %v", readErr)
			}
			gotFileHolder, _, _ := parseLockFile(data)
			if gotFileHolder != tt.wantFileHolder {
				t.Errorf("lock file after AcquireWriteLock(%q, h2) names holder %q, want %q", id, gotFileHolder, tt.wantFileHolder)
			}
		})
	}
}

func TestDirectoryStore_ReleaseWriteLock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		lockFile     string
		releasedBy   string
		wantErr      error
		wantLockFile string
	}{
		{name: "holder releases its own lock", lockFile: lockHeldByH1Until2100, releasedBy: "h1", wantErr: nil, wantLockFile: ""},
		{name: "another holder cannot release an unexpired lock", lockFile: lockHeldByH1Until2100, releasedBy: "h2", wantErr: ErrNotLockHolder, wantLockFile: lockHeldByH1Until2100},
		{name: "another holder clears an expired lock", lockFile: lockHeldByH1Until2000, releasedBy: "h2", wantErr: nil, wantLockFile: ""},
		{name: "lock file still being written is left alone", lockFile: lockFileWithoutExpiry, releasedBy: "h2", wantErr: nil, wantLockFile: lockFileWithoutExpiry},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			store, id := newTestDirStore(t)
			lockPath := store.lockPath(id)
			if err := os.WriteFile(lockPath, []byte(tt.lockFile), 0o600); err != nil {
				t.Fatalf("write lock file: %v", err)
			}

			err := store.ReleaseWriteLock(context.Background(), id, tt.releasedBy)

			if !errors.Is(err, tt.wantErr) {
				t.Errorf("ReleaseWriteLock(%q, %q) = %v, want %v", id, tt.releasedBy, err, tt.wantErr)
			}
			data, readErr := os.ReadFile(lockPath)
			if readErr != nil && !errors.Is(readErr, os.ErrNotExist) {
				t.Fatalf("read lock file: %v", readErr)
			}
			if got := string(data); got != tt.wantLockFile {
				t.Errorf("lock file after ReleaseWriteLock(%q, %q) = %q, want %q", id, tt.releasedBy, got, tt.wantLockFile)
			}
		})
	}
}

func TestDirectoryStore_ReleaseWriteLock_WithoutLockFile(t *testing.T) {
	t.Parallel()
	store, id := newTestDirStore(t)

	if err := store.ReleaseWriteLock(context.Background(), id, "h1"); err != nil {
		t.Errorf("ReleaseWriteLock(%q, h1) with no lock file = %v, want nil", id, err)
	}
	if _, err := os.Stat(store.lockPath(id)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("lock file after ReleaseWriteLock(%q, h1) with no lock file: stat = %v, want not exist", id, err)
	}
}

func TestRetireExpiredLockFile_PutsBackALockThatReplacedTheExpiredOne(t *testing.T) {
	t.Parallel()
	store, id := newTestDirStore(t)
	lockPath := store.lockPath(id)
	if err := os.WriteFile(lockPath, []byte(lockHeldByH1Until2100), 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}

	if err := retireExpiredLockFile(lockPath, []byte(lockHeldByH1Until2000)); err != nil {
		t.Fatalf("retireExpiredLockFile = %v, want nil", err)
	}

	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	if got := string(data); got != lockHeldByH1Until2100 {
		t.Errorf("lock file after retireExpiredLockFile of a newer lock = %q, want %q", got, lockHeldByH1Until2100)
	}
	entries, err := os.ReadDir(filepath.Dir(lockPath))
	if err != nil {
		t.Fatalf("read volume dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("volume dir after retireExpiredLockFile holds %d entries, want 1 (the lock file only)", len(entries))
	}
}

func TestRetireExpiredLockFile_KeepsTheMovedLockWhenAnotherWriterTookThePath(t *testing.T) {
	store, id := newTestDirStore(t)
	lockPath := store.lockPath(id)
	if err := os.WriteFile(lockPath, []byte(lockHeldByH1Until2100), 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	const takenBy = "h3\n4102444800"
	renameLockFile = func(from, to string) error {
		if err := os.Rename(from, to); err != nil {
			return err
		}
		return os.WriteFile(from, []byte(takenBy), 0o600)
	}
	t.Cleanup(func() { renameLockFile = os.Rename })

	err := retireExpiredLockFile(lockPath, []byte(lockHeldByH1Until2000))

	if !errors.Is(err, errLockTakenDuringTakeover) {
		t.Fatalf("retireExpiredLockFile = %v, want errLockTakenDuringTakeover", err)
	}
	contents := map[string]string{}
	entries, readErr := os.ReadDir(filepath.Dir(lockPath))
	if readErr != nil {
		t.Fatalf("read volume dir: %v", readErr)
	}
	for _, e := range entries {
		data, fileErr := os.ReadFile(filepath.Join(filepath.Dir(lockPath), e.Name()))
		if fileErr != nil {
			t.Fatalf("read %q: %v", e.Name(), fileErr)
		}
		contents[string(data)] = e.Name()
	}
	if _, kept := contents[lockHeldByH1Until2100]; !kept || contents[takenBy] != filepath.Base(lockPath) {
		t.Errorf("volume dir after a lost put-back = %v, want the moved lock kept and the new writer's lock at the lock path", contents)
	}
}

func TestDirectoryStore_AcquireWriteLock_RemovesExpiredLeftoverRetiredLocks(t *testing.T) {
	t.Parallel()
	store, id := newTestDirStore(t)
	lockPath := store.lockPath(id)
	expired, live := lockPath+".retired.host.1.1", lockPath+".retired.host.1.2"
	if err := os.WriteFile(expired, []byte(lockHeldByH1Until2000), 0o600); err != nil {
		t.Fatalf("write %q: %v", expired, err)
	}
	if err := os.WriteFile(live, []byte(lockHeldByH1Until2100), 0o600); err != nil {
		t.Fatalf("write %q: %v", live, err)
	}

	if err := store.AcquireWriteLock(context.Background(), id, "h2", time.Minute); err != nil {
		t.Fatalf("AcquireWriteLock(%q, h2) = %v, want nil", id, err)
	}

	left := map[string]bool{}
	for _, path := range []string{expired, live} {
		_, err := os.Stat(path)
		left[filepath.Base(path)] = err == nil
	}
	want := map[string]bool{filepath.Base(expired): false, filepath.Base(live): true}
	if diff := cmp.Diff(want, left); diff != "" {
		t.Errorf("retired lock files left after acquiring mismatch (-want +got):\n%s", diff)
	}
}

func TestDirectoryStore_RejectsTraversalIDs(t *testing.T) {
	t.Parallel()
	store, _ := newTestDirStore(t)
	ctx := context.Background()

	for _, badID := range []string{
		"../../etc",
		"vol-bad/slash",
		"vol-bad.dots",
		"\x00null-byte",
		"x",
	} {
		t.Run(badID, func(t *testing.T) {
			t.Parallel()
			if _, err := store.Resolve(ctx, badID); !errors.Is(err, ErrNotFound) {
				t.Fatalf("Resolve(%q) = %v, want ErrNotFound", badID, err)
			}
			if err := store.AcquireWriteLock(ctx, badID, "holder", time.Minute); !errors.Is(err, ErrNotFound) {
				t.Fatalf("AcquireWriteLock(%q) = %v, want ErrNotFound", badID, err)
			}
			if err := store.ReleaseWriteLock(ctx, badID, "holder"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("ReleaseWriteLock(%q) = %v, want ErrNotFound", badID, err)
			}
		})
	}
}

func TestDirectoryStore_NoOpServiceMethods(t *testing.T) {
	t.Parallel()
	store, _ := newTestDirStore(t)
	ctx := context.Background()

	if removed, err := store.CleanupExpired(ctx); len(removed) != 0 || err != nil {
		t.Errorf("CleanupExpired = (%v, %v), want (none, nil)", removed, err)
	}
	if err := store.AssociateSession(ctx, "vol-1", "session-1"); err != nil {
		t.Errorf("AssociateSession: %v", err)
	}
	if ids, err := store.ListSessionVolumes(ctx, "session-1"); ids != nil || err != nil {
		t.Errorf("ListSessionVolumes = (%v, %v), want (nil, nil)", ids, err)
	}
	if n, err := store.UserUsage(ctx, "u"); n != 0 || err != nil {
		t.Errorf("UserUsage = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := store.RefreshSize(ctx, "vol-1"); n != 0 || err != nil {
		t.Errorf("RefreshSize = (%d, %v), want (0, nil)", n, err)
	}
	if n, err := store.RefreshAllSizes(ctx); n != 0 || err != nil {
		t.Errorf("RefreshAllSizes = (%d, %v), want (0, nil)", n, err)
	}
	if q := store.PerUserQuotaBytes(); q != 0 {
		t.Errorf("PerUserQuotaBytes = %d, want 0 (no quota on STR-side store)", q)
	}

	if _, err := store.Create(ctx, CreateOptions{}); err == nil {
		t.Error("Create on DirectoryStore must error — host-side FilesystemStore owns Creates")
	}
	if err := store.Delete(ctx, "vol-1", CallerHuman); err == nil {
		t.Error("Delete on DirectoryStore must error — host-side FilesystemStore owns Deletes")
	}

	if v, err := store.Get(ctx, "vol-1"); v != nil || err == nil {
		t.Errorf("Get on DirectoryStore must error, got (%v, %v)", v, err)
	}
	if vs, err := store.List(ctx, "u", ListFilter{}); vs != nil || err == nil {
		t.Errorf("List on DirectoryStore must error, got (%v, %v)", vs, err)
	}
}

func TestDirectoryStore_Resolve_MissingManagedVolumeReturnsNotFound(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store, err := NewDirectoryStore(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve(context.Background(), "vol-deadbeefdeadbeef"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Resolve = %v, want ErrNotFound", err)
	}
}

func TestDirectoryStore_ReleaseWriteLock_KeepsALockAnotherWriterTookAfterTheRead(t *testing.T) {
	store, id := newTestDirStore(t)
	lockPath := store.lockPath(id)
	if err := os.WriteFile(lockPath, []byte(lockHeldByH1Until2000), 0o600); err != nil {
		t.Fatalf("write lock file: %v", err)
	}
	const takenBy = "h3\n4102444800"
	renameLockFile = func(from, to string) error {
		if err := os.WriteFile(from, []byte(takenBy), 0o600); err != nil {
			return err
		}
		return os.Rename(from, to)
	}
	t.Cleanup(func() { renameLockFile = os.Rename })

	if err := store.ReleaseWriteLock(context.Background(), id, "h1"); err != nil {
		t.Fatalf("ReleaseWriteLock(%q, h1) = %v, want nil", id, err)
	}

	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatalf("read lock file after release: %v", err)
	}
	if got := string(data); got != takenBy {
		t.Errorf("lock file after h1 released its expired lock while h3 took it = %q, want %q", got, takenBy)
	}
}
