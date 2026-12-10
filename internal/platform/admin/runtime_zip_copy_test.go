// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type stagedUploads struct {
	f         *bundleFixture
	copier    *runtimeZipCopier
	published int
}

func newStagedUploads(t *testing.T) *stagedUploads {
	t.Helper()
	f := newBundleFixture(t)
	u := &stagedUploads{f: f}
	u.copier = newRuntimeZipCopier("ns", f.zips, f.zips, f.packages, f.skillRepo)
	u.copier.SetStatePublisher(func(context.Context) { u.published++ })
	f.toolsets.SetRuntimeZipCopier(u.copier)
	f.skills.SetRuntimeZipCopier(u.copier)
	return u
}

func stagedZip(t *testing.T, content string) ([]byte, string) {
	t.Helper()
	data := buildValidZIP(t, map[string][]byte{"a.py": []byte(content)})
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func (u *stagedUploads) upload(t *testing.T, id string, data []byte) {
	t.Helper()
	if err := u.f.toolsets.Upload(t.Context(), id, "pkg.zip", data, "tester"); err != nil {
		t.Fatalf("Upload(%q): %v", id, err)
	}
}

func (u *stagedUploads) read(t *testing.T, key string) string {
	t.Helper()
	rc, err := u.f.zips.Get(t.Context(), key)
	if objectstore.IsNotFound(err) {
		return "<missing>"
	}
	if err != nil {
		t.Fatalf("Get(%q): %v", key, err)
	}
	body, err := io.ReadAll(rc)
	if closeErr := rc.Close(); err != nil || closeErr != nil {
		t.Fatalf("read %q: %v, %v", key, err, closeErr)
	}
	return string(body)
}

func (u *stagedUploads) bucketHash(t *testing.T, name string) string {
	t.Helper()
	state, err := u.f.packages.RuntimeZipState(t.Context(), name)
	if err != nil || state == nil {
		t.Fatalf("RuntimeZipState(%q) = %v, %v", name, state, err)
	}
	if state.BucketHash == nil {
		return ""
	}
	return *state.BucketHash
}

func (u *stagedUploads) download(t *testing.T, id string) string {
	t.Helper()
	rc, _, _, err := u.f.toolsets.Download(t.Context(), id)
	if err != nil {
		t.Fatalf("Download(%q): %v", id, err)
	}
	body, err := io.ReadAll(rc)
	if closeErr := rc.Close(); err != nil || closeErr != nil {
		t.Fatalf("read the download: %v, %v", err, closeErr)
	}
	return string(body)
}

func (u *stagedUploads) runCopyJob(t *testing.T) {
	t.Helper()
	if err := u.copier.LeaderJob().Run(t.Context(), leader.Term{}); err != nil {
		t.Fatalf("copy job: %v", err)
	}
}

func TestStagedUploadKeepsTheWorkingZipUntilTheCopy(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	live := packageKey("ns", "weather")
	v1, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	v2, v2Hash := stagedZip(t, "a = 2")

	u.upload(t, pkg.ID, v2)
	staging := u.copier.stagingKey(&u.copier.toolsets, "weather", v2Hash)
	beforeCopy := map[string]string{
		"live": u.read(t, live), "staging": u.read(t, staging), "bucket hash": u.bucketHash(t, "weather"), "download": u.download(t, pkg.ID),
	}
	u.runCopyJob(t)
	afterCopy := map[string]string{
		"live": u.read(t, live), "staging": u.read(t, staging), "bucket hash": u.bucketHash(t, "weather"), "download": u.download(t, pkg.ID),
	}
	metadata, err := u.f.zips.Head(t.Context(), live)
	if err != nil {
		t.Fatalf("Head(%q): %v", live, err)
	}

	want := map[string]map[string]string{
		"before the copy": {"live": string(v1), "staging": string(v2), "bucket hash": "", "download": string(v2)},
		"after the copy":  {"live": string(v2), "staging": string(v2), "bucket hash": v2Hash, "download": string(v2)},
	}
	if diff := cmp.Diff(want, map[string]map[string]string{"before the copy": beforeCopy, "after the copy": afterCopy}); diff != "" {
		t.Errorf("bucket, row and download around the copy mismatch (-want +got):\n%s", diff)
	}
	if metadata[runtimeZipHashMetadata] != v2Hash || u.published != 2 {
		t.Errorf("live zip hash metadata, state pushes = %q, %d, want %q, 2", metadata[runtimeZipHashMetadata], u.published, v2Hash)
	}
}

type failingSaveStore struct {
	ResourceStore
	afterPut func()
}

func (s failingSaveStore) Put(ctx context.Context, key string, r io.Reader) error {
	err := s.ResourceStore.Put(ctx, key, r)
	s.afterPut()
	return err
}

func TestStagedUploadWhoseSaveFailsLeavesTheWorkingZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	v1, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	v2, v2Hash := stagedZip(t, "a = 2")
	logger := slog.New(slog.DiscardHandler)
	failing := failingSaveStore{ResourceStore: u.f.zips, afterPut: func() { _ = u.f.packages.Delete(context.Background(), pkg.ID) }}
	svc := NewToolsetService(u.f.db, u.f.packages, newToolsetStorage(failing, logger), u.f.outbox, "ns", logger)
	svc.SetRuntimeZipCopier(u.copier)

	if err := svc.Upload(t.Context(), pkg.ID, "pkg.zip", v2, "tester"); err == nil {
		t.Fatal("Upload whose save fails = nil, want an error")
	}

	staging := u.copier.stagingKey(&u.copier.toolsets, "weather", v2Hash)
	got := map[string]string{"live": u.read(t, packageKey("ns", "weather")), "staging": u.read(t, staging)}
	want := map[string]string{"live": string(v1), "staging": string(v2)}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("bucket after an upload whose save failed mismatch (-want +got):\n%s", diff)
	}
}

