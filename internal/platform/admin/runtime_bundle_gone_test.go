// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

func (f *bundleFixture) uploadContent(t *testing.T, id, content string) string {
	t.Helper()
	if err := f.toolsets.Upload(t.Context(), id, "pkg.zip", buildValidZIP(t, map[string][]byte{"a.py": []byte(content)}), "tester"); err != nil {
		t.Fatalf("Upload(%q): %v", id, err)
	}
	pkg, err := f.packages.GetByID(t.Context(), id)
	if err != nil || pkg == nil || pkg.ContentHash == nil {
		t.Fatalf("GetByID(%q) after upload = %v, %v", id, pkg, err)
	}
	return *pkg.ContentHash
}

type loadedAnnouncement struct {
	tool         string
	contentHash  string
	packageTools []string
	partial      bool
}

func (f *bundleFixture) announceLoaded(t *testing.T, a loadedAnnouncement) {
	t.Helper()
	bundle, _, _ := strings.Cut(a.tool, "__")
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
	handler.OnToolInit(t.Context(), remotetool.InitParams{
		ToolName: a.tool, Description: "does a thing", PackageToolNames: a.packageTools,
		Kind: remotetool.BundleKindToolset, Bundle: bundle, ContentHash: a.contentHash, PackageComplete: !a.partial,
	})
}

func (f *bundleFixture) goneNames(t *testing.T) []string {
	t.Helper()
	names, err := f.tools.ComputeGoneNames(t.Context(), bundledSkillNames())
	if err != nil {
		t.Fatalf("ComputeGoneNames: %v", err)
	}
	return names
}

func (f *bundleFixture) toolFileNames(t *testing.T, id string) []string {
	t.Helper()
	files, err := f.packages.GetFilesForPackage(t.Context(), id)
	if err != nil {
		t.Fatalf("GetFilesForPackage(%q): %v", id, err)
	}
	names := []string{}
	for _, file := range files {
		names = append(names, file.ToolName)
	}
	return names
}

func TestToolsetGoneNamesAreWhatNoCurrentVersionLists(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	pkg := f.uploadedToolset(t, "weather")
	v1 := f.uploadContent(t, pkg.ID, "a = 1")
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__radar", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	afterV1 := f.goneNames(t)
	v2 := f.uploadContent(t, pkg.ID, "a = 2")
	whilePending := f.goneNames(t)
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v2, packageTools: []string{"forecast"}, partial: true})
	afterPartial := f.goneNames(t)
	statusAfterPartial := f.toolsetStatus(t, pkg.ID)
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v2, packageTools: []string{"forecast"}})
	afterComplete := f.goneNames(t)
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__radar", contentHash: v1, packageTools: []string{"forecast", "radar"}})
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__ghost", contentHash: v1, packageTools: []string{"ghost"}})
	f.announce(t, "weather__radar", "forecast", "radar")
	NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler)).
		OnToolRemoved(ctx, "weather__forecast")
	afterOldSTRs := f.goneNames(t)
	filesAfterOldSTRs := f.toolFileNames(t, pkg.ID)
	if err := f.packages.Delete(ctx, pkg.ID); err != nil {
		t.Fatalf("Delete row as a gateway from main does: %v", err)
	}
	afterDelete := f.goneNames(t)
	again := f.uploadedToolset(t, "weather")
	v3 := f.uploadContent(t, again.ID, "a = 3")
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v3, packageTools: []string{"forecast"}})

	got := map[string]any{
		"after v1 is ready":                               afterV1,
		"while v2 is pending":                             whilePending,
		"after a partial list of v2":                      afterPartial,
		"status after a partial list of v2":               statusAfterPartial,
		"after a complete list of v2":                     afterComplete,
		"after old STRs announce and report a removal":    afterOldSTRs,
		"tool files of v2 after old STRs":                 filesAfterOldSTRs,
		"after the row is deleted without any gone marks": afterDelete,
		"after the toolset is created again with v3":      f.goneNames(t),
	}
	want := map[string]any{
		"after v1 is ready":                               []string{},
		"while v2 is pending":                             []string{},
		"after a partial list of v2":                      []string{},
		"status after a partial list of v2":               "ready",
		"after a complete list of v2":                     []string{"weather__radar"},
		"after old STRs announce and report a removal":    []string{"weather__ghost", "weather__radar"},
		"tool files of v2 after old STRs":                 []string{"forecast"},
		"after the row is deleted without any gone marks": []string{"weather__forecast", "weather__ghost", "weather__radar"},
		"after the toolset is created again with v3":      []string{"weather__ghost", "weather__radar"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("gone names mismatch (-want +got):\n%s", diff)
	}
}

