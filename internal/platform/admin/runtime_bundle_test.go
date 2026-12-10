// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
	"github.com/SolaceProducts/solace-agent-mesh/internal/objectstore"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

type bundleFixture struct {
	db        *store.DB
	toolsets  *ToolsetService
	skills    *SkillService
	packages  *store.ToolPackageRepo
	skillRepo *store.SkillRepo
	tools     *store.ToolRepo
	outbox    *store.OutboxRepo
	zips      *objectstore.Store
	published int
}

func newBundleFixture(t *testing.T) *bundleFixture {
	t.Helper()
	db := testOpenDB(t)
	logger := slog.New(slog.DiscardHandler)
	f := &bundleFixture{
		db:        db,
		packages:  store.NewToolPackageRepo(db),
		skillRepo: store.NewSkillRepo(db),
		tools:     store.NewToolRepo(db),
		outbox:    store.NewOutboxRepo(db),
		zips:      objectstore.NewStore(objectstore.NewMemoryClient()),
	}
	f.toolsets = NewToolsetService(db, f.packages, newToolsetStorage(f.zips, logger), f.outbox, "ns", logger)
	f.toolsets.SetToolRepo(f.tools)
	f.toolsets.SetRuntimeStatePublisher(func(context.Context) { f.published++ })
	f.skills = NewSkillService(db, f.skillRepo, logger)
	f.skills.WithOutbox(f.outbox)
	f.skills.WithStorage(f.zips, "ns")
	f.skills.SetToolRepo(f.tools)
	return f
}

func (f *bundleFixture) uploadedToolset(t *testing.T, name string) *ToolsetResponse {
	t.Helper()
	pkg, err := f.toolsets.Create(t.Context(), CreateToolsetRequest{Name: name, Description: "desc"}, "tester")
	if err != nil {
		t.Fatalf("Create(%q): %v", name, err)
	}
	f.upload(t, pkg.ID)
	return pkg
}

func (f *bundleFixture) upload(t *testing.T, id string) {
	t.Helper()
	if err := f.toolsets.Upload(t.Context(), id, "pkg.zip", buildValidZIP(t, map[string][]byte{"a.py": []byte("a = 1")}), "tester"); err != nil {
		t.Fatalf("Upload(%q): %v", id, err)
	}
}

func (f *bundleFixture) announce(t *testing.T, tool string, packageTools ...string) {
	t.Helper()
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
	handler.OnToolInit(t.Context(), remotetool.InitParams{ToolName: tool, Description: "does a thing", PackageToolNames: packageTools})
}

func (f *bundleFixture) toolStatuses(t *testing.T, names ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, name := range names {
		tool, err := f.tools.GetByName(t.Context(), name)
		if err != nil {
			t.Fatalf("GetByName(%q): %v", name, err)
		}
		if tool != nil {
			got[name] = tool.Status
		}
	}
	return got
}

func (f *bundleFixture) lastOutboxPayload(t *testing.T, eventType string) string {
	t.Helper()
	events, err := f.outbox.GetDispatchable(t.Context(), 100)
	if err != nil {
		t.Fatalf("GetDispatchable: %v", err)
	}
	payload := ""
	for _, e := range events {
		if e.EventType == eventType {
			payload = e.Payload
		}
	}
	return payload
}

func (f *bundleFixture) toolsetHash(t *testing.T, id string) string {
	t.Helper()
	pkg, err := f.packages.GetByID(t.Context(), id)
	if err != nil || pkg == nil || pkg.ContentHash == nil {
		t.Fatalf("GetByID(%q) = %v, %v, want a row with a content hash", id, pkg, err)
	}
	return *pkg.ContentHash
}

func (f *bundleFixture) toolsetStatus(t *testing.T, id string) string {
	t.Helper()
	pkg, err := f.packages.GetByID(t.Context(), id)
	if err != nil || pkg == nil {
		t.Fatalf("GetByID(%q) = %v, %v", id, pkg, err)
	}
	return pkg.DiscoveryStatus
}

