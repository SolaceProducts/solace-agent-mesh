// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

const (
	KeyRoot           = artifact.ReservedKeyPrefix + "/volumes/"
	blobDir           = "blobs/"
	stagingDir        = "staging/"
	manifestDir       = "v/"
	manifestSuffix    = ".json"
	manifestDigits    = 10
	maxManifestBytes  = 64 << 20
	transferWorkers   = 8
	maxCommitAttempts = 32
	keptManifests     = 20
	manifestFormat    = 1
)

const (
	DefaultMaxFiles = 20000
	DefaultMaxBytes = 1 << 30
)

type Objects interface {
	Get(context.Context, string) (io.ReadCloser, error)
	List(context.Context, string) ([]string, error)
	ListObjects(context.Context, string) ([]objectstore.ObjectInfo, error)
	Put(context.Context, string, io.Reader) error
	PutIfAbsent(context.Context, string, io.Reader) error
	Copy(context.Context, string, string, map[string]string) error
	Delete(context.Context, string) error
	DeletePrefix(context.Context, string) (int, error)
}

type Store struct {
	objects Objects
}

func New(objects Objects) *Store {
	return &Store{objects: objects}
}

type Limits struct {
	MaxFiles int
	MaxBytes int64
}

func (l Limits) withDefaults() Limits {
	if l.MaxFiles <= 0 {
		l.MaxFiles = DefaultMaxFiles
	}
	if l.MaxBytes <= 0 {
		l.MaxBytes = DefaultMaxBytes
	}
	return l
}

type FileEntry struct {
	SHA256     string    `json:"sha256"`
	Size       int64     `json:"size"`
	Executable bool      `json:"executable,omitempty"`
	ModifiedAt time.Time `json:"modified_at,omitzero"`
}

func (f FileEntry) sameContent(other FileEntry) bool {
	return f.SHA256 == other.SHA256 && f.Size == other.Size && f.Executable == other.Executable
}

type Manifest struct {
	Format     int                  `json:"format"`
	Number     int64                `json:"number"`
	Parent     int64                `json:"parent"`
	Base       int64                `json:"base"`
	WriterKey  string               `json:"writer_key,omitempty"`
	AttemptKey string               `json:"attempt_key,omitempty"`
	CreatedAt  time.Time            `json:"created_at"`
	TotalBytes int64                `json:"total_bytes"`
	Files      map[string]FileEntry `json:"files"`
}

func emptyManifest() Manifest {
	return Manifest{Format: manifestFormat, Files: map[string]FileEntry{}}
}

type Volume struct {
	Owner      string
	ID         string
	Generation string
}

func (v Volume) prefix() (string, error) {
	if v.Owner == "" || !validKeySegment(v.ID) || !validKeySegment(v.Generation) {
		return "", fmt.Errorf("%w: owner set %t, id %q, generation %q", ErrInvalidKey, v.Owner != "", v.ID, v.Generation)
	}
	return v.key().prefix(), nil
}

func SameOwner(a, b string) bool {
	return a == b
}

type Key struct {
	OwnerHash  string
	ID         string
	Generation string
}

func (v Volume) key() Key {
	ownerSum := sha256.Sum256([]byte(v.Owner))
	return Key{OwnerHash: hex.EncodeToString(ownerSum[:]), ID: v.ID, Generation: v.Generation}
}

func (k Key) prefix() string {
	return KeyRoot + k.OwnerHash + "/" + k.ID + "/" + k.Generation + "/"
}

func NewGeneration() string {
	return strings.ToLower(rand.Text())
}

func blobKey(prefix, sum string) string {
	return prefix + blobDir + sum
}

func manifestKey(prefix string, number int64) string {
	return fmt.Sprintf("%s%s%0*d%s", prefix, manifestDir, manifestDigits, number, manifestSuffix)
}