func TestToolsetAnnouncementFromAnotherUploadDoesNotMakeTheCurrentOneReady(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	v1 := f.uploadContent(t, pkg.ID, "a = 1")
	f.uploadContent(t, pkg.ID, "a = 2")

	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: v1, packageTools: []string{"forecast"}})
	f.announce(t, "weather__forecast", "forecast")

	if got := f.toolsetStatus(t, pkg.ID); got == "ready" {
		t.Errorf("toolset status after announcements for an older upload and without a hash = %q, want it not ready", got)
	}
}

func (f *bundleFixture) createdSkill(t *testing.T, name string) *store.Skill {
	t.Helper()
	skill := &store.Skill{Name: name, Origin: "platform", DiscoveryStatus: "pending", CreatedBy: "u", UpdatedBy: "u"}
	if err := f.skillRepo.Create(t.Context(), skill); err != nil {
		t.Fatalf("Create(skill %q): %v", name, err)
	}
	return skill
}

func (f *bundleFixture) uploadSkillVersion(t *testing.T, skill *store.Skill, description string) string {
	t.Helper()
	zip := buildSkillZIPWithContent(t, "---\nname: "+skill.Name+"\ndescription: "+description+"\n---\n")
	if err := f.skills.UploadZIP(t.Context(), skill.ID, skill.Name, zip, "alice"); err != nil {
		t.Fatalf("UploadZIP(%q): %v", skill.Name, err)
	}
	row, err := f.skillRepo.GetByName(t.Context(), skill.Name)
	if err != nil || row == nil || row.ContentHash == nil {
		t.Fatalf("GetByName(%q) = %v, %v", skill.Name, row, err)
	}
	return *row.ContentHash
}

type skillAnnouncement struct {
	contentHash string
	bundled     []string
	partial     bool
}

func (f *bundleFixture) announceSkill(t *testing.T, name string, a skillAnnouncement) {
	t.Helper()
	params := remotetool.SkillInitParams{SkillName: name, Description: "draws " + a.contentHash, ContentHash: a.contentHash, DiscoveryFailed: a.partial}
	for _, tool := range a.bundled {
		params.BundledTools = append(params.BundledTools, remotetool.SkillBundledTool{ToolName: tool})
	}
	f.skills.UpsertFromInit(t.Context(), params)
}

func (f *bundleFixture) announceBareSkillTool(t *testing.T, skill, tool, contentHash string) {
	t.Helper()
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
	handler.OnToolInit(t.Context(), remotetool.InitParams{
		ToolName: tool, Description: "does a thing", Kind: remotetool.BundleKindSkill, Bundle: skill, ContentHash: contentHash,
	})
}

func TestSkillGoneNamesAreWhatNoCurrentVersionLists(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	skill := f.createdSkill(t, "charts")
	v1 := f.uploadSkillVersion(t, skill, "one")
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v1, bundled: []string{"charts__legend", "charts__render"}})
	f.announceBareSkillTool(t, "charts", "legend", v1)
	afterV1 := f.goneNames(t)
	v2 := f.uploadSkillVersion(t, skill, "two")
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v2, bundled: []string{"charts__render"}, partial: true})
	afterPartial := f.goneNames(t)
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v2, bundled: []string{"charts__render"}})
	afterComplete := f.goneNames(t)
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v1, bundled: []string{"charts__legend", "charts__render"}})
	f.announceSkill(t, "charts", skillAnnouncement{bundled: []string{"charts__legend", "charts__render"}})
	afterOldSTRs := f.goneNames(t)
	v3 := f.uploadSkillVersion(t, skill, "three")
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v3, bundled: []string{"charts__legend", "charts__render"}})
	afterLegendIsBack := f.goneNames(t)
	if err := f.skills.DeleteWithCleanup(t.Context(), skill.ID); err != nil {
		t.Fatalf("DeleteWithCleanup: %v", err)
	}

	got := map[string][]string{
		"after v1 is ready":           afterV1,
		"after a partial list of v2":  afterPartial,
		"after a complete list of v2": afterComplete,
		"after old STRs announce":     afterOldSTRs,
		"after a version with legend": afterLegendIsBack,
		"after the skill is deleted":  f.goneNames(t),
	}
	want := map[string][]string{
		"after v1 is ready":           {},
		"after a partial list of v2":  {},
		"after a complete list of v2": {"charts__legend", "legend"},
		"after old STRs announce":     {"charts__legend", "legend"},
		"after a version with legend": {},
		"after the skill is deleted":  {"charts__legend", "charts__render", "legend"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("gone names mismatch (-want +got):\n%s", diff)
	}
	if payload := f.lastOutboxPayload(t, "skill.deleted"); strings.Contains(payload, "toolNames") {
		t.Errorf("skill.deleted payload = %s, want no tool names", payload)
	}
}