type uploadDuringCopyStore struct {
	*objectstore.Store
	once   sync.Once
	upload func()
}

func (s *uploadDuringCopyStore) Copy(ctx context.Context, from, to string, metadata map[string]string) error {
	err := s.Store.Copy(ctx, from, to, metadata)
	s.once.Do(s.upload)
	return err
}

func TestCopyThatANewerUploadOvertakesEndsOnTheNewerZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg := u.f.uploadedToolset(t, "weather")
	v1, _ := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	v2, v2Hash := stagedZip(t, "a = 2")
	zips := &uploadDuringCopyStore{Store: u.f.zips, upload: func() { u.upload(t, pkg.ID, v2) }}
	u.copier.toolsets.store = zips

	u.runCopyJob(t)

	got := map[string]string{"live": u.read(t, packageKey("ns", "weather")), "bucket hash": u.bucketHash(t, "weather")}
	want := map[string]string{"live": string(v2), "bucket hash": v2Hash}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after a copy that a newer upload overtook mismatch (-want +got):\n%s", diff)
	}
}

func TestCopyJobAcceptsAZipAGatewayFromMainWroteDirectly(t *testing.T) {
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

	u.runCopyJob(t)

	got := map[string]string{"live": u.read(t, packageKey("ns", "weather")), "bucket hash": u.bucketHash(t, "weather")}
	want := map[string]string{"live": string(fromMain), "bucket hash": fromMainHash}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after the copy job saw an upload through main mismatch (-want +got):\n%s", diff)
	}
}

func TestSweepKeepsOnlyTheStagingFilesACopyStillNeeds(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	ctx := t.Context()
	pkg := u.f.uploadedToolset(t, "weather")
	v1, v1Hash := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	orphan := u.copier.stagingKey(&u.copier.toolsets, "weather", strings.Repeat("0", 64))
	if err := u.f.zips.Put(ctx, orphan, strings.NewReader("an upload whose save failed")); err != nil {
		t.Fatalf("Put(%q): %v", orphan, err)
	}
	sweep := &runtimeBundleSweep{
		toolsetStore: u.f.zips, skillStore: u.f.zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
		namespace: "ns", logger: slog.New(slog.DiscardHandler),
		now: func() time.Time { return time.Now().Add(2 * time.Hour) },
	}

	if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	pending := u.copier.stagingKey(&u.copier.toolsets, "weather", v1Hash)
	got := map[string]string{"pending": u.read(t, pending), "orphan": u.read(t, orphan), "status": u.f.toolsetStatus(t, pkg.ID)}
	want := map[string]string{"pending": string(v1), "orphan": "<missing>", "status": "pending"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after the sweep mismatch (-want +got):\n%s", diff)
	}
}

