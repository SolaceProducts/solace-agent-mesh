// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectvol

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

var errBucketDown = errors.New("bucket unavailable")

type failingObjects struct {
	Objects
	op       string
	keyHas   string
	notFound bool
}

func (f *failingObjects) failure(op, key string) error {
	if op != f.op || !strings.Contains(key, f.keyHas) {
		return nil
	}
	if f.notFound {
		return &objectstore.NotFoundError{Key: key}
	}
	return errBucketDown
}

func (f *failingObjects) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if err := f.failure("get", key); err != nil {
		return nil, err
	}
	return f.Objects.Get(ctx, key)
}

func (f *failingObjects) List(ctx context.Context, prefix string) ([]string, error) {
	if err := f.failure("list", prefix); err != nil {
		return nil, err
	}
	return f.Objects.List(ctx, prefix)
}

func (f *failingObjects) ListObjects(ctx context.Context, prefix string) ([]objectstore.ObjectInfo, error) {
	if err := f.failure("listObjects", prefix); err != nil {
		return nil, err
	}
	return f.Objects.ListObjects(ctx, prefix)
}

func (f *failingObjects) Delete(ctx context.Context, key string) error {
	if err := f.failure("delete", key); err != nil {
		return err
	}
	return f.Objects.Delete(ctx, key)
}

func TestSweepReportsAStoreFailureAndStillCleansWhatItCan(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		failing   failingObjects
		cancelled bool
		want      SweepResult
		wantErr   error
		wantGone  []string
		wantKept  []string
	}{
		{
			name:     "listing the stored volumes fails",
			failing:  failingObjects{op: "listObjects", keyHas: KeyRoot},
			wantErr:  errBucketDown,
			wantKept: []string{"staged", "unused", "used"},
		},
		{
			name:      "a cancelled sweep stops before any volume",
			cancelled: true,
			wantErr:   context.Canceled,
			wantKept:  []string{"staged", "unused", "used"},
		},
		{
			name:     "deleting a stale upload fails",
			failing:  failingObjects{op: "delete", keyHas: stagingDir},
			want:     SweepResult{UnusedBlobs: 1},
			wantErr:  errBucketDown,
			wantGone: []string{"unused"},
			wantKept: []string{"staged", "used"},
		},
		{
			name:     "reading a manifest fails",
			failing:  failingObjects{op: "get", keyHas: manifestDir},
			want:     SweepResult{StagedUploads: 1},
			wantErr:  errBucketDown,
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
		{
			name:     "a manifest pruned while the sweep reads it keeps the content",
			failing:  failingObjects{op: "get", keyHas: manifestDir, notFound: true},
			want:     SweepResult{StagedUploads: 1},
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
		{
			name:     "listing the manifests again fails",
			failing:  failingObjects{op: "list", keyHas: manifestDir},
			want:     SweepResult{StagedUploads: 1},
			wantErr:  errBucketDown,
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
		{
			name:     "rechecking when unused content was stored fails",
			failing:  failingObjects{op: "listObjects", keyHas: blobDir},
			want:     SweepResult{StagedUploads: 1},
			wantErr:  errBucketDown,
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
		{
			name:     "deleting unused content fails",
			failing:  failingObjects{op: "delete", keyHas: blobDir},
			want:     SweepResult{StagedUploads: 1},
			wantErr:  errBucketDown,
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
		{
			name:     "unused content another sweep already deleted counts as removed",
			failing:  failingObjects{op: "delete", keyHas: blobDir, notFound: true},
			want:     SweepResult{StagedUploads: 1, UnusedBlobs: 1},
			wantGone: []string{"staged"},
			wantKept: []string{"unused", "used"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, objects := newTestStore(t)
			m := savedVolume(t, s, testVolume, map[string]string{"a.txt": "kept"})
			prefix := testPrefix(t)
			keys := map[string]string{
				"staged": prefix + stagingDir + "left-by-a-killed-pod",
				"unused": blobKey(prefix, unusedSum),
				"used":   blobKey(prefix, m.Files["a.txt"].SHA256),
			}
			putObject(t, objects, keys["staged"], "partial")
			putObject(t, objects, keys["unused"], "old")
			failing := tc.failing
			failing.Objects = objects
			s.objects = &failing
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.cancelled {
				cancel()
			}

			got, err := s.Sweep(ctx, time.Now().Add(SweepGrace+time.Hour))
			if !errors.Is(err, tc.wantErr) || (err == nil) != (tc.wantErr == nil) {
				t.Errorf("Sweep error = %v, want %v", err, tc.wantErr)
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
		})
	}
}

func TestSweepLeavesObjectsThatAreNotVolumeFilesAlone(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	savedVolume(t, s, testVolume, map[string]string{"a.txt": "kept"})
	stray := KeyRoot + "stray.txt"
	notes := testPrefix(t) + manifestDir + "notes.txt"
	putObject(t, objects, stray, "not a volume")
	putObject(t, objects, notes, "not a manifest")

	got, err := s.Sweep(context.Background(), time.Now().Add(SweepGrace+time.Hour))
	if err != nil {
		t.Fatalf("Sweep: %v", err)
	}
	if diff := cmp.Diff(SweepResult{}, got); diff != "" {
		t.Errorf("Sweep result (-want +got):\n%s", diff)
	}
	after := storedKeys(t, objects)
	for _, key := range []string{stray, notes} {
		if !hasKey(after, key) {
			t.Errorf("%s was removed", key)
		}
	}
}

func TestDeleteVolumeAndManifestNewerThanRefuseAVolumeWithoutAnOwner(t *testing.T) {
	t.Parallel()
	s, _ := newTestStore(t)
	ownerless := Volume{ID: testVolume.ID, Generation: testVolume.Generation}

	if _, err := s.DeleteVolume(context.Background(), ownerless); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("DeleteVolume of a volume without an owner = %v, want ErrInvalidKey", err)
	}
	if _, _, err := s.ManifestNewerThan(context.Background(), ownerless, 0); !errors.Is(err, ErrInvalidKey) {
		t.Errorf("ManifestNewerThan of a volume without an owner = %v, want ErrInvalidKey", err)
	}
}

func TestManifestNewerThanReportsAManifestItCannotRead(t *testing.T) {
	t.Parallel()
	s, objects := newTestStore(t)
	savedVolume(t, s, testVolume, map[string]string{"a.txt": "12345"})
	s.objects = &failingObjects{Objects: objects, op: "get", keyHas: manifestDir}

	_, newer, err := s.ManifestNewerThan(context.Background(), testVolume, 0)
	if !errors.Is(err, ErrStoreUnavailable) || !errors.Is(err, errBucketDown) || newer {
		t.Errorf("ManifestNewerThan with an unreadable manifest = %v, %v, want false and ErrStoreUnavailable wrapping the bucket error", newer, err)
	}
}
