// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

type SaveStatus string

const (
	SaveStatusSaved     SaveStatus = "saved"
	SaveStatusUnchanged SaveStatus = "unchanged"
)

type SaveOptions struct {
	WriterKey      string
	Limits         Limits
	MaxGrowthBytes *int64
	Redelivered    bool
	SnapshotDir    string
}

type SaveResult struct {
	Manifest     int64
	Status       SaveStatus
	TotalBytes   int64
	Changed      int
	Uploaded     int
	Merged       bool
	PruneError   error
	CleanupError error
}

func (s *Store) Save(ctx context.Context, vol Volume, dir string, base Manifest, opts SaveOptions) (SaveResult, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return SaveResult{}, fmt.Errorf("open volume folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	return s.SaveRoot(ctx, vol, root, base, opts)
}

func (s *Store) SaveRoot(ctx context.Context, vol Volume, root *os.Root, base Manifest, opts SaveOptions) (SaveResult, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return SaveResult{}, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return SaveResult{}, ctxErr
	}
	if base.Files == nil {
		base.Files = map[string]FileEntry{}
	}
	w := writer{writerKey: opts.WriterKey, attemptKey: rand.Text()}
	replay, found, err := s.previousSave(ctx, prefix, base, w, opts.Redelivered)
	if err != nil || found {
		return replay, err
	}
	limits := opts.Limits.withDefaults()
	local, err := scanFolder(ctx, root, limits)
	if err != nil {
		return SaveResult{}, err
	}
	changes := diffFiles(base.Files, local)
	if len(changes) == 0 {
		return SaveResult{Manifest: base.Number, Status: SaveStatusUnchanged, TotalBytes: totalBytes(base.Files)}, nil
	}
	if growth := growthBytes(base.Files, changes); opts.MaxGrowthBytes != nil && growth > *opts.MaxGrowthBytes {
		return SaveResult{}, &QuotaError{GrowthBytes: growth, LeftBytes: *opts.MaxGrowthBytes}
	}
	uploaded, cleanupErr, err := s.uploadChanged(ctx, prefix, root, changes, opts.SnapshotDir)
	if err != nil {
		return SaveResult{}, withCleanupError(err, cleanupErr)
	}
	lastErr := ErrContended
	for range maxCommitAttempts {
		result, committed, err := s.commit(ctx, prefix, base, changes, w, limits)
		if unconfirmed, ok := errors.AsType[*unconfirmedWriteError](err); ok {
			lastErr = unconfirmed.err
			continue
		}
		if err != nil {
			return SaveResult{}, withCleanupError(err, cleanupErr)
		}
		if committed {
			result.Uploaded = uploaded
			result.CleanupError = cleanupErr
			return result, nil
		}
	}
	return SaveResult{}, withCleanupError(lastErr, cleanupErr)
}

type unconfirmedWriteError struct {
	err error
}

func (e *unconfirmedWriteError) Error() string { return e.err.Error() }

func (e *unconfirmedWriteError) Unwrap() error { return e.err }

type writer struct {
	writerKey  string
	attemptKey string
}

func (w writer) wrote(m Manifest) bool {
	return m.AttemptKey == w.attemptKey || w.writerKey != "" &&
		(m.WriterKey == w.writerKey || strings.HasPrefix(m.WriterKey, w.writerKey+"/"))
}

func (s *Store) previousSave(ctx context.Context, prefix string, base Manifest, w writer, redelivered bool) (SaveResult, bool, error) {
	if w.writerKey == "" || base.Number == 0 {
		return SaveResult{}, false, nil
	}
	current := base
	oldest := max(1, base.Number-keptManifests+1)
	for {
		if w.wrote(current) {
			return SaveResult{Manifest: current.Number, Status: SaveStatusSaved, TotalBytes: current.TotalBytes}, true, nil
		}
		if !redelivered || current.Number <= oldest {
			return SaveResult{}, false, nil
		}
		prior, err := s.readManifest(ctx, prefix, current.Number-1)
		if objectstore.IsNotFound(err) {
			return SaveResult{}, false, nil
		}
		if err != nil {
			return SaveResult{}, false, err
		}
		current = prior
	}
}