func TestStagedSkillUploadServesItsFilesBeforeTheCopy(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	ctx := t.Context()
	skill := &store.Skill{Name: "charts", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}
	if err := u.f.skillRepo.Create(ctx, skill); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	zip := buildSkillZIPWithContent(t, "---\nname: charts\ndescription: draws\n---\n")
	if err := u.f.skills.UploadZIP(ctx, skill.ID, "charts", zip, "alice"); err != nil {
		t.Fatalf("UploadZIP: %v", err)
	}

	_, beforeCopy, beforeErr := u.f.skills.readSkillZIP(ctx, skill.ID)
	u.runCopyJob(t)
	live := u.read(t, skillRuntimeKey("ns", "charts"))

	type outcome struct {
		ReadBeforeCopy string
		Live           string
	}
	if beforeErr != nil {
		t.Fatalf("readSkillZIP before the copy: %v", beforeErr)
	}
	if diff := cmp.Diff(outcome{ReadBeforeCopy: string(zip), Live: string(zip)}, outcome{ReadBeforeCopy: string(beforeCopy), Live: live}); diff != "" {
		t.Errorf("skill zip before and after the copy mismatch (-want +got):\n%s", diff)
	}
}

type reuploadDuringSweepStore struct {
	*objectstore.Store
	key    string
	listed int
}

func (s *reuploadDuringSweepStore) ListObjects(ctx context.Context, prefix string) ([]objectstore.ObjectInfo, error) {
	objects, err := s.Store.ListObjects(ctx, prefix)
	if err != nil || !strings.Contains(prefix, "/staging/") {
		return objects, err
	}
	s.listed++
	if s.listed > 1 {
		return objects, nil
	}
	for i := range objects {
		objects[i].Modified = objects[i].Modified.Add(-2 * time.Hour)
	}
	if putErr := s.Put(ctx, s.key, strings.NewReader("the same upload again")); putErr != nil {
		return nil, putErr
	}
	return objects, nil
}

func TestSweepKeepsAStagingFileAReuploadRewroteAfterTheListing(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	ctx := t.Context()
	key := u.copier.stagingKey(&u.copier.toolsets, "weather", strings.Repeat("a", 64))
	if err := u.f.zips.Put(ctx, key, strings.NewReader("an upload from before")); err != nil {
		t.Fatalf("Put(%q): %v", key, err)
	}
	zips := &reuploadDuringSweepStore{Store: u.f.zips, key: key}
	sweep := &runtimeBundleSweep{
		toolsetStore: zips, skillStore: u.f.zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
		namespace: "ns", logger: slog.New(slog.DiscardHandler), now: time.Now,
	}

	if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	if got := u.read(t, key); got != "the same upload again" {
		t.Errorf("staging file after the sweep = %q, want the re-uploaded file kept", got)
	}
}

func (u *stagedUploads) runSweep(t *testing.T) {
	t.Helper()
	sweep := &runtimeBundleSweep{
		toolsetStore: u.f.zips, skillStore: u.f.zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
		namespace: "ns", logger: slog.New(slog.DiscardHandler),
		now: func() time.Time { return time.Now().Add(2 * time.Hour) },
	}
	if err := sweep.LeaderJob().Run(t.Context(), leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}
}