func TestABareSkillToolIsNotGoneWhileAnotherSkillStillListsIt(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	charts := f.createdSkill(t, "charts")
	chartsHash := f.uploadSkillVersion(t, charts, "charts")
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: chartsHash, bundled: []string{"charts__legend"}})
	f.announceBareSkillTool(t, "charts", "legend", chartsHash)
	maps := f.createdSkill(t, "maps")
	mapsHash := f.uploadSkillVersion(t, maps, "maps")
	f.announceSkill(t, "maps", skillAnnouncement{contentHash: mapsHash, bundled: []string{"maps__legend"}})
	f.announceBareSkillTool(t, "maps", "legend", mapsHash)

	if err := f.skills.DeleteWithCleanup(t.Context(), charts.ID); err != nil {
		t.Fatalf("DeleteWithCleanup(charts): %v", err)
	}

	if diff := cmp.Diff([]string{"charts__legend"}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names after deleting charts while maps lists legend mismatch (-want +got):\n%s", diff)
	}
}

func TestEverySkillToolIsGoneOnceANewVersionWithNoToolsCompletesItsInit(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	skill := f.createdSkill(t, "charts")
	v1 := f.uploadSkillVersion(t, skill, "one")
	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v1, bundled: []string{"charts__x"}})
	v2 := f.uploadSkillVersion(t, skill, "two")

	f.announceSkill(t, "charts", skillAnnouncement{contentHash: v2})

	if diff := cmp.Diff([]string{"charts__x"}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names once a skill version with no tools completed its init mismatch (-want +got):\n%s", diff)
	}
}

const dropToolListLikeAnOlderGateway = `DELETE FROM tool_package_files WHERE package_id = ?`

func TestAToolsetWhoseKnownListIsEmptyHasNoGoneNames(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	f.announceLoaded(t, loadedAnnouncement{tool: "weather__forecast", contentHash: f.toolsetHash(t, pkg.ID), packageTools: []string{"forecast"}})
	if _, err := f.db.ExecContext(t.Context(), dropToolListLikeAnOlderGateway, pkg.ID); err != nil {
		t.Fatalf("drop the tool list: %v", err)
	}

	if diff := cmp.Diff([]string{}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names of a known toolset with an empty tool list mismatch (-want +got):\n%s", diff)
	}
}

func TestAKnownListIsNotChangedByAnOlderGatewayRewritingTheLiveList(t *testing.T) {
	t.Parallel()
	t.Run("toolset", func(t *testing.T) {
		t.Parallel()
		f := newBundleFixture(t)
		pkg := f.uploadedToolset(t, "weather")
		hash := f.toolsetHash(t, pkg.ID)
		for _, tool := range []string{"weather__t1", "weather__t2"} {
			f.announceLoaded(t, loadedAnnouncement{tool: tool, contentHash: hash, packageTools: []string{"t1", "t2"}})
		}
		if _, err := f.db.ExecContext(t.Context(), dropToolListLikeAnOlderGateway, pkg.ID); err != nil {
			t.Fatalf("drop the tool list: %v", err)
		}
		f.announceLoaded(t, loadedAnnouncement{tool: "weather__t1", contentHash: hash, packageTools: []string{"t1", "t2"}})

		if diff := cmp.Diff([]string{}, f.goneNames(t)); diff != "" {
			t.Errorf("gone names after an older gateway rewrote the toolset's tool list mismatch (-want +got):\n%s", diff)
		}
	})
	t.Run("skill", func(t *testing.T) {
		t.Parallel()
		f := newBundleFixture(t)
		skill := f.createdSkill(t, "charts")
		hash := f.uploadSkillVersion(t, skill, "one")
		f.announceSkill(t, "charts", skillAnnouncement{contentHash: hash, bundled: []string{"charts__legend", "charts__render"}})
		if _, err := f.db.ExecContext(t.Context(), `UPDATE skills SET bundled_tools = ? WHERE name = 'charts'`, `[{"tool_name":"charts__render"}]`); err != nil {
			t.Fatalf("shrink bundled_tools the way an older gateway's partial init does: %v", err)
		}

		if diff := cmp.Diff([]string{}, f.goneNames(t)); diff != "" {
			t.Errorf("gone names after an older gateway shrank the skill's bundled tools mismatch (-want +got):\n%s", diff)
		}
	})
}

