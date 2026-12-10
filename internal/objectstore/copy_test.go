// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package objectstore

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestStoreCopy(t *testing.T) {
	t.Parallel()
	stores := map[string]func(t *testing.T) *Store{
		"memory":     func(*testing.T) *Store { return NewStore(NewMemoryClient()) },
		"filesystem": func(t *testing.T) *Store { return NewStore(NewFilesystemClient(t.TempDir())) },
	}
	for name, newStore := range stores {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rs := newStore(t)
			ctx := t.Context()
			if err := rs.PutWithMetadata(ctx, "staging/a.zip", strings.NewReader("new zip"), map[string]string{"old": "x"}); err != nil {
				t.Fatalf("PutWithMetadata(staging/a.zip): %v", err)
			}
			if err := rs.Put(ctx, "live/package.zip", strings.NewReader("old zip")); err != nil {
				t.Fatalf("Put(live/package.zip): %v", err)
			}

			if err := rs.Copy(ctx, "staging/a.zip", "live/package.zip", map[string]string{"content-hash": "h2"}); err != nil {
				t.Fatalf("Copy(staging/a.zip, live/package.zip) = %v, want nil", err)
			}
			missingErr := rs.Copy(ctx, "staging/missing.zip", "live/other.zip", nil)

			rc, err := rs.Get(ctx, "live/package.zip")
			if err != nil {
				t.Fatalf("Get(live/package.zip): %v", err)
			}
			body, err := io.ReadAll(rc)
			if closeErr := rc.Close(); err != nil || closeErr != nil {
				t.Fatalf("read live/package.zip: %v, %v", err, closeErr)
			}
			metadata, err := rs.Head(ctx, "live/package.zip")
			if err != nil {
				t.Fatalf("Head(live/package.zip): %v", err)
			}
			type outcome struct {
				Body          string
				Metadata      map[string]string
				MissingSource bool
			}
			got := outcome{Body: string(body), Metadata: metadata, MissingSource: errors.As(missingErr, new(*NotFoundError))}
			want := outcome{Body: "new zip", Metadata: map[string]string{"content-hash": "h2"}, MissingSource: true}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("after Copy mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestS3CopySourceEscapesEachSegment(t *testing.T) {
	t.Parallel()
	if got, want := s3CopySource("bucket", "ns/str-runtime/staging/toolsets/a b/h.zip"), "bucket/ns/str-runtime/staging/toolsets/a%20b/h.zip"; got != want {
		t.Errorf("s3CopySource = %q, want %q", got, want)
	}
}