func TestSweepCopiesAgainWhenTheLiveZipIsNotTheCopiedUpload(t *testing.T) {
	t.Parallel()
	const (
		olderCopyLandsLast = "an older copy lands after the newer one was recorded"
		liveZipDeleted     = "the live zip is deleted after its copy, as a delete of a name created again can"
	)
	for _, name := range []string{olderCopyLandsLast, liveZipDeleted} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			u := newStagedUploads(t)
			pkg, err := u.f.toolsets.Create(t.Context(), CreateToolsetRequest{Name: "weather", Description: "desc"}, "tester")
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			v1, v1Hash := stagedZip(t, "a = 1")
			u.upload(t, pkg.ID, v1)
			u.runCopyJob(t)
			v2, _ := stagedZip(t, "a = 2")
			u.upload(t, pkg.ID, v2)
			u.runCopyJob(t)
			live := packageKey("ns", "weather")
			if name == olderCopyLandsLast {
				err = copyRuntimeZip(t.Context(), u.f.zips, u.copier.stagingKey(&u.copier.toolsets, "weather", v1Hash), live, v1Hash)
			} else {
				err = u.f.zips.Delete(t.Context(), live)
			}
			if err != nil {
				t.Fatalf("break the live zip: %v", err)
			}

			u.runSweep(t)
			u.runCopyJob(t)

			want := map[string]string{"live": string(v2), "status": "pending"}
			got := map[string]string{"live": u.read(t, live), "status": u.f.toolsetStatus(t, pkg.ID)}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("after the sweep and the next copy mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSweepFailsARowWhoseLiveZipIsWrongOnceItsStagingFileIsGone(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg, err := u.f.toolsets.Create(t.Context(), CreateToolsetRequest{Name: "weather", Description: "desc"}, "tester")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	v1, v1Hash := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	u.runCopyJob(t)
	u.runSweep(t)
	stagingAfterCheck := u.read(t, u.copier.stagingKey(&u.copier.toolsets, "weather", v1Hash))
	if err := copyRuntimeZip(t.Context(), u.f.zips, packageKey("ns", "weather"), packageKey("ns", "weather"), strings.Repeat("f", 64)); err != nil {
		t.Fatalf("overwrite the live zip's hash: %v", err)
	}

	u.runSweep(t)

	got := map[string]string{"staging after a check that passed": stagingAfterCheck, "status": u.f.toolsetStatus(t, pkg.ID)}
	want := map[string]string{"staging after a check that passed": "<missing>", "status": "failed"}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("sweep results mismatch (-want +got):\n%s", diff)
	}
}

func TestCopyJobFailsARowThatHasNeitherAStagingFileNorALiveZip(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	pkg, err := u.f.toolsets.Create(t.Context(), CreateToolsetRequest{Name: "weather", Description: "desc"}, "tester")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	v1, v1Hash := stagedZip(t, "a = 1")
	u.upload(t, pkg.ID, v1)
	if err := u.f.zips.Delete(t.Context(), u.copier.stagingKey(&u.copier.toolsets, "weather", v1Hash)); err != nil {
		t.Fatalf("Delete(staging): %v", err)
	}

	jobErr := u.copier.LeaderJob().Run(t.Context(), leader.Term{})

	if jobErr != nil || u.f.toolsetStatus(t, pkg.ID) != "failed" {
		t.Errorf("copy job = %v with status %q, want nil and failed", jobErr, u.f.toolsetStatus(t, pkg.ID))
	}
}

type failingFolderStore struct{ failingDeleteStore }

func (failingFolderStore) IsFilesystem() bool { return true }

type hungCopyStore struct {
	*objectstore.Store
	hungKey string
}