func TestToolsetDeleteMakesItsToolsGoneAndKeepsTheZipForTheOutbox(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	pkg := f.uploadedToolset(t, "weather")
	v1 := f.toolsetHash(t, pkg.ID)
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__radar", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	speaker := f.uploadedToolset(t, "weatherman")
	f.announceLoaded(t, loadedAnnouncement{tool: "weatherman__speak", contentHash: f.toolsetHash(t, speaker.ID), packageTools: []string{"speak"}})
	workflowID := seedWorkflowRow(t, store.NewWorkflowRepo(f.db), "uses weather")
	if _, err := f.db.ExecContext(ctx, `INSERT INTO workflow_toolsets (workflow_id, toolset) VALUES (?, 'weather')`, workflowID); err != nil {
		t.Fatalf("seed workflow_toolsets: %v", err)
	}

	if err := f.toolsets.Delete(ctx, pkg.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	if diff := cmp.Diff([]string{"weather__forecast", "weather__radar"}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names after the delete mismatch (-want +got):\n%s", diff)
	}
	if payload := f.lastOutboxPayload(t, "tool.deleted"); !strings.Contains(payload, `"name":"weather"`) || strings.Contains(payload, "toolNames") {
		t.Errorf("tool.deleted payload = %s, want name weather and no tool names", payload)
	}
	links, err := f.packages.GetWorkflowIDsUsingPackage(ctx, "weather")
	if err != nil || len(links) != 0 {
		t.Errorf("workflow links to the deleted toolset = %v, %v, want none", links, err)
	}
	if !keyExists(ctx, t, f.zips, packageKey("ns", "weather")) {
		t.Error("zip was deleted inside Delete, want it left to the outbox step")
	}
}

type rowDeletingStore struct {
	ResourceStore
	afterPut func()
}

func (s rowDeletingStore) Put(ctx context.Context, key string, r io.Reader) error {
	err := s.ResourceStore.Put(ctx, key, r)
	s.afterPut()
	return err
}

func TestUploadWhoseTransactionFailsLeavesTheZipInPlace(t *testing.T) {
	t.Parallel()
	db := testOpenDB(t)
	repo := store.NewToolPackageRepo(db)
	zips := objectstore.NewStore(objectstore.NewMemoryClient())
	logger := slog.New(slog.DiscardHandler)
	var packageID string
	failing := rowDeletingStore{ResourceStore: zips, afterPut: func() { _ = repo.Delete(context.Background(), packageID) }}
	svc := NewToolsetService(db, repo, newToolsetStorage(failing, logger), nil, "ns", logger)
	pkg, err := svc.Create(t.Context(), CreateToolsetRequest{Name: "weather", Description: "desc"}, "tester")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	packageID = pkg.ID

	err = svc.Upload(t.Context(), pkg.ID, "pkg.zip", buildValidZIP(t, map[string][]byte{"a.py": []byte("a = 1")}), "tester")

	if err == nil {
		t.Fatal("Upload with a row deleted before its transaction = nil, want an error")
	}
	if !keyExists(t.Context(), t, zips, packageKey("ns", "weather")) {
		t.Error("zip was deleted after the upload transaction failed, want it left in place")
	}
}

func TestFailedLoadReportFailsTheToolsetUntilTheNextUpload(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name           string
		reportedKind   string
		reportedHash   string
		reportedUpload int
		deliveries     int
		wantStatus     string
		wantPublished  int
	}{
		{name: "report for the current upload is sticky and tells the STRs", reportedKind: remotetool.BundleKindToolset, reportedUpload: 1, wantStatus: "failed", wantPublished: 1},
		{name: "the same report delivered again tells the STRs again", reportedKind: remotetool.BundleKindToolset, reportedUpload: 1, deliveries: 2, wantStatus: "failed", wantPublished: 2},
		{name: "report for an older upload changes nothing", reportedKind: remotetool.BundleKindToolset, reportedUpload: 5, wantStatus: "ready"},
		{name: "report for another zip changes nothing", reportedKind: remotetool.BundleKindToolset, reportedHash: "other-zip", reportedUpload: 1, wantStatus: "ready"},
		{name: "report about a skill of the same name changes nothing", reportedKind: remotetool.BundleKindSkill, reportedUpload: 1, wantStatus: "ready"},
		{name: "report that names no kind changes nothing", reportedUpload: 1, wantStatus: "ready"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			pkg := f.uploadedToolset(t, "weather")
			published := 0
			handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
			handler.SetRuntimeStatePublisher(func(context.Context) { published++ })

			hash := tc.reportedHash
			if hash == "" {
				hash = f.toolsetHash(t, pkg.ID)
			}
			for range max(tc.deliveries, 1) {
				handler.OnToolFailed(t.Context(), remotetool.FailedDiscoveryParams{
					ToolName: "weather___setup", ErrorMessage: "setup failed",
					Kind: tc.reportedKind, ContentHash: hash, UploadNumber: tc.reportedUpload,
				})
			}
			f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: f.toolsetHash(t, pkg.ID), packageTools: []string{"forecast"}})

			if got := f.toolsetStatus(t, pkg.ID); got != tc.wantStatus || published != tc.wantPublished {
				t.Errorf("status, state publishes after a failed-load report and an announcement = %q, %d, want %q, %d",
					got, published, tc.wantStatus, tc.wantPublished)
			}

			f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: f.uploadContent(t, pkg.ID, "a = 2"), packageTools: []string{"forecast"}})
			if got := f.toolsetStatus(t, pkg.ID); got != "ready" {
				t.Errorf("status after the next upload announced its tool = %q, want ready", got)
			}
		})
	}
}

