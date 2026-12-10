// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

func seedBundlePackage(ctx context.Context, t *testing.T, repo *ToolPackageRepo, name string, tools ...string) *ToolPackage {
	t.Helper()
	pkg := newTestPackage(name)
	if err := repo.Create(ctx, pkg); err != nil {
		t.Fatalf("Create(%q): %v", name, err)
	}
	seedBundleFiles(ctx, t, repo, pkg.ID, tools...)
	knownNames, err := knownToolNamesJSON(name, tools)
	if err != nil {
		t.Fatalf("knownToolNamesJSON: %v", err)
	}
	if _, err := repo.db.ExecContext(ctx,
		`UPDATE tool_packages SET content_hash = ?, tool_list_hash = ?, known_tool_names = ? WHERE id = ?`, seededZipHash, seededZipHash, knownNames, pkg.ID,
	); err != nil {
		t.Fatalf("mark the tool list of %q known: %v", name, err)
	}
	return pkg
}

const seededZipHash = "seeded-zip-hash"

func seedBundleFiles(ctx context.Context, t *testing.T, repo *ToolPackageRepo, packageID string, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if err := repo.UpsertToolFile(ctx, &ToolPackageFile{PackageID: packageID, ToolName: tool, SandboxProfile: "standard", TimeoutSeconds: 300}); err != nil {
			t.Fatalf("UpsertToolFile(%q): %v", tool, err)
		}
	}
}

const uploadedZipHash = "zip-hash"

func uploadBundle(ctx context.Context, t *testing.T, repo *ToolPackageRepo, packageID string) {
	t.Helper()
	if err := repo.UpdateZipInfo(ctx, packageID, "python", "ns/str-runtime/toolsets/p/package.zip", "p.zip", 10, "alice"); err != nil {
		t.Fatalf("UpdateZipInfo(%q): %v", packageID, err)
	}
	if err := repo.db.WithTx(ctx, func(tx *dbutil.Tx) error {
		return repo.SetContentHashInTx(ctx, tx, packageID, uploadedZipHash)
	}); err != nil {
		t.Fatalf("SetContentHashInTx(%q): %v", packageID, err)
	}
}

type bundleState struct {
	Status           string
	UploadNumber     int
	LoadFailedUpload int
	ToolListKnown    bool
	Files            []string
}

func readBundleState(ctx context.Context, t *testing.T, repo *ToolPackageRepo, packageID string) bundleState {
	t.Helper()
	pkg, err := repo.GetByID(ctx, packageID)
	if err != nil || pkg == nil {
		t.Fatalf("GetByID(%q) = %v, %v", packageID, pkg, err)
	}
	files, err := repo.GetFilesForPackage(ctx, packageID)
	if err != nil {
		t.Fatalf("GetFilesForPackage(%q): %v", packageID, err)
	}
	state := bundleState{Status: pkg.DiscoveryStatus, UploadNumber: pkg.UploadNumber, LoadFailedUpload: pkg.LoadFailedUpload, Files: []string{},
		ToolListKnown: pkg.ToolListHash != nil && *pkg.ToolListHash != "" && derefTestString(pkg.ContentHash) == *pkg.ToolListHash}
	for _, f := range files {
		state.Files = append(state.Files, f.ToolName)
	}
	return state
}

func TestUploadNumbersTheVersionAndMarksItsToolListUnknown(t *testing.T) {
	db := TestDB(t)
	repo := NewToolPackageRepo(db)
	ctx := t.Context()
	pkg := seedBundlePackage(ctx, t, repo, "pkg-upload", "beta", "alpha")

	uploadBundle(ctx, t, repo, pkg.ID)
	want := bundleState{Status: "pending", UploadNumber: 1, Files: []string{}}
	if diff := cmp.Diff(want, readBundleState(ctx, t, repo, pkg.ID)); diff != "" {
		t.Errorf("package after the first upload mismatch (-want +got):\n%s", diff)
	}

	seedBundleFiles(ctx, t, repo, pkg.ID, "gamma")
	announceComplete(ctx, t, repo, "pkg-upload", "gamma")
	uploadBundle(ctx, t, repo, pkg.ID)
	want = bundleState{Status: "pending", UploadNumber: 2, Files: []string{}}
	if diff := cmp.Diff(want, readBundleState(ctx, t, repo, pkg.ID)); diff != "" {
		t.Errorf("package after the same zip was uploaded again mismatch (-want +got):\n%s", diff)
	}
}

