// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package volume

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type DirectoryStore struct {
	root        string
	logger      *slog.Logger
	lockMutexes sync.Map
}

func (s *DirectoryStore) Root() string { return s.root }

func NewDirectoryStore(root string, logger *slog.Logger) (*DirectoryStore, error) {
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("create volume root %s: %w", root, err)
	}
	return &DirectoryStore{root: root, logger: logger}, nil
}

func (s *DirectoryStore) Close() error { return nil }

func (s *DirectoryStore) Create(_ context.Context, _ CreateOptions) (string, error) {
	return "", fmt.Errorf("DirectoryStore does not support Create (volumes are created by the agent)")
}

func (s *DirectoryStore) Get(_ context.Context, _ string) (*Volume, error) {
	return nil, fmt.Errorf("DirectoryStore does not support Get")
}

func (s *DirectoryStore) List(_ context.Context, _ string, _ ListFilter) ([]*Volume, error) {
	return nil, fmt.Errorf("DirectoryStore does not support List")
}

func (s *DirectoryStore) Delete(_ context.Context, _ string, _ CallerType) error {
	return fmt.Errorf("DirectoryStore does not support Delete")
}

func (s *DirectoryStore) RemoveIfExpired(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (s *DirectoryStore) AcquireWriteLock(_ context.Context, id string, holder string, maxDuration time.Duration) error {
	if err := validateOptID(id); err != nil {
		return ErrNotFound
	}
	mu := s.volumeMutex(id)
	mu.Lock()
	defer mu.Unlock()

	lockPath := s.lockPath(id)
	content := []byte(fmt.Sprintf("%s\n%d", holder, time.Now().Add(maxDuration).Unix()))

	for range lockAcquireAttempts {
		created, err := createLockFile(lockPath, content)
		if err != nil {
			return fmt.Errorf(acquireWriteLockFailed, err)
		}
		if created {
			removeExpiredRetiredLocks(lockPath)
			return nil
		}
		current, err := os.ReadFile(lockPath)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf(acquireWriteLockFailed, err)
		}
		existingHolder, until, parsed := parseLockFile(current)
		if parsed && time.Now().Before(until) {
			return &LockError{VolumeID: id, Holder: existingHolder, Until: until}
		}
		if !parsed && lockFileYoungerThan(lockPath, lockWriteGrace) {
			return &LockError{VolumeID: id, Holder: unknownLockHolder, Until: time.Now().Add(lockWriteGrace)}
		}
		if err := retireExpiredLockFile(lockPath, current); errors.Is(err, errLockTakenDuringTakeover) {
			return &LockError{VolumeID: id, Holder: unknownLockHolder, Until: time.Now().Add(lockWriteGrace)}
		} else if err != nil {
			return fmt.Errorf(acquireWriteLockFailed, err)
		}
	}
	return &LockError{VolumeID: id, Holder: unknownLockHolder, Until: time.Now()}
}

func (s *DirectoryStore) ReleaseWriteLock(_ context.Context, id string, holder string) error {
	if err := validateOptID(id); err != nil {
		return ErrNotFound
	}
	mu := s.volumeMutex(id)
	mu.Lock()
	defer mu.Unlock()

	lockPath := s.lockPath(id)
	current, err := os.ReadFile(lockPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("release write lock: %w", err)
	}
	existingHolder, until, parsed := parseLockFile(current)
	if !parsed {
		return nil
	}
	if existingHolder != holder && time.Now().Before(until) {
		return ErrNotLockHolder
	}
	if err := retireExpiredLockFile(lockPath, current); err != nil {
		return fmt.Errorf("release write lock: %w", err)
	}
	return nil
}

const (
	lockAcquireAttempts    = 3
	acquireWriteLockFailed = "acquire write lock: %w"
	lockWriteGrace         = 10 * time.Second
	unknownLockHolder      = "<unknown>"
)

func createLockFile(path string, content []byte) (bool, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, writeErr := f.Write(content)
	if closeErr := f.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr != nil {
		_ = os.Remove(path)
		return false, writeErr
	}
	return true, nil
}