func TestToolAnnouncementIsCheckedAgainstTheCurrentUploadBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	const currentUpload = "<current upload>"
	tests := []struct {
		name          string
		kind          string
		hash          string
		wantToolRow   bool
		wantToolFiles []string
	}{
		{name: "toolset tool of the current upload is recorded", kind: remotetool.BundleKindToolset, hash: currentUpload, wantToolRow: true, wantToolFiles: []string{"forecast"}},
		{name: "toolset tool of another upload is ignored", kind: remotetool.BundleKindToolset, hash: "older-zip", wantToolFiles: []string{}},
		{name: "skill tool under a toolset's name is not a toolset tool", kind: remotetool.BundleKindSkill, hash: currentUpload, wantToolFiles: []string{}},
		{name: "announcement without a hash updates the tools row and not the toolset", wantToolRow: true, wantToolFiles: []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			pkg := f.uploadedToolset(t, "weather")
			handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))

			hash := tc.hash
			if hash == currentUpload {
				hash = f.toolsetHash(t, pkg.ID)
			}
			handler.OnToolInit(t.Context(), remotetool.InitParams{
				ToolName: "weather__forecast", Description: "does a thing", PackageToolNames: []string{"forecast"},
				Kind: tc.kind, ContentHash: hash,
			})

			if got := len(f.toolStatuses(t, "weather__forecast")) == 1; got != tc.wantToolRow {
				t.Errorf("tools row written = %t, want %t", got, tc.wantToolRow)
			}
			files, err := f.packages.GetFilesForPackage(t.Context(), pkg.ID)
			if err != nil {
				t.Fatalf("GetFilesForPackage: %v", err)
			}
			got := []string{}
			for _, file := range files {
				got = append(got, file.ToolName)
			}
			if diff := cmp.Diff(tc.wantToolFiles, got); diff != "" {
				t.Errorf("toolset tool files mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestFailureReportsReachOnlyTheBundleTheyName(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		report       remotetool.FailedDiscoveryParams
		wholeVersion bool
		want         map[string]string
	}{
		{
			name:         "whole-version report from an STR that names no bundle, toolset name with __",
			report:       remotetool.FailedDiscoveryParams{ToolName: "a__b___setup", Kind: remotetool.BundleKindToolset, UploadNumber: 1, ErrorMessage: "setup failed"},
			wholeVersion: true,
			want:         map[string]string{"toolset a__b": "failed", "toolset charts": "pending", "skill charts": "pending"},
		},
		{
			name:         "whole-version report that names its bundle",
			report:       remotetool.FailedDiscoveryParams{ToolName: "a__b___setup", Kind: remotetool.BundleKindToolset, Bundle: "a__b", UploadNumber: 1, ErrorMessage: "setup failed"},
			wholeVersion: true,
			want:         map[string]string{"toolset a__b": "failed", "toolset charts": "pending", "skill charts": "pending"},
		},
		{
			name:   "per-tool report for a toolset whose name has __",
			report: remotetool.FailedDiscoveryParams{ToolName: "a__b__x", Kind: remotetool.BundleKindToolset, Bundle: "a__b", ToolLevel: true, ErrorMessage: "bad binary"},
			want:   map[string]string{"toolset a__b": "failed", "toolset charts": "pending", "skill charts": "pending"},
		},
		{
			name:   "per-tool toolset report leaves the skill of the same name",
			report: remotetool.FailedDiscoveryParams{ToolName: "charts__render", Kind: remotetool.BundleKindToolset, Bundle: "charts", ToolLevel: true, ErrorMessage: "bad binary"},
			want:   map[string]string{"toolset a__b": "pending", "toolset charts": "failed", "skill charts": "pending"},
		},
		{
			name:   "per-tool skill report leaves the toolset of the same name",
			report: remotetool.FailedDiscoveryParams{ToolName: "charts__render", Kind: remotetool.BundleKindSkill, Bundle: "charts", ToolLevel: true, ErrorMessage: "bad binary"},
			want:   map[string]string{"toolset a__b": "pending", "toolset charts": "pending", "skill charts": "failed"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ab := f.uploadedToolset(t, "a__b")
			chartsToolset := f.uploadedToolset(t, "charts")
			chartsSkill := f.createdSkill(t, "charts")
			f.uploadSkillVersion(t, chartsSkill, "charts")
			handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
			report := tc.report
			if tc.wholeVersion {
				report.ContentHash = f.toolsetHash(t, ab.ID)
			}

			handler.OnToolFailed(t.Context(), report)

			skill, err := f.skillRepo.GetByName(t.Context(), "charts")
			if err != nil || skill == nil {
				t.Fatalf("GetByName(charts) = %v, %v", skill, err)
			}
			got := map[string]string{
				"toolset a__b":   f.toolsetStatus(t, ab.ID),
				"toolset charts": f.toolsetStatus(t, chartsToolset.ID),
				"skill charts":   skill.DiscoveryStatus,
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("statuses after the report mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestANewVersionTellsTheSTRsWhenReadyAndWhenItsToolListIsKnown(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	v1 := f.toolsetHash(t, pkg.ID)
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__radar", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	v2 := f.uploadContent(t, pkg.ID, "a = 2")
	before := f.published

	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v2, packageTools: []string{"forecast"}, partial: true})
	afterPartial := []any{f.goneNames(t), f.published - before}
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v2, packageTools: []string{"forecast"}})
	afterComplete := []any{f.goneNames(t), f.published - before}
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v2, packageTools: []string{"forecast"}})
	afterRepeat := []any{f.goneNames(t), f.published - before}

	got := map[string][]any{"partial": afterPartial, "complete": afterComplete, "complete again": afterRepeat}
	want := map[string][]any{
		"partial":        {[]string{}, 1},
		"complete":       {[]string{"weather__radar"}, 2},
		"complete again": {[]string{"weather__radar"}, 2},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("gone names and state publishes mismatch (-want +got):\n%s", diff)
	}
}

func TestASkillUploadTellsTheSTRsWhenReadyAndWhenItsToolListIsKnown(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	skill := f.createdSkill(t, "charts")
	hash := f.uploadSkillVersion(t, skill, "one")
	published := 0
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
	handler.SetRuntimeStatePublisher(func(context.Context) { published++ })
	announce := func(partial bool) int {
		handler.OnSkillInit(t.Context(), remotetool.SkillInitParams{
			SkillName: "charts", Description: "draws", ContentHash: hash, DiscoveryFailed: partial,
			BundledTools: []remotetool.SkillBundledTool{{ToolName: "charts__render"}},
		})
		return published
	}

	got := []int{announce(true), announce(false), announce(false)}

	if diff := cmp.Diff([]int{1, 2, 2}, got); diff != "" {
		t.Errorf("state publishes after a partial, a complete and a repeated complete announcement mismatch (-want +got):\n%s", diff)
	}
}

func TestUploadEventsCarryTheUploadNumberAndEditEventsNone(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	f.upload(t, pkg.ID)
	skill := f.createdSkill(t, "charts")
	f.uploadSkillVersion(t, skill, "one")
	f.uploadSkillVersion(t, skill, "two")
	if _, err := f.skills.Update(t.Context(), skill.ID, UpdateSkillRequest{Description: "renamed"}, "tester"); err != nil {
		t.Fatalf("Update: %v", err)
	}

	numbers := map[string][]int{}
	events, err := f.outbox.GetDispatchable(t.Context(), 100)
	if err != nil {
		t.Fatalf("GetDispatchable: %v", err)
	}
	for _, e := range events {
		if e.EventType != "tool.uploaded" && e.EventType != eventSkillUpdated {
			continue
		}
		var p redeployPayload
		if err := json.Unmarshal([]byte(e.Payload), &p); err != nil {
			t.Fatalf("payload %s: %v", e.Payload, err)
		}
		numbers[e.EventType] = append(numbers[e.EventType], p.UploadNumber)
	}

	want := map[string][]int{"tool.uploaded": {1, 2}, eventSkillUpdated: {1, 2, 0}}
	if diff := cmp.Diff(want, numbers); diff != "" {
		t.Errorf("upload numbers on the outbox events mismatch (-want +got):\n%s", diff)
	}
}

