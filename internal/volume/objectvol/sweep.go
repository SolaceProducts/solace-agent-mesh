// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

const SweepGrace = 24 * time.Hour

type SweepResult struct {
	StagedUploads int
	UnusedBlobs   int
}

func (s *Store) DeleteVolume(ctx context.Context, vol Volume) (int, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return 0, err
	}
	deleted, err := s.objects.DeletePrefix(ctx, prefix)
	if err != nil {
		return deleted, fmt.Errorf("delete stored volume files: %w", err)
	}
	return deleted, nil
}

func (s *Store) ManifestNewerThan(ctx context.Context, vol Volume, known int64) (Manifest, bool, error) {
	prefix, err := vol.prefix()
	if err != nil {
		return Manifest{}, false, err
	}
	latest, err := s.latestManifest(ctx, prefix)
	if err != nil || latest <= known {
		return Manifest{}, false, err
	}
	m, err := s.readManifest(ctx, prefix, latest)
	if err != nil {
		return Manifest{}, false, err
	}
	return m, true, nil
}

func (s *Store) Sweep(ctx context.Context, now time.Time) (SweepResult, error) {
	listed, err := s.objects.ListObjects(ctx, KeyRoot)
	if err != nil {
		return SweepResult{}, fmt.Errorf("list stored volumes: %w", err)
	}
	cutoff := now.Add(-SweepGrace)
	var result SweepResult
	var errs []error
	for key, objects := range groupByVolume(listed) {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		staged, stagedErr := s.removeStaleUploads(ctx, key, objects, cutoff)
		result.StagedUploads += staged
		errs = append(errs, stagedErr)
		unused, unusedErr := s.removeUnusedBlobs(ctx, key, objects, cutoff)
		result.UnusedBlobs += unused
		errs = append(errs, unusedErr)
	}
	return result, errors.Join(errs...)
}

func groupByVolume(listed []objectstore.ObjectInfo) map[Key][]objectstore.ObjectInfo {
	stored := map[Key][]objectstore.ObjectInfo{}
	for _, info := range listed {
		parts := strings.SplitN(strings.TrimPrefix(info.Key, KeyRoot), "/", 4)
		if len(parts) != 4 || !validSum(parts[0]) || !validKeySegment(parts[1]) || !validKeySegment(parts[2]) {
			continue
		}
		key := Key{OwnerHash: parts[0], ID: parts[1], Generation: parts[2]}
		stored[key] = append(stored[key], info)
	}
	return stored
}

func (s *Store) deleteIfPresent(ctx context.Context, objectKey string) error {
	if err := s.objects.Delete(ctx, objectKey); err != nil && !objectstore.IsNotFound(err) {
		return err
	}
	return nil
}

func (s *Store) removeStaleUploads(ctx context.Context, key Key, objects []objectstore.ObjectInfo, cutoff time.Time) (int, error) {
	prefix := key.prefix()
	removed := 0
	for _, o := range objects {
		if !strings.HasPrefix(strings.TrimPrefix(o.Key, prefix), stagingDir) || o.Modified.After(cutoff) {
			continue
		}
		if err := s.deleteIfPresent(ctx, o.Key); err != nil {
			return removed, fmt.Errorf("delete stale upload of volume %s: %w", key.ID, err)
		}
		removed++
	}
	return removed, nil
}

func (s *Store) removeUnusedBlobs(ctx context.Context, key Key, objects []objectstore.ObjectInfo, cutoff time.Time) (int, error) {
	prefix := key.prefix()
	var manifests []int64
	var newestManifest int64
	var candidates []objectstore.ObjectInfo
	for _, o := range objects {
		rest := strings.TrimPrefix(o.Key, prefix)
		if strings.HasPrefix(rest, manifestDir) {
			n, ok := parseManifestNumber(rest)
			if !ok {
				continue
			}
			manifests = append(manifests, n)
			newestManifest = max(newestManifest, n)
			continue
		}
		if sum, ok := strings.CutPrefix(rest, blobDir); ok && validSum(sum) && !o.Modified.After(cutoff) {
			candidates = append(candidates, o)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	used := map[string]bool{}
	for _, n := range manifests {
		m, err := s.readManifest(ctx, prefix, n)
		if objectstore.IsNotFound(err) {
			return 0, nil
		}
		if err != nil {
			return 0, fmt.Errorf("read manifests of volume %s: %w", key.ID, err)
		}
		for _, f := range m.Files {
			used[f.SHA256] = true
		}
	}
	latest, err := s.latestManifest(ctx, prefix)
	if err != nil {
		return 0, fmt.Errorf("recheck manifests of volume %s: %w", key.ID, err)
	}
	if latest != newestManifest {
		return 0, nil
	}
	removed := 0
	for _, o := range candidates {
		if used[strings.TrimPrefix(o.Key, prefix+blobDir)] {
			continue
		}
		storedAgain, err := s.storedAfter(ctx, o.Key, cutoff)
		if err != nil {
			return removed, fmt.Errorf("recheck unused content of volume %s: %w", key.ID, err)
		}
		if storedAgain {
			continue
		}
		if err := s.deleteIfPresent(ctx, o.Key); err != nil {
			return removed, fmt.Errorf("delete unused content of volume %s: %w", key.ID, err)
		}
		removed++
	}
	return removed, nil
}