func (s *Store) commit(ctx context.Context, prefix string, base Manifest, changes map[string]*FileEntry, w writer, limits Limits) (SaveResult, bool, error) {
	latest, err := s.latestManifest(ctx, prefix)
	if err != nil {
		return SaveResult{}, false, err
	}
	if latest < base.Number {
		return SaveResult{}, false, ErrVolumeDeleted
	}
	current := base
	for n := base.Number + 1; n <= latest; n++ {
		m, err := s.readManifest(ctx, prefix, n)
		if objectstore.IsNotFound(err) {
			return SaveResult{}, false, ErrBaseTooOld
		}
		if err != nil {
			return SaveResult{}, false, err
		}
		if w.wrote(m) {
			return SaveResult{Manifest: n, Status: SaveStatusSaved, TotalBytes: m.TotalBytes, Changed: len(changes)}, true, nil
		}
		current = m
	}
	if conflicts := conflictingPaths(base.Files, current.Files, changes); len(conflicts) > 0 {
		return SaveResult{}, false, &ConflictError{Paths: conflicts, Manifest: latest}
	}
	savedAt := time.Now().UTC()
	stampChanges(changes, savedAt)
	files := applyChanges(current.Files, changes)
	if err := checkManifestPaths(files); err != nil {
		return SaveResult{}, false, &ConflictError{Paths: sortedPaths(changes), Manifest: latest, PathError: err}
	}
	if err := checkLimits(files, limits); err != nil {
		return SaveResult{}, false, err
	}
	next := Manifest{
		Format:     manifestFormat,
		Number:     latest + 1,
		Parent:     latest,
		Base:       base.Number,
		WriterKey:  w.writerKey,
		AttemptKey: w.attemptKey,
		CreatedAt:  savedAt,
		TotalBytes: totalBytes(files),
		Files:      files,
	}
	if err := ctx.Err(); err != nil {
		return SaveResult{}, false, err
	}
	writeErr := s.writeManifest(ctx, prefix, next)
	if objectstore.IsAlreadyExists(writeErr) {
		return SaveResult{}, false, nil
	}
	if writeErr != nil {
		if ctx.Err() == nil {
			return SaveResult{}, false, &unconfirmedWriteError{err: writeErr}
		}
		return SaveResult{}, false, writeErr
	}
	result := SaveResult{Manifest: next.Number, Status: SaveStatusSaved, TotalBytes: next.TotalBytes, Changed: len(changes), Merged: latest > base.Number}
	if err := s.pruneManifests(ctx, prefix, next.Number); err != nil {
		result.PruneError = fmt.Errorf("prune volume manifests after writing %d: %w", next.Number, err)
	}
	return result, true, nil
}

func growthBytes(base map[string]FileEntry, changes map[string]*FileEntry) int64 {
	var growth int64
	for p, entry := range changes {
		if entry != nil {
			growth += entry.Size
		}
		growth -= base[p].Size
	}
	return growth
}

func sortedPaths(changes map[string]*FileEntry) []string {
	return slices.Sorted(maps.Keys(changes))
}

func diffFiles(base, local map[string]FileEntry) map[string]*FileEntry {
	changes := map[string]*FileEntry{}
	for p, entry := range local {
		if old, ok := base[p]; !ok || !old.sameContent(entry) {
			changes[p] = &entry
		}
	}
	for p := range base {
		if _, ok := local[p]; !ok {
			changes[p] = nil
		}
	}
	return changes
}

func conflictingPaths(base, current map[string]FileEntry, changes map[string]*FileEntry) []string {
	var conflicts []string
	for p, ours := range changes {
		baseEntry, inBase := base[p]
		theirs, inCurrent := current[p]
		theyChanged := inBase != inCurrent || !baseEntry.sameContent(theirs)
		if !theyChanged {
			continue
		}
		sameOutcome := ours == nil && !inCurrent || ours != nil && inCurrent && ours.sameContent(theirs)
		if !sameOutcome {
			conflicts = append(conflicts, p)
		}
	}
	slices.Sort(conflicts)
	return conflicts
}

func stampChanges(changes map[string]*FileEntry, savedAt time.Time) {
	for _, entry := range changes {
		if entry != nil {
			entry.ModifiedAt = savedAt
		}
	}
}

func applyChanges(current map[string]FileEntry, changes map[string]*FileEntry) map[string]FileEntry {
	next := maps.Clone(current)
	if next == nil {
		next = map[string]FileEntry{}
	}
	for p, entry := range changes {
		if entry == nil {
			delete(next, p)
			continue
		}
		next[p] = *entry
	}
	return next
}