const setupFailedReasonShown = "this upload could not be loaded: setup.sh exited with status 1. Upload a fixed version."

func TestAFailedToolsetUploadTellsTheUserToUploadAFixedVersion(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	if !f.toolsets.HandleLoadFailed(t.Context(), "weather", store.BundleVersion{ContentHash: f.toolsetHash(t, pkg.ID), UploadNumber: 1}, "setup.sh exited with status 1") {
		t.Fatal("HandleLoadFailed(weather, upload 1) = false, want true")
	}

	row, err := f.packages.GetByID(t.Context(), pkg.ID)
	if err != nil || row == nil {
		t.Fatalf("GetByID = %v, %v", row, err)
	}
	want := []string{setupFailedReasonShown}
	if diff := cmp.Diff(want, buildToolsetResponse(row, nil, nil).DiscoveryErrors); diff != "" {
		t.Errorf("errors shown for a failed toolset upload mismatch (-want +got):\n%s", diff)
	}
}

func TestAPerToolFailureKeepsTheReasonOfAnUploadFailedForEveryone(t *testing.T) {
	t.Parallel()
	const verdict = "this upload could not be loaded: setup failed. Upload a fixed version."
	for _, kind := range []string{remotetool.BundleKindToolset, remotetool.BundleKindSkill} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ctx := t.Context()
			handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
			var shown func() []string
			if kind == remotetool.BundleKindToolset {
				pkg := f.uploadedToolset(t, "charts")
				if !f.toolsets.HandleLoadFailed(ctx, "charts", store.BundleVersion{ContentHash: f.toolsetHash(t, pkg.ID), UploadNumber: 1}, "setup failed") {
					t.Fatal("HandleLoadFailed(toolset) = false, want true")
				}
				shown = func() []string {
					row, err := f.packages.GetByID(ctx, pkg.ID)
					if err != nil || row == nil {
						t.Fatalf("GetByID = %v, %v", row, err)
					}
					return buildToolsetResponse(row, nil, nil).DiscoveryErrors
				}
			} else {
				skill := f.createdSkill(t, "charts")
				hash := f.uploadSkillVersion(t, skill, "one")
				if !f.skills.HandleLoadFailed(ctx, "charts", store.BundleVersion{ContentHash: hash, UploadNumber: 1}, "setup failed") {
					t.Fatal("HandleLoadFailed(skill) = false, want true")
				}
				shown = func() []string {
					row, err := f.skillRepo.GetByName(ctx, "charts")
					if err != nil || row == nil {
						t.Fatalf("GetByName = %v, %v", row, err)
					}
					return buildSkillResponse(row).DiscoveryErrors
				}
			}

			handler.OnToolFailed(ctx, remotetool.FailedDiscoveryParams{ToolName: "charts__render", Kind: kind, Bundle: "charts", ToolLevel: true, ErrorMessage: "bad binary"})

			if diff := cmp.Diff([]string{verdict}, shown()); diff != "" {
				t.Errorf("errors shown after a per-tool report on an upload failed for everyone mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAPerToolFailureOfANewSkillUploadShowsNoOlderReason(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	skill := f.createdSkill(t, "charts")
	v1 := f.uploadSkillVersion(t, skill, "one")
	if !f.skills.HandleLoadFailed(ctx, "charts", store.BundleVersion{ContentHash: v1, UploadNumber: 1}, "setup failed") {
		t.Fatal("HandleLoadFailed = false, want true")
	}
	f.uploadSkillVersion(t, skill, "two")

	f.skills.HandleToolFailed(ctx, "charts", "charts__render", "bad binary")

	row, err := f.skillRepo.GetByName(ctx, "charts")
	if err != nil || row == nil {
		t.Fatalf("GetByName = %v, %v", row, err)
	}
	if got := buildSkillResponse(row); got.DiscoveryStatus != "failed" || len(got.DiscoveryErrors) != 0 {
		t.Errorf("new skill upload after a per-tool failure: status %q, errors %v, want failed and no errors", got.DiscoveryStatus, got.DiscoveryErrors)
	}
}

func TestASkillInitEventCarriesTheUploadNumberCommittedBeforeIt(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	skill := f.createdSkill(t, "charts")
	hash := f.uploadSkillVersion(t, skill, "one")
	readBeforeTheSameZipUpload, err := f.skillRepo.GetByName(ctx, "charts")
	if err != nil || readBeforeTheSameZipUpload == nil {
		t.Fatalf("GetByName = %v, %v", readBeforeTheSameZipUpload, err)
	}
	if again := f.uploadSkillVersion(t, skill, "one"); again != hash {
		t.Fatalf("hash of the same zip uploaded again = %q, want %q", again, hash)
	}
	events, err := f.outbox.GetDispatchable(ctx, 100)
	if err != nil {
		t.Fatalf("GetDispatchable: %v", err)
	}
	ids := make([]string, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	if err := f.outbox.MarkPublished(ctx, ids); err != nil {
		t.Fatalf("MarkPublished: %v", err)
	}
	desc := "draws"
	announced := &store.Skill{Name: "charts", Description: &desc, Origin: "platform", DiscoveryStatus: "ready", CreatedBy: "u", UpdatedBy: "system"}

	if _, err := f.skills.persistCurrentSkillInit(ctx, readBeforeTheSameZipUpload, announced, hash, true, false); err != nil {
		t.Fatalf("persistCurrentSkillInit: %v", err)
	}

	var payload redeployPayload
	if err := json.Unmarshal([]byte(f.lastOutboxPayload(t, eventSkillUpdated)), &payload); err != nil {
		t.Fatalf("skill.updated payload: %v", err)
	}
	if payload.UploadNumber != 2 {
		t.Errorf("upload number on the skill.updated event of an init after a second same-zip upload = %d, want 2", payload.UploadNumber)
	}
}

func TestFailedUploadReasonEndsWithOnePeriod(t *testing.T) {
	t.Parallel()
	got := map[string]string{
		"reason without a period": failedUploadReason("setup.sh exited with status 1"),
		"reason with a period":    failedUploadReason("setup.sh exited with status 1."),
	}
	want := map[string]string{
		"reason without a period": setupFailedReasonShown,
		"reason with a period":    setupFailedReasonShown,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("failed upload reasons mismatch (-want +got):\n%s", diff)
	}
}

func TestSkillFailedLoadSticksAndADeleteMakesItsToolsGone(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	skill := f.createdSkill(t, "charts")
	v1 := f.uploadSkillVersion(t, skill, "test")
	if !f.skills.HandleLoadFailed(ctx, "charts", store.BundleVersion{ContentHash: v1, UploadNumber: 1}, "zip extraction failed: not a valid zip file") {
		t.Fatal("HandleLoadFailed(charts, upload 1) = false, want true")
	}
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v1, bundled: []string{"charts__render"}})
	afterInit, err := f.skillRepo.GetByName(ctx, "charts")
	if err != nil || afterInit == nil {
		t.Fatalf("GetByName(charts) = %v, %v", afterInit, err)
	}
	shown := buildSkillResponse(afterInit)
	if diff := cmp.Diff([]string{"this upload could not be loaded: zip extraction failed: not a valid zip file. Upload a fixed version."}, shown.DiscoveryErrors); shown.DiscoveryStatus != "failed" || diff != "" {
		t.Errorf("skill after a failed load and an announcement: status %q, want failed; errors shown mismatch (-want +got):\n%s", shown.DiscoveryStatus, diff)
	}

	if err := f.skills.DeleteWithCleanup(ctx, skill.ID); err != nil {
		t.Fatalf("DeleteWithCleanup: %v", err)
	}
	if diff := cmp.Diff([]string{"charts__render"}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names after the skill delete mismatch (-want +got):\n%s", diff)
	}
}

func receiveState(t *testing.T, brk broker.Broker, q broker.Queue) a2a.STRState {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		msg, err := brk.Receive(ctx, q)
		if err != nil {
			t.Fatalf("no state message: %v", err)
		}
		msg.Ack()
		if msg.Topic != reconcileTestNamespace+"/sam/v1/sync/state" {
			continue
		}
		var state a2a.STRState
		if err := json.Unmarshal(msg.Payload, &state); err != nil {
			t.Fatalf("state payload: %v", err)
		}
		return state
	}
}

