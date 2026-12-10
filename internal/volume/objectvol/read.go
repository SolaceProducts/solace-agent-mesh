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
	"fmt"
	"hash"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

const MaxFilePageSize = 1000

type FileInfo struct {
	Path       string
	Size       int64
	SHA256     string
	Executable bool
	ModifiedAt time.Time
}

type FilePage struct {
	Manifest   int64
	TotalFiles int
	TotalBytes int64
	Files      []FileInfo
}

func (s *Store) LatestFiles(ctx context.Context, vol Volume, offset, limit int) (FilePage, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return FilePage{}, err
	}
	m, err := s.readLatestManifest(ctx, prefix)
	if err != nil {
		return FilePage{}, err
	}
	if pathErr := checkManifestPaths(m.Files); pathErr != nil {
		return FilePage{}, pathErr
	}
	if limit <= 0 || limit > MaxFilePageSize {
		limit = MaxFilePageSize
	}
	paths := slices.Sorted(maps.Keys(m.Files))
	start := min(max(offset, 0), len(paths))
	end := min(start+limit, len(paths))
	files := make([]FileInfo, 0, end-start)
	for _, p := range paths[start:end] {
		files = append(files, fileInfo(p, m.Files[p]))
	}
	return FilePage{Manifest: m.Number, TotalFiles: len(paths), TotalBytes: totalBytes(m.Files), Files: files}, nil
}

func (s *Store) OpenFile(ctx context.Context, vol Volume, p string, limits Limits) (io.ReadCloser, FileInfo, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return nil, FileInfo{}, err
	}
	if pathErr := checkRelPath(p); pathErr != nil {
		return nil, FileInfo{}, pathErr
	}
	m, err := s.readLatestManifest(ctx, prefix)
	if err != nil {
		return nil, FileInfo{}, err
	}
	return s.openRecorded(ctx, prefix, p, m, limits)
}

func (s *Store) openRecorded(ctx context.Context, prefix, p string, m Manifest, limits Limits) (io.ReadCloser, FileInfo, error) {
	entry, ok := m.Files[p]
	if !ok {
		return nil, FileInfo{}, fmt.Errorf("%w: %q", ErrFileNotFound, p)
	}
	if !validSum(entry.SHA256) || entry.Size < 0 {
		return nil, FileInfo{}, &CorruptBlobError{Path: p}
	}
	if entry.Size > limits.withDefaults().MaxBytes {
		return nil, FileInfo{}, ErrFileTooLarge
	}
	rc, err := s.objects.Get(ctx, blobKey(prefix, entry.SHA256))
	if objectstore.IsNotFound(err) {
		return nil, FileInfo{}, s.missingContent(ctx, prefix, p)
	}
	if err != nil {
		return nil, FileInfo{}, storeFailure(fmt.Sprintf("open stored content of %q", p), err)
	}
	blob := &verifiedBlob{
		body:  rc,
		hash:  sha256.New(),
		path:  p,
		entry: entry,
	}
	return blob, fileInfo(p, entry), nil
}

func (s *Store) missingContent(ctx context.Context, prefix, p string) error {
	latest, err := s.readLatestManifest(ctx, prefix)
	if err != nil {
		return err
	}
	if _, stillRecorded := latest.Files[p]; !stillRecorded {
		return fmt.Errorf("%w: %q", ErrFileNotFound, p)
	}
	return &CorruptBlobError{Path: p}
}

func fileInfo(p string, entry FileEntry) FileInfo {
	return FileInfo{Path: p, Size: entry.Size, SHA256: entry.SHA256, Executable: entry.Executable, ModifiedAt: entry.ModifiedAt}
}

type verifiedBlob struct {
	body  io.ReadCloser
	hash  hash.Hash
	read  int64
	path  string
	entry FileEntry
}

func (b *verifiedBlob) Read(p []byte) (int, error) {
	remaining := b.entry.Size - b.read
	if remaining < int64(len(p)) {
		p = p[:remaining+1]
	}
	n, err := b.body.Read(p)
	if int64(n) > remaining {
		return n - 1, &CorruptBlobError{Path: b.path}
	}
	b.read += int64(n)
	b.hash.Write(p[:n])
	if errors.Is(err, io.EOF) && (b.read != b.entry.Size || hex.EncodeToString(b.hash.Sum(nil)) != b.entry.SHA256) {
		return n, &CorruptBlobError{Path: b.path}
	}
	return n, err
}

func (b *verifiedBlob) Close() error {
	return b.body.Close()
}