func scanFolder(ctx context.Context, root *os.Root, limits Limits) (map[string]FileEntry, error) {
	files := map[string]FileEntry{}
	var total int64
	walkErr := fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return &UnsafePathError{Path: p, Reason: "symlinks and special files are not saved to a volume"}
		}
		if pathErr := checkRelPath(p); pathErr != nil {
			return pathErr
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if len(files)+1 > limits.MaxFiles || info.Size() > limits.MaxBytes-total {
			return &LimitError{Files: len(files) + 1, Bytes: total + info.Size(), Limits: limits}
		}
		sum, size, err := hashFile(ctx, root, p, limits.MaxBytes-total)
		if err != nil {
			return err
		}
		total += size
		if total > limits.MaxBytes {
			return &LimitError{Files: len(files) + 1, Bytes: total, Limits: limits}
		}
		files[p] = FileEntry{SHA256: sum, Size: size, Executable: info.Mode().Perm()&0o100 != 0}
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	return files, nil
}

func openRegular(root *os.Root, p string) (*os.File, error) {
	f, err := root.Open(filepath.FromSlash(p))
	if err != nil {
		return nil, fmt.Errorf("open %q: %w", p, err)
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat %q: %w", p, err)
	}
	if !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, &UnsafePathError{Path: p, Reason: "symlinks and special files are not saved to a volume"}
	}
	return f, nil
}

func hashFile(ctx context.Context, root *os.Root, p string, remaining int64) (string, int64, error) {
	f, err := openRegular(root, p)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(volumeFileReader{ctx: ctx, file: f}, min(remaining, math.MaxInt64-1)+1))
	if err != nil {
		return "", 0, fmt.Errorf("read %q: %w", p, err)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

type volumeFileReader struct {
	ctx  context.Context
	file *os.File
}

func (r volumeFileReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.file.Read(p)
}

func (s *Store) uploadChanged(ctx context.Context, prefix string, root *os.Root, changes map[string]*FileEntry, snapshotDir string) (int, error, error) {
	bySum := map[string]string{}
	for p, entry := range changes {
		if entry != nil {
			bySum[entry.SHA256] = p
		}
	}
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(transferWorkers)
	var uploaded atomic.Int64
	var cleanupMu sync.Mutex
	var cleanupErr error
	for _, p := range bySum {
		group.Go(func() error {
			did, cleanup, uploadErr := s.uploadBlob(groupCtx, root, prefix, p, *changes[p], snapshotDir)
			if cleanup != nil {
				cleanupMu.Lock()
				if cleanupErr == nil {
					cleanupErr = cleanup
				}
				cleanupMu.Unlock()
			}
			if did {
				uploaded.Add(1)
			}
			return uploadErr
		})
	}
	err := group.Wait()
	return int(uploaded.Load()), cleanupErr, err
}

func stagingKey(prefix string, now time.Time) string {
	return prefix + stagingDir + strconv.FormatInt(now.UnixNano(), 10) + "-" + rand.Text()
}

func (s *Store) uploadBlob(ctx context.Context, root *os.Root, prefix, p string, entry FileEntry, snapshotDir string) (published bool, cleanupErr, err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return false, nil, ctxErr
	}
	key := blobKey(prefix, entry.SHA256)
	fresh, err := s.blobStoredRecently(ctx, prefix, entry.SHA256)
	if err != nil {
		return false, nil, storeFailure("check stored volume content", err)
	}
	if fresh {
		return false, nil, nil
	}
	f, err := openRegular(root, p)
	if err != nil {
		return false, nil, err
	}
	defer func() { _ = f.Close() }()
	snapshot, err := os.CreateTemp(snapshotDir, "sam-volume-blob-*")
	if err != nil {
		return false, nil, fmt.Errorf("create volume upload snapshot: %w", err)
	}
	defer func() {
		cleanupErr = errors.Join(cleanupErr, snapshot.Close(), os.Remove(snapshot.Name()))
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(snapshot, h), io.LimitReader(volumeFileReader{ctx: ctx, file: f}, min(entry.Size, math.MaxInt64-1)+1))
	if err != nil {
		return false, nil, fmt.Errorf("snapshot %q: %w", p, err)
	}
	if n != entry.Size || hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
		return false, nil, &CorruptBlobError{Path: p}
	}

	staged := stagingKey(prefix, time.Now())
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if deleteErr := s.objects.Delete(cleanupCtx, staged); deleteErr != nil && !objectstore.IsNotFound(deleteErr) {
			cleanupErr = fmt.Errorf("remove stage: %w", deleteErr)
		}
	}()
	if err := s.objects.Put(ctx, staged, io.NewSectionReader(snapshot, 0, n)); err != nil {
		return false, nil, storeFailure("upload staged volume content", err)
	}
	if err := s.objects.Copy(ctx, staged, key, nil); err != nil {
		return false, nil, storeFailure("publish volume content", err)
	}
	return true, nil, nil
}

func withCleanupError(err, cleanupErr error) error {
	if cleanupErr == nil {
		return err
	}
	return errors.Join(err, cleanupErr)
}