func (s hungCopyStore) Copy(ctx context.Context, from, to string, metadata map[string]string) error {
	if to == s.hungKey {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.Store.Copy(ctx, from, to, metadata)
}

func TestAHungCopyDoesNotHoldBackTheNextUpload(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	hung := u.f.uploadedToolset(t, "hung")
	weather := u.f.uploadedToolset(t, "weather")
	hungZip, _ := stagedZip(t, "a = hung")
	weatherZip, weatherHash := stagedZip(t, "a = weather")
	u.upload(t, hung.ID, hungZip)
	u.upload(t, weather.ID, weatherZip)
	u.copier.toolsets.store = hungCopyStore{Store: u.f.zips, hungKey: packageKey("ns", "hung")}
	u.copier.copyLimit = 250 * time.Millisecond

	done := make(chan error, 1)
	go func() { done <- u.copier.LeaderJob().Run(t.Context(), leader.Term{}) }()
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("copy job with a hung copy = nil, want the hung copy's error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("copy job did not return while one copy hung")
	}

	if got := u.bucketHash(t, "weather"); got != weatherHash {
		t.Errorf("bucket hash of the upload after the hung one = %q, want %q", got, weatherHash)
	}
}

type failingCopyStore struct{ *objectstore.Store }

func (failingCopyStore) Copy(context.Context, string, string, map[string]string) error {
	return errors.New(`copy denied by https://bucket.internal.example/ns/str-runtime?sig=abc: access denied`)
}

func TestSweepAgesOutTheStagingFileOfAFailedUploadOnceItsCopyIsDone(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	copied := u.f.uploadedToolset(t, "copied")
	uncopied := u.f.uploadedToolset(t, "uncopied")
	copiedZip, copiedHash := stagedZip(t, "a = copied")
	u.upload(t, copied.ID, copiedZip)
	u.runCopyJob(t)
	uncopiedZip, uncopiedHash := stagedZip(t, "a = uncopied")
	u.upload(t, uncopied.ID, uncopiedZip)
	for name, hash := range map[string]string{"copied": copiedHash, "uncopied": uncopiedHash} {
		if !u.f.toolsets.HandleLoadFailed(t.Context(), name, store.BundleVersion{ContentHash: hash, UploadNumber: 2}, "setup failed") {
			t.Fatalf("HandleLoadFailed(%s) = false, want true", name)
		}
	}
	var logged strings.Builder
	sweep := &runtimeBundleSweep{
		toolsetStore: u.f.zips, skillStore: u.f.zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
		namespace: "ns", logger: slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug})),
		now: func() time.Time { return time.Now().Add(2 * time.Hour) },
	}

	if err := sweep.LeaderJob().Run(t.Context(), leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	copiedStaging := u.copier.stagingKey(&u.copier.toolsets, "copied", copiedHash)
	uncopiedStaging := u.copier.stagingKey(&u.copier.toolsets, "uncopied", uncopiedHash)
	got := map[string]bool{
		"copied staging file left":                 u.read(t, copiedStaging) != "<missing>",
		"uncopied staging file left":               u.read(t, uncopiedStaging) != "<missing>",
		"kept line names the uncopied file":        strings.Contains(logged.String(), `msg="runtime bundle sweep: kept a staging file" key=`+uncopiedStaging+` reason="its copy is pending"`),
		"run line counts listed, deleted and kept": strings.Contains(logged.String(), "stagingListed=4 stagingDeleted=3 stagingKept=1"),
	}
	want := map[string]bool{
		"copied staging file left":                 false,
		"uncopied staging file left":               true,
		"kept line names the uncopied file":        true,
		"run line counts listed, deleted and kept": true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("after the sweep of two failed uploads mismatch (-want +got):\n%s\nlog:\n%s", diff, logged.String())
	}
}

type firstCopyHangsStore struct {
	*objectstore.Store
	mu       sync.Mutex
	hungKey  string
	hungFor  time.Duration
	hungSeen bool
}

func (s *firstCopyHangsStore) Copy(ctx context.Context, from, to string, metadata map[string]string) error {
	s.mu.Lock()
	first := !s.hungSeen
	if first {
		s.hungSeen, s.hungKey = true, to
		if deadline, ok := ctx.Deadline(); ok {
			s.hungFor = time.Until(deadline)
		}
	}
	s.mu.Unlock()
	if first {
		return context.DeadlineExceeded
	}
	return s.Store.Copy(ctx, from, to, metadata)
}

func TestTheUploadBehindAHungCopyIsCopiedBeforeItsDiscoveryTimeout(t *testing.T) {
	t.Parallel()
	u := newStagedUploads(t)
	hashes := map[string]string{}
	for _, name := range []string{"first", "second"} {
		pkg := u.f.uploadedToolset(t, name)
		zip, hash := stagedZip(t, "a = "+name)
		u.upload(t, pkg.ID, zip)
		hashes[name] = hash
	}
	zips := &firstCopyHangsStore{Store: u.f.zips}
	u.copier.toolsets.store = zips

	if err := u.copier.LeaderJob().Run(t.Context(), leader.Term{}); err == nil {
		t.Fatal("copy job with a hung copy = nil, want the hung copy's error")
	}

	other := "second"
	if zips.hungKey == packageKey("ns", "second") {
		other = "first"
	}
	if worstWait := runtimeZipCopyInterval + zips.hungFor; zips.hungFor <= 0 || worstWait >= defaultDiscoveryPendingTimeout {
		t.Errorf("longest wait of the upload behind a hung copy = %v (hung copy %v), want less than the discovery timeout %v", worstWait, zips.hungFor, defaultDiscoveryPendingTimeout)
	}
	if got := u.bucketHash(t, other); got != hashes[other] {
		t.Errorf("bucket hash of the upload behind the hung copy = %q, want %q", got, hashes[other])
	}
}