func TestToolsOfABuiltInSkillAndToolsWithoutAnOwnerAreNeverGone(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	var builtin string
	for name := range bundledSkillNames() {
		builtin = name
		break
	}
	if err := f.tools.RecordOwnedNames(t.Context(), store.BundleOwner{Kind: store.BundleKindSkill, Name: builtin}, []string{builtin + "__make"}); err != nil {
		t.Fatalf("RecordOwnedNames: %v", err)
	}
	f.announce(t, "web_search")
	f.announce(t, "orphan__tool")

	if diff := cmp.Diff([]string{}, f.goneNames(t)); diff != "" {
		t.Errorf("gone names mismatch (-want +got):\n%s", diff)
	}
}

func TestToolCreatedAgainAfterADeleteShowsTheNewSchema(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	ctx := t.Context()
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))
	announce := func(contentHash string, params ...string) {
		t.Helper()
		properties := map[string]any{}
		for _, p := range params {
			properties[p] = map[string]any{"type": "string"}
		}
		handler.OnToolInit(ctx, remotetool.InitParams{
			ToolName: "weather__forecast", Description: "does a thing", PackageToolNames: []string{"forecast"},
			Parameters: map[string]any{"type": "object", "properties": properties},
			Kind:       remotetool.BundleKindToolset, Bundle: "weather", ContentHash: contentHash, PackageComplete: true,
		})
	}
	pkg := f.uploadedToolset(t, "weather")
	v1 := f.uploadContent(t, pkg.ID, "a = 1")
	announce(v1, "city")
	if err := f.toolsets.Delete(ctx, pkg.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	again := f.uploadedToolset(t, "weather")
	announce(f.uploadContent(t, again.ID, "a = 2"), "city", "units")
	announce(v1, "city")

	tool, err := f.tools.GetByName(ctx, "weather__forecast")
	if err != nil || tool == nil || tool.Parameters == nil {
		t.Fatalf("GetByName(weather__forecast) = %v, %v, want a row with parameters", tool, err)
	}
	type row struct {
		Status         string
		NamesUnitsArgs bool
	}
	got := row{Status: tool.Status, NamesUnitsArgs: strings.Contains(*tool.Parameters, `"units"`)}
	if diff := cmp.Diff(row{Status: "available", NamesUnitsArgs: true}, got); diff != "" {
		t.Errorf("tool row after the toolset was created again and an old upload announced mismatch (-want +got):\n%s", diff)
	}
}

func TestTheSameSkillFailureReportedAgainStillCountsAsFailed(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	skill := f.createdSkill(t, "charts")
	version := store.BundleVersion{ContentHash: f.uploadSkillVersion(t, skill, "one"), UploadNumber: 1}

	first := f.skills.HandleLoadFailed(t.Context(), "charts", version, "setup failed")
	again := f.skills.HandleLoadFailed(t.Context(), "charts", version, "setup failed")

	if diff := cmp.Diff([]bool{true, true}, []bool{first, again}); diff != "" {
		t.Errorf("failed after the first and the repeated report mismatch (-want +got):\n%s", diff)
	}
}

func TestAFailureReportForAnUploadAGatewayFromMainLeftUnnumberedFailsItForEveryone(t *testing.T) {
	t.Parallel()
	f := newBundleFixture(t)
	pkg := f.uploadedToolset(t, "weather")
	hash := f.toolsetHash(t, pkg.ID)
	if _, err := f.db.ExecContext(t.Context(), `UPDATE tool_packages SET upload_number = 0 WHERE id = ?`, pkg.ID); err != nil {
		t.Fatalf("leave the upload unnumbered as main does: %v", err)
	}
	handler := NewDBResourceEventHandler(f.skills, NewToolService(f.tools, slog.New(slog.DiscardHandler)), f.toolsets, slog.New(slog.DiscardHandler))

	handler.OnToolFailed(t.Context(), remotetool.FailedDiscoveryParams{
		ToolName: "weather___setup", ErrorMessage: "setup failed", Kind: remotetool.BundleKindToolset, ContentHash: hash,
	})

	rows, err := f.packages.ListRuntimeBundles(t.Context())
	if err != nil || len(rows) != 1 || !rows[0].LoadFailed() {
		t.Errorf("rows after the failure report = %+v, %v, want weather failed for every STR", rows, err)
	}
}
