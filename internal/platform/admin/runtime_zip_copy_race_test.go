// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
)

type slowCopyStore struct {
	*objectstore.Store
	slowFrom string
	started  chan struct{}
	release  chan struct{}
}

func (s *slowCopyStore) Copy(ctx context.Context, from, to string, metadata map[string]string) error {
	if from == s.slowFrom {
		close(s.started)
		<-s.release
	}
	return s.Store.Copy(ctx, from, to, metadata)
}

func (u *stagedUploads) liveHashMetadata(t *testing.T, key string) string {
	t.Helper()
	metadata, err := u.f.zips.Head(t.Context(), key)
	if err != nil {
		t.Fatalf("Head(%q): %v", key, err)
	}
	return metadata[runtimeZipHashMetadata]
}

func hashOf(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

func TestSlowCopyOfAnOutgoingLeaderThatLandsAfterTheNewLeadersCopyEndsOnTheNewerZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	live := packageKey("ns", "weather")
	v1, v1Hash := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	v2, v2Hash := stagedZip(t, "a = 2")
	v3, v3Hash := stagedZip(t, "a = 3")
	u.upload(t, pkg.ID, v2)
	slow := &slowCopyStore{
		Store:    u.f.zips,
		slowFrom: u.copier.stagingKey(&u.copier.toolsets, "weather", v2Hash),
		started:  make(chan struct{}),
		release:  make(chan struct{}),
	}
	u.copier.toolsets.store = slow
	copierA := make(chan error, 1)
	go func() { copierA <- u.copier.copyCurrent(context.Background(), &u.copier.toolsets, "weather") }()
	<-slow.started

	u.upload(t, pkg.ID, v3)
	if err := u.copier.copyCurrent(t.Context(), &u.copier.toolsets, "weather"); err != nil {
		t.Fatalf("copier C: %v", err)
	}
	close(slow.release)
	if err := <-copierA; err != nil {
		t.Fatalf("copier A: %v", err)
	}
	u.runCopyJob(t)

	name := map[string]string{v1Hash: "v1", v2Hash: "v2", v3Hash: "v3"}
	got := map[string]string{
		"live":          name[hashOf(u.read(t, live))],
		"live metadata": name[u.liveHashMetadata(t, live)],
		"bucket hash":   name[u.bucketHash(t, "weather")],
	}
	want := map[string]string{"live": "v3", "live metadata": "v3", "bucket hash": "v3"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after a slow copy landed over a newer copy (-want +got):\n%s", diff)
	}
}

func TestCopyJobFallbackDoesNotRecordAHashThePackageZipDoesNotHold(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	live := packageKey("ns", "weather")
	v1, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	v2, _ := stagedZip(t, "a = 2")
	v3, v3Hash := stagedZip(t, "a = 3")
	u.upload(t, pkg.ID, v2)
	if err := u.f.zips.Put(t.Context(), live, strings.NewReader(string(v3))); err != nil {
		t.Fatalf("Put(live zip from main): %v", err)
	}
	u.runCopyJob(t)
	if _, err := u.f.db.ExecContext(t.Context(), `UPDATE tool_packages SET content_hash = ? WHERE name = 'weather'`, v3Hash); err != nil {
		t.Fatalf("save the row the way main does: %v", err)
	}

	jobErr := u.copier.LeaderJob().Run(t.Context(), leader.Term{})
	secondRun := u.copier.LeaderJob().Run(t.Context(), leader.Term{})

	type outcome struct {
		JobErrors      []error
		RecordedV3     bool
		Status         string
		CopyStillTried bool
	}
	pending, err := u.f.packages.NamesWithCopyPending(t.Context())
	if err != nil {
		t.Fatalf("NamesWithCopyPending: %v", err)
	}
	got := outcome{JobErrors: []error{jobErr, secondRun}, RecordedV3: u.bucketHash(t, "weather") == v3Hash, Status: u.f.toolsetStatus(t, pkg.ID), CopyStillTried: len(pending) > 0}
	want := outcome{JobErrors: []error{nil, nil}, Status: "failed"}
	if diff := cmp.Diff(want, got, cmpopts.EquateErrors()); diff != "" {
		t.Errorf("an upload whose zip another release overwrote mismatch (-want +got):\n%s", diff)
	}
}

func TestDownloadOfAnUploadThroughMainReadsTheLiveZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	v1, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	fromMain, fromMainHash := stagedZip(t, "a = main")
	if err := u.f.zips.Put(t.Context(), packageKey("ns", "weather"), strings.NewReader(string(fromMain))); err != nil {
		t.Fatalf("Put(live zip from main): %v", err)
	}
	if _, err := u.f.db.ExecContext(t.Context(), `UPDATE tool_packages SET content_hash = ? WHERE name = 'weather'`, fromMainHash); err != nil {
		t.Fatalf("save the row the way main does: %v", err)
	}

	if got := u.download(t, pkg.ID); got != string(fromMain) {
		t.Errorf("download before the copy job saw the upload through main = %q, want the zip main wrote", got)
	}
}

func TestUploadingTheSameZipAgainRestoresAMissingLiveZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	ctx := t.Context()
	pkg := u.f.uploadedToolset(t, "weather")
	live := packageKey("ns", "weather")
	zip, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, zip)
	u.runCopyJob(t)
	if err := u.f.zips.Delete(ctx, live); err != nil {
		t.Fatalf("Delete(%q): %v", live, err)
	}
	sweep := &runtimeBundleSweep{toolsetStore: u.f.zips, skillStore: u.f.zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
		namespace: "ns", logger: slog.New(slog.DiscardHandler), now: func() time.Time { return time.Now().Add(2 * time.Hour) }}
	if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	u.upload(t, pkg.ID, zip)
	u.runCopyJob(t)
	if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
		t.Fatalf("sweep after the upload: %v", err)
	}

	got := map[string]string{"live": u.read(t, live), "status": u.f.toolsetStatus(t, pkg.ID)}
	want := map[string]string{"live": string(zip), "status": "pending"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after uploading the same zip again (-want +got):\n%s", diff)
	}
}

func TestUploadsABAEndOnA(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	a, _ := stagedZip(t, "a = A")
	b, _ := stagedZip(t, "a = B")
	u.upload(t, pkg.ID, a)
	u.runCopyJob(t)
	u.upload(t, pkg.ID, b)
	u.copier.toolsets.store = &uploadDuringCopyStore{Store: u.f.zips, upload: func() { u.upload(t, pkg.ID, a) }}

	u.runCopyJob(t)

	if got := u.read(t, packageKey("ns", "weather")); got != string(a) {
		t.Errorf("live zip after uploads A, B, A = %q, want A", got)
	}
}