func TestFailedLoadSticksToItsUpload(t *testing.T) {
	tests := []struct {
		name           string
		reportedUpload int
		reportedHash   string
		wantRecorded   bool
		wantAfterInit  bundleState
		wantAfterNext  bundleState
	}{
		{
			name:           "report for the current upload fails the package until the next upload",
			reportedUpload: 1,
			reportedHash:   uploadedZipHash,
			wantRecorded:   true,
			wantAfterInit:  bundleState{Status: "failed", UploadNumber: 1, LoadFailedUpload: 1, Files: []string{"echo"}},
			wantAfterNext:  bundleState{Status: "ready", UploadNumber: 2, LoadFailedUpload: 1, ToolListKnown: true, Files: []string{"echo"}},
		},
		{
			name:           "report for an older upload is ignored",
			reportedUpload: 7,
			reportedHash:   uploadedZipHash,
			wantRecorded:   false,
			wantAfterInit:  bundleState{Status: "ready", UploadNumber: 1, ToolListKnown: true, Files: []string{"echo"}},
			wantAfterNext:  bundleState{Status: "ready", UploadNumber: 2, ToolListKnown: true, Files: []string{"echo"}},
		},
		{
			name:           "report for another zip under the current upload number is ignored",
			reportedUpload: 1,
			reportedHash:   "other-zip-hash",
			wantRecorded:   false,
			wantAfterInit:  bundleState{Status: "ready", UploadNumber: 1, ToolListKnown: true, Files: []string{"echo"}},
			wantAfterNext:  bundleState{Status: "ready", UploadNumber: 2, ToolListKnown: true, Files: []string{"echo"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := TestDB(t)
			repo := NewToolPackageRepo(db)
			ctx := t.Context()
			pkg := seedBundlePackage(ctx, t, repo, "pkg-fail")
			uploadBundle(ctx, t, repo, pkg.ID)

			recorded, err := repo.FailLoad(ctx, pkg.ID, BundleVersion{ContentHash: tc.reportedHash, UploadNumber: tc.reportedUpload}, "setup failed")
			if err != nil || recorded != tc.wantRecorded {
				t.Fatalf("FailLoad(upload %d) = %t, %v, want %t, nil", tc.reportedUpload, recorded, err, tc.wantRecorded)
			}
			seedBundleFiles(ctx, t, repo, pkg.ID, "echo")
			announceComplete(ctx, t, repo, "pkg-fail", "echo")
			if diff := cmp.Diff(tc.wantAfterInit, readBundleState(ctx, t, repo, pkg.ID)); diff != "" {
				t.Errorf("package after a tool announced itself mismatch (-want +got):\n%s", diff)
			}

			uploadBundle(ctx, t, repo, pkg.ID)
			seedBundleFiles(ctx, t, repo, pkg.ID, "echo")
			announceComplete(ctx, t, repo, "pkg-fail", "echo")
			if diff := cmp.Diff(tc.wantAfterNext, readBundleState(ctx, t, repo, pkg.ID)); diff != "" {
				t.Errorf("package after the next upload mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFailLoadRecordsOneReportPerUpload(t *testing.T) {
	db := TestDB(t)
	repo := NewToolPackageRepo(db)
	ctx := t.Context()
	pkg := seedBundlePackage(ctx, t, repo, "pkg-twice")
	uploadBundle(ctx, t, repo, pkg.ID)

	version := BundleVersion{ContentHash: uploadedZipHash, UploadNumber: 1}
	first, firstErr := repo.FailLoad(ctx, pkg.ID, version, "setup failed")
	second, secondErr := repo.FailLoad(ctx, pkg.ID, version, "setup failed")
	if !first || second || firstErr != nil || secondErr != nil {
		t.Errorf("FailLoad twice for upload 1 = %t (%v), %t (%v), want true, false", first, firstErr, second, secondErr)
	}
}

func seedTool(ctx context.Context, t *testing.T, repo *ToolRepo, name, status string, updated time.Time) {
	t.Helper()
	if err := repo.Create(ctx, &Tool{Name: name, Origin: "filesystem", Status: status, CreatedBy: "system", UpdatedBy: "system", UpdatedTime: updated.UnixMilli()}); err != nil {
		t.Fatalf("Create(tool %q): %v", name, err)
	}
}

func toolStatuses(ctx context.Context, t *testing.T, repo *ToolRepo, names ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, name := range names {
		tool, err := repo.GetByName(ctx, name)
		if err != nil {
			t.Fatalf("GetByName(%q): %v", name, err)
		}
		if tool != nil {
			got[name] = tool.Status
		}
	}
	return got
}

func TestSkillUploadNumberAndFailedLoad(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	ctx := t.Context()
	if err := repo.Create(ctx, &Skill{Name: "sk", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	if err := db.WithTx(ctx, func(tx *dbutil.Tx) error { return repo.StartUploadInTx(ctx, tx, "sk") }); err != nil {
		t.Fatalf("StartUploadInTx: %v", err)
	}

	stale, staleErr := repo.FailLoad(ctx, "sk", BundleVersion{UploadNumber: 9}, "not a zip")
	current, currentErr := repo.FailLoad(ctx, "sk", BundleVersion{UploadNumber: 1}, "not a zip")
	if stale || !current || staleErr != nil || currentErr != nil {
		t.Fatalf("FailLoad(upload 9), FailLoad(upload 1) = %t (%v), %t (%v), want false, true", stale, staleErr, current, currentErr)
	}
	skill, err := repo.GetByName(ctx, "sk")
	if err != nil || skill == nil {
		t.Fatalf("GetByName(sk) = %v, %v", skill, err)
	}
	type skillState struct {
		Status           string
		UploadNumber     int
		LoadFailedUpload int
	}
	want := skillState{Status: "failed", UploadNumber: 1, LoadFailedUpload: 1}
	if diff := cmp.Diff(want, skillState{skill.DiscoveryStatus, skill.UploadNumber, skill.LoadFailedUpload}); diff != "" {
		t.Errorf("skill after a failed load mismatch (-want +got):\n%s", diff)
	}
}

func TestUploadThroughAGatewayFromMainStartsAFailedToolsetOver(t *testing.T) {
	db := TestDB(t)
	repo := NewToolPackageRepo(db)
	ctx := t.Context()
	pkg := seedBundlePackage(ctx, t, repo, "pkg-main")
	uploadBundle(ctx, t, repo, pkg.ID)
	if recorded, err := repo.FailLoad(ctx, pkg.ID, BundleVersion{ContentHash: uploadedZipHash, UploadNumber: 1}, "setup failed"); err != nil || !recorded {
		t.Fatalf("FailLoad(upload 1) = %t, %v, want true, nil", recorded, err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE tool_packages SET content_hash = 'zip-from-main', discovery_status = 'pending', discovery_errors = NULL WHERE id = ?`, pkg.ID,
	); err != nil {
		t.Fatalf("upload the way a gateway from main does: %v", err)
	}

	if err := repo.SetFailedDiscovery(ctx, pkg.ID, "one tool of the zip from main failed"); err != nil {
		t.Fatalf("SetFailedDiscovery: %v", err)
	}
	listedFailed := listedAsFailed(ctx, t, repo, "pkg-main")
	seedBundleFiles(ctx, t, repo, pkg.ID, "echo")
	announceComplete(ctx, t, repo, "pkg-main", "echo")
	statusAfterAnnouncement := readBundleState(ctx, t, repo, pkg.ID).Status
	failedAgain, err := repo.FailLoad(ctx, pkg.ID, BundleVersion{ContentHash: "zip-from-main", UploadNumber: 1}, "setup failed")
	if err != nil {
		t.Fatalf("FailLoad(zip from main): %v", err)
	}

	type outcome struct {
		ListedAsFailed          bool
		StatusAfterAnnouncement string
		FailedAgain             bool
	}
	want := outcome{ListedAsFailed: false, StatusAfterAnnouncement: "ready", FailedAgain: true}
	got := outcome{ListedAsFailed: listedFailed, StatusAfterAnnouncement: statusAfterAnnouncement, FailedAgain: failedAgain}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("toolset after an upload through a gateway from main mismatch (-want +got):\n%s", diff)
	}
}

func listedAsFailed(ctx context.Context, t *testing.T, repo *ToolPackageRepo, name string) bool {
	t.Helper()
	rows, err := repo.ListRuntimeBundles(ctx)
	if err != nil {
		t.Fatalf("ListRuntimeBundles: %v", err)
	}
	for _, row := range rows {
		if row.Name == name {
			return row.LoadFailed()
		}
	}
	t.Fatalf("ListRuntimeBundles has no row %q", name)
	return false
}

func TestSkillUploadThroughAGatewayFromMainStartsAFailedSkillOver(t *testing.T) {
	db := TestDB(t)
	repo := NewSkillRepo(db)
	ctx := t.Context()
	if err := repo.Create(ctx, &Skill{Name: "sk-main", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	if err := db.WithTx(ctx, func(tx *dbutil.Tx) error {
		if err := repo.StartUploadInTx(ctx, tx, "sk-main"); err != nil {
			return err
		}
		return repo.SetContentHashInTx(ctx, tx, "sk-main", uploadedZipHash)
	}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if failed, err := repo.FailLoad(ctx, "sk-main", BundleVersion{ContentHash: uploadedZipHash, UploadNumber: 1}, "not a zip"); err != nil || !failed {
		t.Fatalf("FailLoad(upload 1) = %t, %v, want true, nil", failed, err)
	}
	if _, err := db.ExecContext(ctx,
		`UPDATE skills SET content_hash = 'zip-from-main', discovery_status = 'pending' WHERE name = 'sk-main'`,
	); err != nil {
		t.Fatalf("upload the way a gateway from main does: %v", err)
	}

	rows, err := repo.ListRuntimeBundles(ctx)
	if err != nil || len(rows) != 1 {
		t.Fatalf("ListRuntimeBundles = %v, %v, want one row", rows, err)
	}
	failedAgain, err := repo.FailLoad(ctx, "sk-main", BundleVersion{ContentHash: "zip-from-main", UploadNumber: 1}, "not a zip")
	if err != nil {
		t.Fatalf("FailLoad(zip from main): %v", err)
	}
	if rows[0].LoadFailed() || !failedAgain {
		t.Errorf("after an upload through a gateway from main: listed as failed %t, can fail again %t, want false, true", rows[0].LoadFailed(), failedAgain)
	}
}

func TestFailMissingZipFailsOnlyTheCopiedUploadItLookedAt(t *testing.T) {
	tests := []struct {
		name       string
		bucketHash string
		lookedAt   string
		wantFailed bool
	}{
		{name: "copied upload the sweep looked at is failed", bucketHash: uploadedZipHash, lookedAt: uploadedZipHash, wantFailed: true},
		{name: "upload whose copy is pending is left alone", bucketHash: "", lookedAt: uploadedZipHash},
		{name: "newer upload than the one the sweep looked at is left alone", bucketHash: uploadedZipHash, lookedAt: "older-zip"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := TestDB(t)
			repo := NewToolPackageRepo(db)
			ctx := t.Context()
			pkg := seedBundlePackage(ctx, t, repo, "pkg-sweep")
			uploadBundle(ctx, t, repo, pkg.ID)
			if _, err := db.ExecContext(ctx, `UPDATE tool_packages SET bucket_hash = NULLIF(?, '') WHERE id = ?`, tc.bucketHash, pkg.ID); err != nil {
				t.Fatalf("set bucket_hash: %v", err)
			}

			failed, err := repo.FailMissingZip(ctx, "pkg-sweep", tc.lookedAt, "zip missing")

			if err != nil || failed != tc.wantFailed {
				t.Errorf("FailMissingZip = %t, %v, want %t, nil", failed, err, tc.wantFailed)
			}
		})
	}
}

func TestAFailedUploadFromAGatewayThatNumbersNoUploadsLeavesTheCopyJob(t *testing.T) {
	db := TestDB(t)
	packages := NewToolPackageRepo(db)
	skills := NewSkillRepo(db)
	ctx := t.Context()
	pkg := seedBundlePackage(ctx, t, packages, "pkg-main", "tool")
	if err := db.WithTx(ctx, func(tx *dbutil.Tx) error {
		return packages.SetContentHashInTx(ctx, tx, pkg.ID, uploadedZipHash)
	}); err != nil {
		t.Fatalf("SetContentHashInTx(toolset): %v", err)
	}
	if err := skills.Create(ctx, &Skill{Name: "skill-main", Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	if err := db.WithTx(ctx, func(tx *dbutil.Tx) error {
		return skills.SetContentHashInTx(ctx, tx, "skill-main", uploadedZipHash)
	}); err != nil {
		t.Fatalf("SetContentHashInTx(skill): %v", err)
	}
	unnumbered := BundleVersion{ContentHash: uploadedZipHash}

	if _, err := packages.FailLoadByName(ctx, "pkg-main", unnumbered, "replaced"); err != nil {
		t.Fatalf("FailLoadByName(toolset): %v", err)
	}
	if _, err := skills.FailLoadByName(ctx, "skill-main", unnumbered, "replaced"); err != nil {
		t.Fatalf("FailLoadByName(skill): %v", err)
	}

	pendingToolsets, err := packages.NamesWithCopyPending(ctx)
	if err != nil {
		t.Fatalf("NamesWithCopyPending(toolsets): %v", err)
	}
	pendingSkills, err := skills.NamesWithCopyPending(ctx)
	if err != nil {
		t.Fatalf("NamesWithCopyPending(skills): %v", err)
	}
	if diff := cmp.Diff(map[string][]string{"toolsets": nil, "skills": nil}, map[string][]string{"toolsets": pendingToolsets, "skills": pendingSkills}, cmpopts.EquateEmpty()); diff != "" {
		t.Errorf("uploads still waiting for a copy after their failure mismatch (-want +got):\n%s", diff)
	}
}

func announceComplete(ctx context.Context, t *testing.T, repo *ToolPackageRepo, name string, tools ...string) AnnouncementOutcome {
	t.Helper()
	pkg, err := repo.GetByName(ctx, name)
	if err != nil || pkg == nil {
		t.Fatalf("GetByName(%q) = %v, %v", name, pkg, err)
	}
	out, err := repo.ApplyCurrentAnnouncement(ctx, ToolAnnouncement{
		PackageName: name, ContentHash: derefTestString(pkg.ContentHash), PackageTools: tools, Complete: true, MayBecomeReady: true,
	})
	if err != nil {
		t.Fatalf("ApplyCurrentAnnouncement(%q): %v", name, err)
	}
	return out
}

func derefTestString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func TestOnlyACompleteAnnouncementOfTheCurrentUploadMakesItsToolListKnown(t *testing.T) {
	db := TestDB(t)
	repo := NewToolPackageRepo(db)
	ctx := t.Context()
	pkg := seedBundlePackage(ctx, t, repo, "pkg-drop", "kept", "dropped")
	uploadBundle(ctx, t, repo, pkg.ID)
	announce := func(a ToolAnnouncement) AnnouncementOutcome {
		t.Helper()
		a.PackageName, a.PackageTools, a.MayBecomeReady = "pkg-drop", []string{"kept", "added"}, true
		out, err := repo.ApplyCurrentAnnouncement(ctx, a)
		if err != nil {
			t.Fatalf("ApplyCurrentAnnouncement: %v", err)
		}
		return out
	}

	stale := announce(ToolAnnouncement{ContentHash: "older-zip", File: &ToolPackageFile{ToolName: "dropped", SandboxProfile: "standard"}, Complete: true})
	afterStale := readBundleState(ctx, t, repo, pkg.ID)
	announce(ToolAnnouncement{ContentHash: uploadedZipHash, File: &ToolPackageFile{ToolName: "kept", SandboxProfile: "standard"}})
	partial := announce(ToolAnnouncement{ContentHash: uploadedZipHash, File: &ToolPackageFile{ToolName: "added", SandboxProfile: "standard"}})
	afterPartial := readBundleState(ctx, t, repo, pkg.ID)
	complete := announce(ToolAnnouncement{ContentHash: uploadedZipHash, Complete: true})

	type outcome struct {
		Stale        AnnouncementOutcome
		AfterStale   bundleState
		Partial      AnnouncementOutcome
		AfterPartial bundleState
		Complete     AnnouncementOutcome
		AfterAll     bundleState
	}
	want := outcome{
		Stale:        AnnouncementOutcome{},
		AfterStale:   bundleState{Status: "pending", UploadNumber: 1, Files: []string{}},
		Partial:      AnnouncementOutcome{Applied: true, BecameReady: true},
		AfterPartial: bundleState{Status: "ready", UploadNumber: 1, Files: []string{"added", "kept"}},
		Complete:     AnnouncementOutcome{Applied: true, ListBecameKnown: true},
		AfterAll:     bundleState{Status: "ready", UploadNumber: 1, ToolListKnown: true, Files: []string{"added", "kept"}},
	}
	got := outcome{Stale: stale, AfterStale: afterStale, Partial: partial, AfterPartial: afterPartial, Complete: complete, AfterAll: readBundleState(ctx, t, repo, pkg.ID)}
	if diff := cmp.Diff(want, got, cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("announcements mismatch (-want +got):\n%s", diff)
	}
}

func TestGoneNamesAreOwnedNamesNoCurrentVersionLists(t *testing.T) {
	db := TestDB(t)
	packages := NewToolPackageRepo(db)
	skills := NewSkillRepo(db)
	tools := NewToolRepo(db)
	ctx := t.Context()
	seedBundlePackage(ctx, t, packages, "pk", "tool")
	seedBundlePackage(ctx, t, packages, "pk_", "tool")
	bundled := `[{"tool_name":"sk__draw"}]`
	if err := skills.Create(ctx, &Skill{Name: "sk", Origin: "platform", DiscoveryStatus: "ready", BundledTools: &bundled, CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE skills SET content_hash = ?, tool_list_hash = ?, known_tool_names = ? WHERE name = ?`, seededZipHash, seededZipHash, `["sk__draw"]`, "sk"); err != nil {
		t.Fatalf("mark the skill's tool list known: %v", err)
	}
	owned := map[BundleOwner][]string{
		{Kind: BundleKindToolset, Name: "pk"}:      {"pk__tool", "pk__old"},
		{Kind: BundleKindToolset, Name: "pk_"}:     {"pk___tool", "pk___old"},
		{Kind: BundleKindToolset, Name: "deleted"}: {"deleted__tool"},
		{Kind: BundleKindSkill, Name: "sk"}:        {"sk__draw", "draw", "sk__erase", "erase"},
		{Kind: BundleKindSkill, Name: "builtin"}:   {"builtin__make"},
	}
	for owner, names := range owned {
		if err := tools.RecordOwnedNames(ctx, owner, names); err != nil {
			t.Fatalf("RecordOwnedNames(%v): %v", owner, err)
		}
	}
	seedTool(ctx, t, tools, "web_search", "available", time.Now())
	if err := tools.RecordOwnedNames(ctx, BundleOwner{Kind: BundleKindToolset, Name: "pk"}, []string{"sk__draw"}); err != nil {
		t.Fatalf("RecordOwnedNames(a second owner): %v", err)
	}

	gone, err := tools.ComputeGoneNames(ctx, map[string]struct{}{"builtin": {}})
	if err != nil {
		t.Fatalf("ComputeGoneNames: %v", err)
	}
	if diff := cmp.Diff([]string{"deleted__tool", "erase", "pk___old", "pk__old", "sk__erase"}, gone); diff != "" {
		t.Errorf("gone names mismatch (-want +got):\n%s", diff)
	}
}

func TestDeleteUnlistedOwnedBeforeRemovesOnlyOldUnlistedRows(t *testing.T) {
	db := TestDB(t)
	packages := NewToolPackageRepo(db)
	tools := NewToolRepo(db)
	ctx := t.Context()
	seedBundlePackage(ctx, t, packages, "kept", "tool")
	now := time.Now()
	for name, age := range map[string]time.Duration{"old__gone": 31, "new__gone": 29, "kept__tool": 31} {
		seedTool(ctx, t, tools, name, "available", now.Add(-age*24*time.Hour))
		bundle := map[string]string{"old__gone": "old", "new__gone": "new", "kept__tool": "kept"}[name]
		if err := tools.RecordOwnedNames(ctx, BundleOwner{Kind: BundleKindToolset, Name: bundle}, []string{name}); err != nil {
			t.Fatalf("RecordOwnedNames(%q): %v", name, err)
		}
	}
	seedTool(ctx, t, tools, "builtin_tool", "available", now.Add(-60*24*time.Hour))

	deleted, err := tools.DeleteUnlistedOwnedBefore(ctx, nil, now.Add(-30*24*time.Hour).UnixMilli())
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteUnlistedOwnedBefore = %d, %v, want 1, nil", deleted, err)
	}
	want := map[string]string{"new__gone": "available", "kept__tool": "available", "builtin_tool": "available"}
	if diff := cmp.Diff(want, toolStatuses(ctx, t, tools, "old__gone", "new__gone", "kept__tool", "builtin_tool")); diff != "" {
		t.Errorf("tools left mismatch (-want +got):\n%s", diff)
	}
}

func TestNamesOfAToolsetOrSkillWhoseToolListIsNotKnownAreNotGone(t *testing.T) {
	db := TestDB(t)
	packages := NewToolPackageRepo(db)
	skills := NewSkillRepo(db)
	tools := NewToolRepo(db)
	ctx := t.Context()
	recreated := newTestPackage("recreated")
	if err := packages.Create(ctx, recreated); err != nil {
		t.Fatalf("Create(recreated): %v", err)
	}
	updated := seedBundlePackage(ctx, t, packages, "updated", "kept")
	uploadBundle(ctx, t, packages, updated.ID)
	skillHash := "skill-zip"
	bundled := `[{"tool_name":"uploading__kept"}]`
	if err := skills.Create(ctx, &Skill{Name: "uploading", Origin: "platform", DiscoveryStatus: "pending", BundledTools: &bundled, ContentHash: &skillHash, CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	owned := map[BundleOwner][]string{
		{Kind: BundleKindToolset, Name: "recreated"}: {"recreated__tool"},
		{Kind: BundleKindToolset, Name: "updated"}:   {"updated__kept", "updated__dropped"},
		{Kind: BundleKindSkill, Name: "uploading"}:   {"uploading__kept", "uploading__dropped", "dropped"},
	}
	for owner, names := range owned {
		if err := tools.RecordOwnedNames(ctx, owner, names); err != nil {
			t.Fatalf("RecordOwnedNames(%v): %v", owner, err)
		}
	}

	gone, err := tools.ComputeGoneNames(ctx, nil)
	if err != nil {
		t.Fatalf("ComputeGoneNames: %v", err)
	}
	if diff := cmp.Diff([]string{}, gone); diff != "" {
		t.Errorf("gone names while no tool list is known mismatch (-want +got):\n%s", diff)
	}

	seedBundleFiles(ctx, t, packages, updated.ID, "kept")
	announceComplete(ctx, t, packages, "updated", "kept")
	gone, err = tools.ComputeGoneNames(ctx, nil)
	if err != nil {
		t.Fatalf("ComputeGoneNames after the complete list: %v", err)
	}
	if diff := cmp.Diff([]string{"updated__dropped"}, gone); diff != "" {
		t.Errorf("gone names once the updated toolset's list is known mismatch (-want +got):\n%s", diff)
	}
}

func TestAStatusWriteToFailedThatIsNotAVerdictClearsTheVerdictOnlyWhenTheRowWasNotFailed(t *testing.T) {
	tests := []struct {
		name              string
		pendingWriteFirst bool
		wantFailed        bool
	}{
		{name: "a pending write from an older gateway, then a per-tool failure, is not failed for everyone", pendingWriteFirst: true, wantFailed: false},
		{name: "a per-tool failure on a row failed for everyone keeps the verdict", wantFailed: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := TestDB(t)
			repo := NewToolPackageRepo(db)
			ctx := t.Context()
			pkg := seedBundlePackage(ctx, t, repo, "pkg-verdict")
			uploadBundle(ctx, t, repo, pkg.ID)
			if recorded, err := repo.FailLoad(ctx, pkg.ID, BundleVersion{ContentHash: uploadedZipHash, UploadNumber: 1}, "setup failed"); err != nil || !recorded {
				t.Fatalf("FailLoad = %t, %v", recorded, err)
			}

			if tc.pendingWriteFirst {
				if err := repo.UpdateDiscoveryStatus(ctx, pkg.ID, "pending", nil); err != nil {
					t.Fatalf("UpdateDiscoveryStatus(pending): %v", err)
				}
			}
			if err := repo.SetFailedDiscovery(ctx, pkg.ID, "one tool failed"); err != nil {
				t.Fatalf("SetFailedDiscovery: %v", err)
			}

			got, err := repo.GetByID(ctx, pkg.ID)
			if err != nil || got == nil {
				t.Fatalf("GetByID = %v, %v", got, err)
			}
			failed := LoadFailedForEveryone(FailedLoad{Upload: got.LoadFailedUpload, Hash: got.LoadFailedHash}, got.UploadNumber, got.ContentHash, got.DiscoveryStatus)
			if failed != tc.wantFailed {
				t.Errorf("failed for everyone = %t, want %t (status %q)", failed, tc.wantFailed, got.DiscoveryStatus)
			}
		})
	}
}

func TestDeleteUnlistedOwnedBeforeDeletesMoreRowsThanOneQueryCanName(t *testing.T) {
	db := TestDB(t)
	tools := NewToolRepo(db)
	ctx := t.Context()
	old := time.Now().Add(-31 * 24 * time.Hour)
	names := make([]string, dbutil.InClauseCap+500)
	for i := range names {
		names[i] = fmt.Sprintf("gone__tool%04d", i)
		seedTool(ctx, t, tools, names[i], "available", old)
	}
	if err := tools.RecordOwnedNames(ctx, BundleOwner{Kind: BundleKindToolset, Name: "gone"}, names); err != nil {
		t.Fatalf("RecordOwnedNames: %v", err)
	}

	deleted, err := tools.DeleteUnlistedOwnedBefore(ctx, nil, time.Now().Add(-30*24*time.Hour).UnixMilli())
	if err != nil || deleted != int64(len(names)) {
		t.Errorf("DeleteUnlistedOwnedBefore = %d, %v, want %d, nil", deleted, err, len(names))
	}
}