func parseManifestNumber(key string) (int64, bool) {
	digits, ok := strings.CutSuffix(path.Base(key), manifestSuffix)
	if !ok || len(digits) != manifestDigits {
		return 0, false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func (s *Store) manifestNumbers(ctx context.Context, prefix string) ([]int64, error) {
	keys, err := s.objects.List(ctx, prefix+manifestDir)
	if err != nil {
		return nil, storeFailure("list volume manifests", err)
	}
	numbers := make([]int64, 0, len(keys))
	for _, key := range keys {
		if n, ok := parseManifestNumber(key); ok {
			numbers = append(numbers, n)
		}
	}
	return numbers, nil
}

func (s *Store) latestManifest(ctx context.Context, prefix string) (int64, error) {
	numbers, err := s.manifestNumbers(ctx, prefix)
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, n := range numbers {
		latest = max(latest, n)
	}
	return latest, nil
}

func (s *Store) readLatestManifest(ctx context.Context, prefix string) (Manifest, error) {
	latest, err := s.latestManifest(ctx, prefix)
	if err != nil {
		return Manifest{}, err
	}
	return s.readManifest(ctx, prefix, latest)
}

func (s *Store) readManifest(ctx context.Context, prefix string, number int64) (Manifest, error) {
	if number == 0 {
		return emptyManifest(), nil
	}
	rc, err := s.objects.Get(ctx, manifestKey(prefix, number))
	if err != nil {
		return Manifest{}, storeFailure(fmt.Sprintf("read volume manifest %d", number), err)
	}
	data, readErr := io.ReadAll(io.LimitReader(rc, maxManifestBytes+1))
	closeErr := rc.Close()
	if readErr != nil {
		return Manifest{}, storeFailure(fmt.Sprintf("read volume manifest %d", number), readErr)
	}
	if closeErr != nil {
		return Manifest{}, storeFailure(fmt.Sprintf("close volume manifest %d", number), closeErr)
	}
	if len(data) > maxManifestBytes {
		return Manifest{}, fmt.Errorf("volume manifest %d is larger than %d bytes", number, maxManifestBytes)
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return Manifest{}, fmt.Errorf("parse volume manifest %d: %w", number, err)
	}
	if m.Format != manifestFormat {
		return Manifest{}, &UnsupportedFormatError{Manifest: number, Format: m.Format}
	}
	if m.Number != number {
		return Manifest{}, fmt.Errorf("volume manifest %d records number %d", number, m.Number)
	}
	if m.Files == nil {
		m.Files = map[string]FileEntry{}
	}
	return m, nil
}

func (s *Store) writeManifest(ctx context.Context, prefix string, m Manifest) error {
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("encode volume manifest %d: %w", m.Number, err)
	}
	err = s.objects.PutIfAbsent(ctx, manifestKey(prefix, m.Number), bytes.NewReader(data))
	if err == nil || objectstore.IsAlreadyExists(err) {
		return err
	}
	return storeFailure(fmt.Sprintf("write volume manifest %d", m.Number), err)
}

func (s *Store) pruneManifests(ctx context.Context, prefix string, latest int64) error {
	numbers, err := s.manifestNumbers(ctx, prefix)
	if err != nil {
		return err
	}
	for _, n := range numbers {
		if n > latest-keptManifests {
			continue
		}
		if err := s.objects.Delete(ctx, manifestKey(prefix, n)); err != nil {
			return fmt.Errorf("delete volume manifest %d: %w", n, err)
		}
	}
	return nil
}

func (s *Store) blobStoredRecently(ctx context.Context, prefix, sum string) (bool, error) {
	return s.storedAfter(ctx, blobKey(prefix, sum), time.Now().Add(-SweepGrace/2))
}

func (s *Store) storedAfter(ctx context.Context, objectKey string, cutoff time.Time) (bool, error) {
	listed, err := s.objects.ListObjects(ctx, objectKey)
	if err != nil {
		return false, err
	}
	for _, o := range listed {
		if o.Key == objectKey {
			return o.Modified.After(cutoff), nil
		}
	}
	return false, nil
}

func storeFailure(op string, err error) error {
	if objectstore.IsNotFound(err) || errors.Is(err, context.Canceled) {
		return fmt.Errorf("%s: %w", op, err)
	}
	return fmt.Errorf("%w: %s: %w", ErrStoreUnavailable, op, err)
}

func totalBytes(files map[string]FileEntry) int64 {
	var total int64
	for _, f := range files {
		total += f.Size
	}
	return total
}