func parseLockFile(data []byte) (holder string, until time.Time, ok bool) {
	holder, expiry, found := strings.Cut(string(data), "\n")
	if !found || holder == "" {
		return "", time.Time{}, false
	}
	expiryUnix, err := strconv.ParseInt(strings.TrimSpace(expiry), 10, 64)
	if err != nil {
		return "", time.Time{}, false
	}
	return holder, time.Unix(expiryUnix, 0), true
}

func lockFileYoungerThan(path string, age time.Duration) bool {
	info, err := os.Stat(path)
	return err == nil && time.Since(info.ModTime()) < age
}

var (
	errLockTakenDuringTakeover = errors.New("another writer took the lock while a live lock was being put back")
	renameLockFile             = os.Rename
)

func retireExpiredLockFile(path string, expired []byte) error {
	host, _ := os.Hostname()
	retired := fmt.Sprintf("%s.retired.%s.%d.%d", path, host, os.Getpid(), time.Now().UnixNano())
	if err := renameLockFile(path, retired); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	moved, err := os.ReadFile(retired)
	if err == nil && !bytes.Equal(moved, expired) {
		restored, restoreErr := createLockFile(path, moved)
		if restoreErr != nil {
			return restoreErr
		}
		if !restored {
			return errLockTakenDuringTakeover
		}
	}
	if err := os.Remove(retired); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func removeExpiredRetiredLocks(lockPath string) {
	leftovers, err := filepath.Glob(lockPath + ".retired.*")
	if err != nil {
		return
	}
	for _, path := range leftovers {
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		if _, until, parsed := parseLockFile(data); parsed && time.Now().Before(until) {
			continue
		}
		_ = os.Remove(path)
	}
}

func (s *DirectoryStore) volumeMutex(id string) *sync.Mutex {
	if m, ok := s.lockMutexes.Load(id); ok {
		return m.(*sync.Mutex)
	}
	m, _ := s.lockMutexes.LoadOrStore(id, &sync.Mutex{})
	return m.(*sync.Mutex)
}

func (s *DirectoryStore) RecordAccess(_ context.Context, _ string) error {
	return nil
}

func (s *DirectoryStore) Resolve(_ context.Context, id string) (string, error) {
	if err := validateOptID(id); err != nil {
		return "", ErrNotFound
	}
	volumeDir := filepath.Join(s.root, id)

	if sc, err := readSidecar(volumeDir); err != nil {
		return "", err
	} else if sc != nil && sc.Linked {
		target := sc.ExternalPathContainer
		if target == "" {
			return "", fmt.Errorf("linked volume %s has no container-view path (container.host_mount_scope may be unset or path is outside the scope)", id)
		}
		if _, err := os.Stat(target); err != nil {
			if os.IsNotExist(err) {
				return "", fmt.Errorf("linked volume %s: container path %s not visible inside the STR container — confirm container.host_mount_scope covers the host path", id, target)
			}
			return "", fmt.Errorf("stat linked volume %s container path %s: %w", id, target, err)
		}
		return target, nil
	}

	dp := filepath.Join(volumeDir, "data")
	if _, err := os.Stat(dp); err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("stat volume %s: %w", id, err)
	}
	return dp, nil
}

func (s *DirectoryStore) CleanupExpired(_ context.Context) ([]*Volume, error) {
	return nil, nil
}

func (s *DirectoryStore) AssociateSession(_ context.Context, _ string, _ string) error {
	return nil
}

func (s *DirectoryStore) ListSessionVolumes(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (s *DirectoryStore) UserUsage(_ context.Context, _ string) (int64, error) {
	return 0, nil
}

func (s *DirectoryStore) RefreshSize(_ context.Context, _ string) (int64, error) {
	return 0, nil
}

func (s *DirectoryStore) RefreshAllSizes(_ context.Context) (int, error) {
	return 0, nil
}

func (s *DirectoryStore) PerUserQuotaBytes() int64 { return 0 }

func (s *DirectoryStore) lockPath(id string) string {
	return filepath.Join(s.root, id, ".lock")
}