func uploadedSkillsOf(state a2a.STRState) []a2a.STRBundle {
	uploaded := []a2a.STRBundle{}
	for _, s := range state.Skills {
		if !s.BuiltIn {
			uploaded = append(uploaded, s)
		}
	}
	return uploaded
}

func TestPublishStateListsWhatExistsAndWhatIsGone(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	loaded := f.uploadedToolset(t, "loaded")
	broken := f.uploadedToolset(t, "broken")
	if _, err := f.toolsets.Create(ctx, CreateToolsetRequest{Name: "never_uploaded", Description: "desc"}, "tester"); err != nil {
		t.Fatalf("Create(never_uploaded): %v", err)
	}
	f.toolsets.HandleLoadFailed(ctx, "broken", store.BundleVersion{ContentHash: f.toolsetHash(t, broken.ID), UploadNumber: 1}, "setup failed")
	if err := f.skillRepo.Create(ctx, &store.Skill{Name: "charts", Origin: "platform", DiscoveryStatus: "ready", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
		t.Fatalf("Create(skill): %v", err)
	}
	if err := f.tools.RecordOwnedNames(ctx, store.BundleOwner{Kind: store.BundleKindToolset, Name: "old"}, []string{"old__tool"}); err != nil {
		t.Fatalf("RecordOwnedNames: %v", err)
	}
	loadedRow, _ := f.packages.GetByID(ctx, loaded.ID)
	brokenRow, _ := f.packages.GetByID(ctx, broken.ID)

	brk, q := newReconcileBroker(t)
	h := NewSTRReconcileHandler(brk, f.packages, f.skillRepo, reconcileTestNamespace, slog.New(slog.DiscardHandler))
	h.SetToolRepo(f.tools)
	h.PublishState(ctx)

	state := receiveState(t, brk, q)
	wantToolsets := []a2a.STRBundle{
		{Name: "broken", UploadNumber: 1, ContentHash: *brokenRow.ContentHash, Failed: true},
		{Name: "loaded", UploadNumber: 1, ContentHash: *loadedRow.ContentHash},
	}
	if diff := cmp.Diff(wantToolsets, state.Toolsets); diff != "" {
		t.Errorf("state toolsets mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]a2a.STRBundle{{Name: "charts"}}, uploadedSkillsOf(state)); diff != "" {
		t.Errorf("state uploaded skills mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"old__tool"}, state.GoneTools); diff != "" {
		t.Errorf("state gone tools mismatch (-want +got):\n%s", diff)
	}
}

func TestZipDeleteStep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		event         store.OutboxEvent
		rowsLeft      []string
		skillRowsLeft []string
		wantKeysLeft  []string
	}{
		{
			name:         "deleted toolset loses its zip and its extracted zip",
			event:        store.OutboxEvent{EventType: "tool.deleted", Payload: `{"name":"weather"}`},
			wantKeysLeft: []string{"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/toolsets/other/package.zip"},
		},
		{
			name:         "toolset created again under the same name keeps its zip",
			event:        store.OutboxEvent{EventType: "tool.deleted", Payload: `{"name":"weather"}`},
			rowsLeft:     []string{"weather"},
			wantKeysLeft: []string{"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/toolsets/other/package.zip", "ns/str-runtime/toolsets/weather/package.zip", "ns/str-runtime/toolsets/weather/package.zip.extracted"},
		},
		{
			name:         "deleted skill loses its zip",
			event:        store.OutboxEvent{EventType: "skill.deleted", Payload: `{"name":"charts"}`},
			wantKeysLeft: []string{"ns/str-runtime/toolsets/other/package.zip", "ns/str-runtime/toolsets/weather/package.zip", "ns/str-runtime/toolsets/weather/package.zip.extracted"},
		},
		{
			name:          "skill created again under the same name keeps its zip",
			event:         store.OutboxEvent{EventType: "skill.deleted", Payload: `{"name":"charts"}`},
			skillRowsLeft: []string{"charts"},
			wantKeysLeft:  []string{"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/toolsets/other/package.zip", "ns/str-runtime/toolsets/weather/package.zip", "ns/str-runtime/toolsets/weather/package.zip.extracted"},
		},
		{
			name:         "upload event deletes nothing",
			event:        store.OutboxEvent{EventType: "tool.uploaded", Payload: `{"name":"weather"}`},
			wantKeysLeft: []string{"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/toolsets/other/package.zip", "ns/str-runtime/toolsets/weather/package.zip", "ns/str-runtime/toolsets/weather/package.zip.extracted"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ctx := t.Context()
			for _, key := range []string{
				"ns/str-runtime/toolsets/weather/package.zip", "ns/str-runtime/toolsets/weather/package.zip.extracted",
				"ns/str-runtime/toolsets/other/package.zip", "ns/str-runtime/skills/charts/skill.zip",
			} {
				if err := f.zips.Put(ctx, key, strings.NewReader("zip")); err != nil {
					t.Fatalf("Put(%q): %v", key, err)
				}
			}
			for _, name := range tc.rowsLeft {
				if _, err := f.toolsets.Create(ctx, CreateToolsetRequest{Name: name, Description: "desc"}, "tester"); err != nil {
					t.Fatalf("Create(%q): %v", name, err)
				}
			}
			for _, name := range tc.skillRowsLeft {
				if err := f.skillRepo.Create(ctx, &store.Skill{Name: name, Origin: "platform", DiscoveryStatus: "ready", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
					t.Fatalf("Create(skill %q): %v", name, err)
				}
			}
			step := &runtimeZipDeleter{toolsetStore: f.zips, skillStore: f.zips, toolsets: f.packages, skills: f.skillRepo, namespace: "ns", logger: slog.New(slog.DiscardHandler)}

			if err := step.PublishOutboxEvent(ctx, tc.event); err != nil {
				t.Fatalf("PublishOutboxEvent(%s): %v", tc.event.EventType, err)
			}

			left, err := f.zips.List(ctx, "ns/")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if diff := cmp.Diff(tc.wantKeysLeft, left, cmpSortedStrings()); diff != "" {
				t.Errorf("keys left after %s mismatch (-want +got):\n%s", tc.event.EventType, diff)
			}
		})
	}
}

func TestZipDeleteStepLeavesAZipItCannotDeleteToTheSweep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		folder bool
	}{
		{name: "object store"},
		{name: "folder store", folder: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ctx := t.Context()
			key := packageKey("ns", "weather")
			if err := f.zips.Put(ctx, key, strings.NewReader("zip")); err != nil {
				t.Fatalf("Put(%q): %v", key, err)
			}
			var refusing, zips ResourceStore = failingDeleteStore{f.zips}, f.zips
			if tc.folder {
				refusing, zips = failingFolderStore{failingDeleteStore{f.zips}}, filesystemZipStore{f.zips}
			}
			step := &runtimeZipDeleter{toolsetStore: refusing, toolsets: f.packages, skills: f.skillRepo, namespace: "ns", logger: slog.New(slog.DiscardHandler)}

			err := step.PublishOutboxEvent(ctx, store.OutboxEvent{EventType: "tool.deleted", Payload: `{"name":"weather"}`})

			if err != nil || !keyExists(ctx, t, f.zips, key) {
				t.Fatalf("zip delete step with a store that cannot delete = %v, zip left %t, want nil and the zip left for the sweep", err, keyExists(ctx, t, f.zips, key))
			}
			sweep := &runtimeBundleSweep{
				toolsetStore: zips, skillStore: zips, toolsets: f.packages, skills: f.skillRepo, tools: f.tools,
				namespace: "ns", logger: slog.New(slog.DiscardHandler),
				now: func() time.Time { return time.Now().Add(2 * time.Hour) },
			}
			if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
				t.Fatalf("sweep: %v", err)
			}
			if keyExists(ctx, t, f.zips, key) {
				t.Errorf("zip of a deleted toolset after the sweep is still in the store, want it deleted")
			}
		})
	}
}