func TestAStaleUploadShowsTheCopyErrorOnlyWhileItsCopyIsPending(t *testing.T) {
	t.Parallel()
	const copyReason = "the uploaded zip could not be copied into place: copy denied by <address> access denied. Check the object store, then upload again."
	tests := []struct {
		name            string
		skill           bool
		copiedAfterward bool
		want            []string
	}{
		{name: "toolset whose copy still fails", want: []string{copyReason}},
		{name: "toolset whose copy succeeded later", copiedAfterward: true, want: []string{"discovery timed out — no tool init events received within the timeout period"}},
		{name: "skill whose copy still fails", skill: true, want: []string{copyReason}},
		{name: "skill whose copy succeeded later", skill: true, copiedAfterward: true, want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newStagedUploads(t)
			ctx := t.Context()
			var skill *store.Skill
			var pkg *ToolsetResponse
			if tc.skill {
				skill = u.f.createdSkill(t, "charts")
				u.f.uploadSkillVersion(t, skill, "one")
			} else {
				pkg = u.f.uploadedToolset(t, "weather")
			}
			u.copier.toolsets.store = failingCopyStore{u.f.zips}
			u.copier.skills.store = failingCopyStore{u.f.zips}
			if err := u.copier.LeaderJob().Run(ctx, leader.Term{}); err == nil {
				t.Fatal("copy job with a failing copy = nil, want an error")
			}
			if tc.copiedAfterward {
				u.copier.toolsets.store = u.f.zips
				u.copier.skills.store = u.f.zips
				other := newRuntimeZipCopier("ns", u.f.zips, u.f.zips, u.f.packages, u.f.skillRepo)
				if err := other.LeaderJob().Run(ctx, leader.Term{}); err != nil {
					t.Fatalf("copy job of the next leader: %v", err)
				}
				for _, table := range []string{"tool_packages", "skills"} {
					if _, err := u.f.db.ExecContext(ctx, `UPDATE `+table+` SET discovery_status = 'pending'`); err != nil {
						t.Fatalf("keep %s pending: %v", table, err)
					}
				}
			}

			cutoff := time.Now().Add(time.Hour).UnixMilli()
			var got []string
			if tc.skill {
				if err := u.f.skills.FailStalePending(ctx, cutoff); err != nil {
					t.Fatalf("FailStalePending: %v", err)
				}
				row, err := u.f.skillRepo.GetByID(ctx, skill.ID)
				if err != nil || row == nil {
					t.Fatalf("GetByID = %v, %v", row, err)
				}
				got = buildSkillResponse(row).DiscoveryErrors
			} else {
				if err := u.f.toolsets.FailStalePending(ctx, cutoff); err != nil {
					t.Fatalf("FailStalePending: %v", err)
				}
				row, err := u.f.packages.GetByID(ctx, pkg.ID)
				if err != nil || row == nil {
					t.Fatalf("GetByID = %v, %v", row, err)
				}
				got = buildToolsetResponse(row, nil, nil).DiscoveryErrors
			}
			if diff := cmp.Diff(tc.want, got, cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("errors shown for a stale upload mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

type readCountingZips struct {
	ResourceStore
	reads       atomic.Int64
	refuseReads atomic.Bool
}

func (z *readCountingZips) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if z.refuseReads.Load() {
		return nil, errors.New("read refused")
	}
	z.reads.Add(1)
	return z.ResourceStore.Get(ctx, key)
}

type liveZipSweepOutcome struct {
	Status string
	Errors string
	Reads  int64
}

func (u *stagedUploads) liveZipSweepOutcome(t *testing.T, id string, zips *readCountingZips) liveZipSweepOutcome {
	t.Helper()
	pkg, err := u.f.packages.GetByID(t.Context(), id)
	if err != nil || pkg == nil {
		t.Fatalf("GetByID(%q) = %v, %v", id, pkg, err)
	}
	return liveZipSweepOutcome{Status: pkg.DiscoveryStatus, Errors: derefStr(pkg.DiscoveryErrors), Reads: zips.reads.Load()}
}

func TestSweepHashesALiveZipAnEarlierReleaseWroteOncePerLeaderTerm(t *testing.T) {
	t.Parallel()
	replaced := `["` + runtimeZipReplacedMsg + `"]`
	tests := []struct {
		name         string
		liveZip      string
		wantTermOne  liveZipSweepOutcome
		wantTermTwo  liveZipSweepOutcome
		refuseFirst  bool
		wantRefused  liveZipSweepOutcome
		keepRecorded bool
	}{
		{
			name:        "the zip is the upload the row names",
			liveZip:     "a = 1",
			wantTermOne: liveZipSweepOutcome{Status: "pending", Reads: 1},
			wantTermTwo: liveZipSweepOutcome{Status: "pending", Reads: 2},
		},
		{
			name:        "the zip is another upload",
			liveZip:     "a = other",
			wantTermOne: liveZipSweepOutcome{Status: "failed", Errors: replaced, Reads: 1},
			wantTermTwo: liveZipSweepOutcome{Status: "failed", Errors: replaced, Reads: 1},
		},
		{
			name:         "the zip carries the hash this release recorded",
			keepRecorded: true,
			wantTermOne:  liveZipSweepOutcome{Status: "pending"},
			wantTermTwo:  liveZipSweepOutcome{Status: "pending"},
		},
		{
			name:        "the zip is another upload and its first read is refused",
			liveZip:     "a = other",
			refuseFirst: true,
			wantRefused: liveZipSweepOutcome{Status: "pending"},
			wantTermOne: liveZipSweepOutcome{Status: "failed", Errors: replaced, Reads: 1},
			wantTermTwo: liveZipSweepOutcome{Status: "failed", Errors: replaced, Reads: 1},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u := newStagedUploads(t)
			pkg, err := u.f.toolsets.Create(t.Context(), CreateToolsetRequest{Name: "weather", Description: "desc"}, "tester")
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			v1, _ := stagedZip(t, "a = 1")
			u.upload(t, pkg.ID, v1)
			u.runCopyJob(t)
			if !tc.keepRecorded {
				fromEarlierRelease, _ := stagedZip(t, tc.liveZip)
				if err := u.f.zips.Put(t.Context(), packageKey("ns", "weather"), strings.NewReader(string(fromEarlierRelease))); err != nil {
					t.Fatalf("Put(live zip without a recorded hash): %v", err)
				}
			}
			zips := &readCountingZips{ResourceStore: u.f.zips}
			sweep := &runtimeBundleSweep{
				toolsetStore: zips, skillStore: zips, toolsets: u.f.packages, skills: u.f.skillRepo, tools: u.f.tools,
				namespace: "ns", logger: slog.New(slog.DiscardHandler), now: time.Now,
			}
			run := func(term uint64) {
				t.Helper()
				if err := sweep.LeaderJob().Run(t.Context(), leader.Term{Number: term}); err != nil {
					t.Fatalf("sweep in term %d: %v", term, err)
				}
			}

			if tc.refuseFirst {
				zips.refuseReads.Store(true)
				run(1)
				zips.refuseReads.Store(false)
				if diff := cmp.Diff(tc.wantRefused, u.liveZipSweepOutcome(t, pkg.ID, zips)); diff != "" {
					t.Errorf("after a sweep whose read of the live zip was refused mismatch (-want +got):\n%s", diff)
				}
			}
			run(1)
			run(1)
			if diff := cmp.Diff(tc.wantTermOne, u.liveZipSweepOutcome(t, pkg.ID, zips)); diff != "" {
				t.Errorf("after two sweeps in leader term 1 mismatch (-want +got):\n%s", diff)
			}
			run(2)
			if diff := cmp.Diff(tc.wantTermTwo, u.liveZipSweepOutcome(t, pkg.ID, zips)); diff != "" {
				t.Errorf("after a sweep in leader term 2 mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
