// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"

	"golang.org/x/sync/errgroup"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

const (
	dirPerm        fs.FileMode = 0o700
	filePerm       fs.FileMode = 0o600
	executablePerm fs.FileMode = 0o700
)

func (s *Store) Restore(ctx context.Context, vol Volume, dir string, limits Limits) (Manifest, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return Manifest{}, err
	}
	limits = limits.withDefaults()
	if mkErr := os.MkdirAll(dir, dirPerm); mkErr != nil {
		return Manifest{}, fmt.Errorf("create volume folder: %w", mkErr)
	}
	m, err := s.readLatestManifest(ctx, prefix)
	if err != nil {
		return Manifest{}, err
	}
	if pathErr := checkManifestPaths(m.Files); pathErr != nil {
		return Manifest{}, pathErr
	}
	if limitErr := checkLimits(m.Files, limits); limitErr != nil {
		return Manifest{}, limitErr
	}
	if len(m.Files) == 0 {
		return m, nil
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return Manifest{}, fmt.Errorf("open volume folder: %w", err)
	}
	defer func() { _ = root.Close() }()

	paths := slices.Sorted(maps.Keys(m.Files))
	for _, p := range paths {
		if parent := path.Dir(p); parent != "." {
			if err := root.MkdirAll(parent, dirPerm); err != nil {
				return Manifest{}, fmt.Errorf("create folder for %q: %w", p, err)
			}
		}
	}

	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(transferWorkers)
	for _, p := range paths {
		group.Go(func() error {
			return s.restoreFile(groupCtx, root, prefix, p, m.Files[p])
		})
	}
	if err := group.Wait(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func checkLimits(files map[string]FileEntry, limits Limits) error {
	total := totalBytes(files)
	if len(files) > limits.MaxFiles || total > limits.MaxBytes {
		return &LimitError{Files: len(files), Bytes: total, Limits: limits}
	}
	return nil
}

func (s *Store) restoreFile(ctx context.Context, root *os.Root, prefix, p string, entry FileEntry) (err error) {
	perm := filePerm
	if entry.Executable {
		perm = executablePerm
	}
	out, err := root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create %q: %w", p, err)
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close %q: %w", p, closeErr)
		}
	}()
	rc, err := s.objects.Get(ctx, blobKey(prefix, entry.SHA256))
	if objectstore.IsNotFound(err) {
		return &CorruptBlobError{Path: p}
	}
	if err != nil {
		return storeFailure("download volume content", err)
	}
	defer func() { _ = rc.Close() }()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(rc, entry.Size+1))
	if err != nil {
		return fmt.Errorf("download %q: %w", p, err)
	}
	if n != entry.Size || hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
		return &CorruptBlobError{Path: p}
	}
	return nil
}