func TestRuntimeBundleSweep(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		clockAhead   time.Duration
		wantKeysLeft []string
	}{
		{
			name:       "zips no row refers to are kept for their first hour",
			clockAhead: 59 * time.Minute,
			wantKeysLeft: []string{
				"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/skills/orphan/skill.zip", "ns/str-runtime/skills/sam-builtin/skill.zip",
				"ns/str-runtime/toolsets/manifest.yaml", "ns/str-runtime/toolsets/orphan/data.bin",
				"ns/str-runtime/toolsets/orphan/package.zip", "ns/str-runtime/toolsets/orphan/package.zip.extracted",
				"ns/str-runtime/toolsets/weather/package.zip",
			},
		},
		{
			name:       "zips no row refers to are deleted after an hour and everything else stays",
			clockAhead: 61 * time.Minute,
			wantKeysLeft: []string{
				"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/skills/sam-builtin/skill.zip",
				"ns/str-runtime/toolsets/manifest.yaml", "ns/str-runtime/toolsets/orphan/data.bin",
				"ns/str-runtime/toolsets/weather/package.zip",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ctx := t.Context()
			f.uploadedToolset(t, "weather")
			if err := f.skillRepo.Create(ctx, &store.Skill{Name: "charts", Origin: "platform", DiscoveryStatus: "ready", CreatedBy: "u", UpdatedBy: "u"}); err != nil {
				t.Fatalf("Create(skill): %v", err)
			}
			for _, key := range []string{
				"ns/str-runtime/toolsets/orphan/package.zip", "ns/str-runtime/toolsets/orphan/package.zip.extracted",
				"ns/str-runtime/toolsets/orphan/data.bin", "ns/str-runtime/toolsets/manifest.yaml",
				"ns/str-runtime/skills/charts/skill.zip", "ns/str-runtime/skills/orphan/skill.zip", "ns/str-runtime/skills/sam-builtin/skill.zip",
			} {
				if err := f.zips.Put(ctx, key, strings.NewReader("zip")); err != nil {
					t.Fatalf("Put(%q): %v", key, err)
				}
			}
			sweep := &runtimeBundleSweep{
				toolsetStore: f.zips, skillStore: f.zips, toolsets: f.packages, skills: f.skillRepo, tools: f.tools,
				namespace: "ns", logger: slog.New(slog.DiscardHandler),
				now: func() time.Time { return time.Now().Add(tc.clockAhead) },
			}

			if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
				t.Fatalf("sweep: %v", err)
			}

			left, err := f.zips.List(ctx, "ns/")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if diff := cmp.Diff(tc.wantKeysLeft, left, cmpSortedStrings()); diff != "" {
				t.Errorf("keys left after the sweep mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRuntimeBundleSweepFailsARowWhoseZipIsMissingAndDeletesOldUnlistedTools(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	lost := f.uploadedToolset(t, "lost")
	kept := f.uploadedToolset(t, "kept")
	extracted := f.uploadedToolset(t, "extracted")
	if err := f.zips.Delete(ctx, packageKey("ns", "lost")); err != nil {
		t.Fatalf("Delete(lost zip): %v", err)
	}
	if err := f.zips.Delete(ctx, packageKey("ns", "extracted")); err != nil {
		t.Fatalf("Delete(extracted zip): %v", err)
	}
	if err := f.zips.Put(ctx, packageKey("ns", "extracted")+".extracted", strings.NewReader("zip")); err != nil {
		t.Fatalf("Put(extracted zip): %v", err)
	}
	now := time.Now()
	for name, age := range map[string]time.Duration{"old__gone": 31 * 24 * time.Hour, "new__gone": 29 * 24 * time.Hour, "kept__tool": 31 * 24 * time.Hour} {
		bundle, _, _ := strings.Cut(name, "__")
		if err := f.tools.Create(ctx, &store.Tool{Name: name, Origin: "filesystem", Status: "available", CreatedBy: "s", UpdatedBy: "s", UpdatedTime: now.Add(-age).UnixMilli()}); err != nil {
			t.Fatalf("Create(tool %q): %v", name, err)
		}
		if err := f.tools.RecordOwnedNames(ctx, store.BundleOwner{Kind: store.BundleKindToolset, Name: bundle}, []string{name}); err != nil {
			t.Fatalf("RecordOwnedNames(%q): %v", name, err)
		}
	}
	if err := f.packages.UpsertToolFile(ctx, &store.ToolPackageFile{PackageID: kept.ID, ToolName: "tool", SandboxProfile: "standard"}); err != nil {
		t.Fatalf("UpsertToolFile(kept__tool): %v", err)
	}
	sweep := &runtimeBundleSweep{
		toolsetStore: f.zips, skillStore: f.zips, toolsets: f.packages, skills: f.skillRepo, tools: f.tools,
		namespace: "ns", logger: slog.New(slog.DiscardHandler), now: time.Now,
	}

	if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
		t.Fatalf("sweep: %v", err)
	}

	wantStatuses := map[string]string{"lost": "failed", "kept": "pending", "extracted": "pending"}
	gotStatuses := map[string]string{"lost": f.toolsetStatus(t, lost.ID), "kept": f.toolsetStatus(t, kept.ID), "extracted": f.toolsetStatus(t, extracted.ID)}
	if diff := cmp.Diff(wantStatuses, gotStatuses); diff != "" {
		t.Errorf("toolset statuses after the sweep mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(map[string]string{"new__gone": "available", "kept__tool": "available"}, f.toolStatuses(t, "old__gone", "new__gone", "kept__tool")); diff != "" {
		t.Errorf("tool rows left after the sweep mismatch (-want +got):\n%s", diff)
	}
}

type listFailingStore struct{ *objectstore.Store }

func (listFailingStore) ListObjects(context.Context, string) ([]objectstore.ObjectInfo, error) {
	return nil, errors.New("list timed out")
}

type filesystemZipStore struct{ *objectstore.Store }

func (filesystemZipStore) IsFilesystem() bool { return true }

type headFailingStore struct{ *objectstore.Store }

func (headFailingStore) Head(context.Context, string) (map[string]string, error) {
	return nil, errors.New("head timed out")
}

func TestRuntimeBundleSweepActsOnlyOnWhatItCouldSee(t *testing.T) {
	t.Parallel()
	const orphan = "ns/str-runtime/toolsets/orphan/package.zip"
	tests := []struct {
		name           string
		store          string
		wantKeysLeft   []string
		wantLostStatus string
	}{
		{name: "a store that cannot list deletes no zip", store: "list fails", wantKeysLeft: []string{orphan}, wantLostStatus: "failed"},
		{name: "a filesystem store deletes zips no row refers to", store: "filesystem", wantKeysLeft: []string{}, wantLostStatus: "failed"},
		{name: "a temporary error on the look-up fails no row", store: "look-up fails", wantKeysLeft: []string{}, wantLostStatus: "pending"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newBundleFixture(t)
			ctx := t.Context()
			lost := f.uploadedToolset(t, "lost")
			if err := f.zips.Delete(ctx, packageKey("ns", "lost")); err != nil {
				t.Fatalf("Delete(lost zip): %v", err)
			}
			if err := f.zips.Put(ctx, orphan, strings.NewReader("zip")); err != nil {
				t.Fatalf("Put(%q): %v", orphan, err)
			}
			zips := map[string]ResourceStore{
				"list fails":    listFailingStore{f.zips},
				"filesystem":    filesystemZipStore{f.zips},
				"look-up fails": headFailingStore{f.zips},
			}[tc.store]
			sweep := &runtimeBundleSweep{
				toolsetStore: zips, skillStore: zips, toolsets: f.packages, skills: f.skillRepo, tools: f.tools,
				namespace: "ns", logger: slog.New(slog.DiscardHandler),
				now: func() time.Time { return time.Now().Add(2 * time.Hour) },
			}

			if err := sweep.LeaderJob().Run(ctx, leader.Term{}); err != nil {
				t.Fatalf("sweep: %v", err)
			}

			left, err := f.zips.List(ctx, "ns/")
			if err != nil {
				t.Fatalf("List: %v", err)
			}
			if diff := cmp.Diff(tc.wantKeysLeft, left, cmpSortedStrings(), cmpopts.EquateEmpty()); diff != "" {
				t.Errorf("keys left after the sweep mismatch (-want +got):\n%s", diff)
			}
			if got := f.toolsetStatus(t, lost.ID); got != tc.wantLostStatus {
				t.Errorf("status of the toolset whose zip is missing = %q, want %q", got, tc.wantLostStatus)
			}
		})
	}
}

func TestBuiltinSkillsJobPublishesTheStateOnceItsUploadIsDone(t *testing.T) {
	t.Parallel()
	zips := objectstore.NewStore(objectstore.NewMemoryClient())
	published := 0
	job := builtinSkillsLeaderJob(zips, "ns", func(context.Context) { published++ }, slog.New(slog.DiscardHandler))

	err := job.Run(t.Context(), leader.Term{})

	if err != nil || published != 1 {
		t.Errorf("built-in skills job = %v with %d state publishes, want nil and 1", err, published)
	}
}

func TestBuiltinSkillsJobFailsWithoutPublishingWhenTheStoreRejectsTheUpload(t *testing.T) {
	t.Parallel()
	published := 0
	job := builtinSkillsLeaderJob(rejectingUploadStore{objectstore.NewStore(objectstore.NewMemoryClient())}, "ns",
		func(context.Context) { published++ }, slog.New(slog.DiscardHandler))

	err := job.Run(t.Context(), leader.Term{})

	if err == nil || published != 0 {
		t.Errorf("built-in skills job with a store that rejects uploads = %v with %d state publishes, want an error and 0", err, published)
	}
}

func cmpSortedStrings() cmp.Option {
	return cmpopts.SortSlices(func(a, b string) bool { return a < b })
}

type rejectingUploadStore struct{ ResourceStore }

func (rejectingUploadStore) PutWithMetadata(context.Context, string, io.Reader, map[string]string) error {
	return errors.New("object store unavailable")
}

func TestLeaderAnswersAnSTRThatAsksForTheState(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	f.uploadedToolset(t, "weather")
	brk, q := newReconcileBroker(t)
	h := NewSTRReconcileHandler(brk, f.packages, f.skillRepo, reconcileTestNamespace, slog.New(slog.DiscardHandler))
	h.SetToolRepo(f.tools)
	r := &Reconciler{brk: brk, namespace: reconcileTestNamespace, logger: slog.New(slog.DiscardHandler)}
	r.SetSTRReconcileHandler(h)
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- r.serve(ctx, leader.Term{}) }()
	t.Cleanup(func() {
		cancel()
		<-served
	})

	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := brk.Publish(ctx, reconcileTestNamespace+"/sam/v1/lifecycle/str/state_request", &broker.Message{Payload: []byte(`{"component":"str","requestId":"ask-1"}`)}); err != nil {
			t.Fatalf("publish the state request: %v", err)
		}
		recvCtx, recvCancel := context.WithTimeout(ctx, 200*time.Millisecond)
		msg, err := brk.Receive(recvCtx, q)
		recvCancel()
		if err == nil && msg != nil && msg.Topic == reconcileTestNamespace+"/sam/v1/sync/state" {
			var state a2a.STRState
			if jsonErr := json.Unmarshal(msg.Payload, &state); jsonErr != nil {
				t.Fatalf("state payload: %v", jsonErr)
			}
			if len(state.Toolsets) != 1 || state.Toolsets[0].Name != "weather" {
				t.Errorf("state toolsets = %+v, want the one uploaded toolset weather", state.Toolsets)
			}
			if state.RequestID != "ask-1" {
				t.Errorf("state request id = %q, want the asking STR's id ask-1", state.RequestID)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the leader did not answer the state request")
		}
	}
}
