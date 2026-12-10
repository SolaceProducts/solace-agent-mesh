// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

const (
	loadTestScript       = "#!/bin/sh\nexit 0\n"
	loadTestManifestOne  = "version: 1\ntools:\n  tool_one:\n    runtime: binary\n"
	loadTestManifestTwo  = "version: 1\ntools:\n  tool_two:\n    runtime: binary\n"
	loadTestManifestGone = "version: 1\ntools:\n  tool_gone:\n    runtime: binary\n"
	loadTestManifestBoth = "version: 1\ntools:\n  tool_one:\n    runtime: binary\n  tool_gone:\n    runtime: binary\n"
)

var loadTestVersionOne = map[string]string{"manifest.yaml": loadTestManifestOne, "tool_one": loadTestScript, "old.txt": "one"}

func loadTestArchive(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for name := range files {
			if !yield(name) {
				return
			}
		}
	}) {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip Create(%q): %v", name, err)
		}
		if _, err := fw.Write([]byte(files[name])); err != nil {
			t.Fatalf("zip Write(%q): %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

func loadTestUpload(t *testing.T, pkgDir string, archive []byte) {
	t.Helper()
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", pkgDir, err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "package.zip"), archive, 0o600); err != nil {
		t.Fatalf("WriteFile(package.zip): %v", err)
	}
}

func loadTestScan(t *testing.T, p *PackageProcessor) []PackageResult {
	t.Helper()
	_, results, err := p.ProcessAll(t.Context())
	if err != nil {
		t.Fatalf("ProcessAll: %v", err)
	}
	return results
}

type loadedPackage struct {
	Files       []string
	Executables []string
	ToolDirs    []string
	Staging     []string
}

func loadTestState(t *testing.T, toolsDir string, results []PackageResult) loadedPackage {
	t.Helper()
	state := loadedPackage{Files: []string{}, Executables: []string{}, ToolDirs: []string{}, Staging: []string{}}
	entries, err := os.ReadDir(filepath.Join(toolsDir, "pkg"))
	if err != nil {
		t.Fatalf("ReadDir(pkg): %v", err)
	}
	for _, e := range entries {
		state.Files = append(state.Files, e.Name())
	}
	staged, err := os.ReadDir(filepath.Join(toolsDir, ".staging"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("ReadDir(.staging): %v", err)
	}
	for _, e := range staged {
		state.Staging = append(state.Staging, e.Name())
	}
	for _, r := range results {
		for _, tool := range r.Tools {
			rel, relErr := filepath.Rel(toolsDir, tool.executable)
			if relErr != nil {
				t.Fatalf("Rel(%q): %v", tool.executable, relErr)
			}
			state.Executables = append(state.Executables, filepath.ToSlash(rel))
			dirRel, relErr := filepath.Rel(toolsDir, tool.toolDir)
			if relErr != nil {
				t.Fatalf("Rel(%q): %v", tool.toolDir, relErr)
			}
			state.ToolDirs = append(state.ToolDirs, filepath.ToSlash(dirRel))
		}
	}
	slices.Sort(state.Executables)
	return state
}

func TestFreshPackageVersionReplacesTheRunningOne(t *testing.T) {
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))

	loadTestUpload(t, pkgDir, loadTestArchive(t, loadTestVersionOne))
	loadTestScan(t, p)
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{
		"manifest.yaml": loadTestManifestTwo, "tool_two": loadTestScript, "new.txt": "two",
	}))
	results := loadTestScan(t, p)

	want := loadedPackage{
		Files:       []string{"manifest.yaml", "new.txt", "package.zip.extracted", "tool_two"},
		Executables: []string{"pkg/tool_two"},
		ToolDirs:    []string{"pkg"},
		Staging:     []string{},
	}
	if diff := cmp.Diff(want, loadTestState(t, toolsDir, results)); diff != "" {
		t.Errorf("package after a second version loaded mismatch (-want +got):\n%s", diff)
	}
}

func TestFreshPackageVersionThatCannotLoadLeavesTheRunningOne(t *testing.T) {
	tests := []struct {
		name    string
		version map[string]string
	}{
		{name: "version with no tool at all", version: map[string]string{"readme.txt": "nothing to run"}},
		{name: "version whose only tool has no executable", version: map[string]string{"manifest.yaml": loadTestManifestGone}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			toolsDir := t.TempDir()
			pkgDir := filepath.Join(toolsDir, "pkg")
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))

			loadTestUpload(t, pkgDir, loadTestArchive(t, loadTestVersionOne))
			loadTestScan(t, p)
			loadTestUpload(t, pkgDir, loadTestArchive(t, tc.version))
			results := loadTestScan(t, p)

			want := loadedPackage{
				Files:       []string{"manifest.yaml", "old.txt", "package.zip", "package.zip.extracted", "tool_one"},
				Executables: []string{"pkg/tool_one"},
				ToolDirs:    []string{"pkg"},
				Staging:     []string{},
			}
			if diff := cmp.Diff(want, loadTestState(t, toolsDir, results)); diff != "" {
				t.Errorf("package after a version that cannot load mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestCorruptArchiveLeavesTheRunningVersion(t *testing.T) {
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))

	loadTestUpload(t, pkgDir, loadTestArchive(t, loadTestVersionOne))
	loadTestScan(t, p)
	loadTestUpload(t, pkgDir, []byte("not a zip"))
	results := loadTestScan(t, p)

	want := loadedPackage{
		Files:       []string{"manifest.yaml", "old.txt", "package.zip", "package.zip.extracted", "tool_one"},
		Executables: []string{"pkg/tool_one"},
		ToolDirs:    []string{"pkg"},
		Staging:     []string{},
	}
	if diff := cmp.Diff(want, loadTestState(t, toolsDir, results)); diff != "" {
		t.Errorf("package after a corrupt archive mismatch (-want +got):\n%s", diff)
	}
}

type recordedLoadFailure struct {
	name    string
	version bundleVersion
	reason  string
}

func loadFailureRecorder(out *[]recordedLoadFailure) LoadFailedFunc {
	return func(name string, version bundleVersion, reason string) {
		*out = append(*out, recordedLoadFailure{name: name, version: version, reason: reason})
	}
}

func TestFailedPackageLoadIsTriedThreeTimesThirtySecondsApartThenReported(t *testing.T) {
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	var failures []recordedLoadFailure
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetLoadFailedHook(loadFailureRecorder(&failures))
	clock := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	loadTestUpload(t, pkgDir, []byte("not a zip"))

	steps := []struct {
		name          string
		advance       time.Duration
		wantReports   int
		wantRetryWait time.Duration
		wantRetryDue  bool
	}{
		{name: "first attempt fails and is not reported", advance: 0, wantReports: 0, wantRetryWait: 30 * time.Second, wantRetryDue: true},
		{name: "scan one second early does not count as an attempt", advance: 29 * time.Second, wantReports: 0, wantRetryWait: time.Second, wantRetryDue: true},
		{name: "second attempt at thirty seconds fails and is not reported", advance: time.Second, wantReports: 0, wantRetryWait: 30 * time.Second, wantRetryDue: true},
		{name: "third attempt fails and is reported", advance: 30 * time.Second, wantReports: 1, wantRetryWait: 0, wantRetryDue: false},
		{name: "later scan repeats the report and asks for no retry", advance: 5 * time.Minute, wantReports: 2, wantRetryWait: 0, wantRetryDue: false},
	}
	for _, step := range steps {
		clock = clock.Add(step.advance)
		loadTestScan(t, p)
		wait, due := p.RetryDue()
		if len(failures) != step.wantReports || wait != step.wantRetryWait || due != step.wantRetryDue {
			t.Fatalf("%s: reports, retry wait, retry due = %d, %v, %t, want %d, %v, %t",
				step.name, len(failures), wait, due, step.wantReports, step.wantRetryWait, step.wantRetryDue)
		}
	}
	last := failures[len(failures)-1]
	if last.name != "pkg" || !strings.HasPrefix(last.reason, "zip extraction failed") {
		t.Errorf("report = %+v, want package pkg, message starting with %q", last, "zip extraction failed")
	}

	loadTestUpload(t, pkgDir, []byte("another archive that is not a zip"))
	loadTestScan(t, p)
	if wait, due := p.RetryDue(); len(failures) != 2 || wait != 30*time.Second || !due {
		t.Errorf("after a new upload: reports, retry wait, retry due = %d, %v, %t, want 2, 30s, true", len(failures), wait, due)
	}
}

func TestUpdateThatCannotLoadIsTriedThreeTimesWhileACleanlyLoadedVersionServes(t *testing.T) {
	t.Parallel()
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	var failures []recordedLoadFailure
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetLoadFailedHook(loadFailureRecorder(&failures))
	clock := time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	binary, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"go_test_tool": string(binary)}))
	running := loadTestState(t, toolsDir, loadTestScan(t, p)).Executables
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "dep.whl": "x"}))

	reportsPerScan := []int{}
	var results []PackageResult
	for range packageLoadAttempts {
		results = loadTestScan(t, p)
		reportsPerScan = append(reportsPerScan, len(failures))
		clock = clock.Add(packageLoadRetryDelay)
	}

	if diff := cmp.Diff([]int{0, 0, 1}, reportsPerScan); diff != "" {
		t.Errorf("load failure reports after each scan mismatch (-want +got):\n%s", diff)
	}
	if len(failures) != 1 || !strings.HasPrefix(failures[0].reason, "setup failed") {
		t.Errorf("load failure reports = %+v, want one starting with %q", failures, "setup failed")
	}
	if diff := cmp.Diff(running, loadTestState(t, toolsDir, results).Executables); diff != "" {
		t.Errorf("tools served after the third attempt mismatch (-want +got):\n%s", diff)
	}
}

func TestFailedSetupScriptIsReportedWithoutAnSTRPath(t *testing.T) {
	t.Parallel()
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	var failures []recordedLoadFailure
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetLoadFailedHook(loadFailureRecorder(&failures))
	clock := time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	binary, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"go_test_tool": string(binary)}))
	loadTestScan(t, p)
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "setup.sh": "#!/bin/bash\nexit 1\n"}))

	for range packageLoadAttempts {
		loadTestScan(t, p)
		clock = clock.Add(packageLoadRetryDelay)
	}

	got := make([]string, 0, len(failures))
	for _, f := range failures {
		got = append(got, f.reason)
	}
	if diff := cmp.Diff([]string{"setup failed: setup.sh failed: exit status 1"}, got); diff != "" {
		t.Errorf("load failure reasons of an update whose setup.sh exits 1 mismatch (-want +got):\n%s", diff)
	}
}

func TestToolFailuresOfAFreshVersionAreReportedOnlyWhenItLoads(t *testing.T) {
	tests := []struct {
		name    string
		version map[string]string
		want    []string
	}{
		{
			name:    "version with one working and one missing tool reports the missing tool",
			version: map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript},
			want:    []string{"pkg tool_gone"},
		},
		{
			name:    "version with no working tool reports nothing on its first attempt",
			version: map[string]string{"manifest.yaml": loadTestManifestGone},
			want:    []string{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			toolsDir := t.TempDir()
			var failures []recordedFailure
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			p.SetDiscoveryFailedHook(failureRecorder(&failures))

			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), loadTestArchive(t, tc.version))
			loadTestScan(t, p)

			got := []string{}
			for _, f := range failures {
				got = append(got, f.pkg+" "+f.binary)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("failure reports after the first scan mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestReplacePackageContents_FailedPlacementRestoresTheRunningVersion(t *testing.T) {
	skipWithoutPermissionChecks(t)
	root := t.TempDir()
	pkgDir, incoming, replaced := filepath.Join(root, "pkg"), filepath.Join(root, "new"), filepath.Join(root, "old")
	writeTree(t, pkgDir, map[string]string{
		"tool_one": "old", "lib/helper.py": "old", "package.zip": "new zip", "package.zip.extracted": "old zip",
	})
	writeTree(t, incoming, map[string]string{"tool_one": "new", "added.txt": "new", "zlocked/x": "x"})
	lockDir(t, filepath.Join(incoming, "zlocked"))
	if err := os.Mkdir(replaced, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	err := replacePackageContents(pkgDir, incoming, replaced)

	if err == nil {
		t.Fatal("replacePackageContents with a folder that cannot be moved = nil, want an error")
	}
	assertContent(t, filepath.Join(pkgDir, "tool_one"), "old")
	assertContent(t, filepath.Join(pkgDir, "lib", "helper.py"), "old")
	assertContent(t, filepath.Join(pkgDir, "package.zip"), "new zip")
	assertContent(t, filepath.Join(pkgDir, "package.zip.extracted"), "old zip")
	assertMissing(t, filepath.Join(pkgDir, "added.txt"))
	assertMissing(t, filepath.Join(pkgDir, "zlocked"))
}

func TestSetupFailureOfAnUnpackedPackageGoesThroughTheTries(t *testing.T) {
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	for _, name := range []string{"package.zip.extracted", "dep.whl"} {
		if err := os.WriteFile(filepath.Join(pkgDir, name), []byte("x"), 0o600); err != nil {
			t.Fatalf("WriteFile(%q): %v", name, err)
		}
	}
	var loadFailures []recordedLoadFailure
	var toolFailures []recordedFailure
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetLoadFailedHook(loadFailureRecorder(&loadFailures))
	p.SetDiscoveryFailedHook(failureRecorder(&toolFailures))
	clock := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	reportsPerScan := []int{}
	for range packageLoadAttempts {
		loadTestScan(t, p)
		reportsPerScan = append(reportsPerScan, len(loadFailures)+len(toolFailures))
		clock = clock.Add(packageLoadRetryDelay)
	}

	if diff := cmp.Diff([]int{0, 0, 1}, reportsPerScan); diff != "" {
		t.Errorf("failure reports after each scan mismatch (-want +got):\n%s", diff)
	}
	if len(loadFailures) != 1 || !strings.HasPrefix(loadFailures[0].reason, "setup failed") {
		t.Errorf("load failure reports = %+v, want one starting with %q", loadFailures, "setup failed")
	}
}

func TestFailedLoadReportNamesTheVersionThatWasTried(t *testing.T) {
	brokenZip := []byte("not a zip")
	brokenUpload := bundleVersion{contentHash: twoSTRHash(brokenZip), uploadNumber: 1}
	tests := []struct {
		name         string
		next         bundleVersion
		fetchPending bool
		wantReports  []bundleVersion
		wantRetryDue bool
	}{
		{
			name:         "fixed upload whose download failed gets no report about the broken one",
			next:         bundleVersion{contentHash: "fixed-zip", uploadNumber: 2},
			fetchPending: true,
			wantReports:  []bundleVersion{brokenUpload},
		},
		{
			name:         "same zip uploaded again starts its tries over",
			next:         bundleVersion{contentHash: brokenUpload.contentHash, uploadNumber: 2},
			wantReports:  []bundleVersion{brokenUpload},
			wantRetryDue: true,
		},
		{
			name:        "no new upload repeats the report about the broken one",
			next:        brokenUpload,
			wantReports: []bundleVersion{brokenUpload, brokenUpload},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			toolsDir := t.TempDir()
			var failures []recordedLoadFailure
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			p.SetLoadFailedHook(loadFailureRecorder(&failures))
			listed := brokenUpload
			p.SetListing(func(string) (int, string, bool, bool) { return listed.uploadNumber, listed.contentHash, true, true })
			pending := false
			p.SetFetchPending(func(string) bool { return pending })
			clock := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
			p.now = func() time.Time { return clock }
			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), brokenZip)
			for range packageLoadAttempts {
				loadTestScan(t, p)
				clock = clock.Add(packageLoadRetryDelay)
			}

			listed, pending = tc.next, tc.fetchPending
			clock = clock.Add(5 * time.Minute)
			loadTestScan(t, p)

			got := []bundleVersion{}
			for _, f := range failures {
				got = append(got, f.version)
			}
			if diff := cmp.Diff(tc.wantReports, got, cmp.AllowUnexported(bundleVersion{})); diff != "" {
				t.Errorf("versions named by the failed reports mismatch (-want +got):\n%s", diff)
			}
			if _, due := p.RetryDue(); due != tc.wantRetryDue {
				t.Errorf("retry due after the next listing = %t, want %t", due, tc.wantRetryDue)
			}
		})
	}
}

func TestWorkerScansAgainWhenAPackageLoadIsDueForRetry(t *testing.T) {
	toolsets := t.TempDir()
	loadTestUpload(t, filepath.Join(toolsets, "pkg"), []byte("not a zip"))

	w := newTestWorker(t, &testServices{brk: newTestBroker(t)}, writeTestManifest(t))
	w.cfg.ToolsetsDir = toolsets
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	w.packageProcessor.now = func() time.Time { return time.Now().Add(time.Minute) }

	w.scheduleLoadRetry()

	select {
	case reason := <-w.reconcileTrigger:
		if reason != reconcileReasonRetry {
			t.Errorf("reconcile reason = %q, want %q", reason, reconcileReasonRetry)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reconcile was requested for a package load that is due for another attempt")
	}
}

func workerWithARefusedVersionBesideTheRunningOne(t *testing.T) (*Worker, string) {
	t.Helper()
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	loadTestUpload(t, pkgDir, loadTestArchive(t, loadTestVersionOne))
	w := newTestWorker(t, &testServices{brk: newTestBroker(t)}, writeTestManifest(t))
	w.cfg.ToolsetsDir = toolsDir
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{
		"manifest.yaml": loadTestManifestOne, "tool_one": loadTestScript, "dep.whl": "x",
	}))
	w.packageScanOnce(t.Context())
	return w, toolsDir
}

var runningVersionWithARefusedOneBeside = []string{"manifest.yaml", "old.txt", "package.zip", "package.zip.extracted", "tool_one"}

func TestManifestReloadLeavesARefusedPackageVersionPacked(t *testing.T) {
	t.Parallel()
	w, toolsDir := workerWithARefusedVersionBesideTheRunningOne(t)

	if _, err := w.manifest.Reload(t.Context()); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	if diff := cmp.Diff(runningVersionWithARefusedOneBeside, loadTestState(t, toolsDir, nil).Files); diff != "" {
		t.Errorf("running package after a manifest reload mismatch (-want +got):\n%s", diff)
	}
}

func TestToolDirSetupLeavesARefusedPackageVersionPacked(t *testing.T) {
	t.Parallel()
	w, toolsDir := workerWithARefusedVersionBesideTheRunningOne(t)

	w.setupToolDirs(t.Context(), map[string]struct{}{"pkg" + PackageToolSep + "tool_one": {}})

	if diff := cmp.Diff(runningVersionWithARefusedOneBeside, loadTestState(t, toolsDir, nil).Files); diff != "" {
		t.Errorf("running package after its tool dir was set up again mismatch (-want +got):\n%s", diff)
	}
}

func TestAZipRefusedWhileTheListNamedTheOldUploadLoadsOnceTheListMovesOn(t *testing.T) {
	t.Parallel()
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	binary, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	one := loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "upload.txt": "1"})
	two := loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "upload.txt": "2"})
	hashOf := func(zip []byte) string {
		sum := sha256.Sum256(zip)
		return hex.EncodeToString(sum[:])
	}
	listed := bundleVersion{uploadNumber: 1, contentHash: hashOf(one)}
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetListing(func(string) (int, string, bool, bool) { return listed.uploadNumber, listed.contentHash, true, true })
	loadTestUpload(t, pkgDir, one)
	loadTestScan(t, p)

	loadTestUpload(t, pkgDir, two)
	loadTestScan(t, p)
	refusedWhileListingOne := p.loadedArchiveHash("pkg")
	listed = bundleVersion{uploadNumber: 2, contentHash: hashOf(two)}
	loadTestScan(t, p)

	got := map[string]string{"while the list names upload 1": refusedWhileListingOne, "once the list names upload 2": p.loadedArchiveHash("pkg")}
	want := map[string]string{"while the list names upload 1": hashOf(one), "once the list names upload 2": hashOf(two)}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("loaded upload mismatch (-want +got):\n%s", diff)
	}
}

func TestALoadedVersionIsCompleteOnlyWhenEveryToolItDeclaresIsServed(t *testing.T) {
	tests := []struct {
		name         string
		files        map[string]string
		wantComplete bool
		wantTools    []string
	}{
		{
			name:         "every declared tool resolves",
			files:        map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript, "tool_gone": loadTestScript},
			wantComplete: true,
			wantTools:    []string{"tool_gone", "tool_one"},
		},
		{
			name:         "a declared tool that cannot be set up leaves the version partial and the rest served",
			files:        map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript},
			wantComplete: false,
			wantTools:    []string{"tool_one"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolsDir := t.TempDir()
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), loadTestArchive(t, tc.files))

			results := loadTestScan(t, p)

			got := []string{}
			for _, r := range results {
				for _, tool := range r.Tools {
					got = append(got, tool.name)
				}
			}
			slices.Sort(got)
			if diff := cmp.Diff(tc.wantTools, got); diff != "" {
				t.Errorf("served tools mismatch (-want +got):\n%s", diff)
			}
			if complete := p.loadedComplete("pkg"); complete != tc.wantComplete {
				t.Errorf("loadedComplete = %t, want %t", complete, tc.wantComplete)
			}
		})
	}
}

func TestAPartialVersionBecomesCompleteWhenTheNextUploadServesEveryTool(t *testing.T) {
	toolsDir := t.TempDir()
	pkgDir := filepath.Join(toolsDir, "pkg")
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript}))
	loadTestScan(t, p)
	partialFirst := p.loadedComplete("pkg")

	loadTestUpload(t, pkgDir, loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript, "tool_gone": loadTestScript}))
	loadTestScan(t, p)

	got := map[string]bool{"first upload": partialFirst, "fixed upload": p.loadedComplete("pkg")}
	if diff := cmp.Diff(map[string]bool{"first upload": false, "fixed upload": true}, got); diff != "" {
		t.Errorf("loadedComplete per upload mismatch (-want +got):\n%s", diff)
	}
}

func TestARestartedProcessorRecoversTheUnpackedVersionsHashAndCompleteness(t *testing.T) {
	tests := []struct {
		name         string
		files        map[string]string
		wantComplete bool
	}{
		{name: "complete version", files: map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript, "tool_gone": loadTestScript}, wantComplete: true},
		{name: "partial version", files: map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript}, wantComplete: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolsDir := t.TempDir()
			archive := loadTestArchive(t, tc.files)
			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), archive)
			loadTestScan(t, NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer))))

			restarted := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			loadTestScan(t, restarted)

			sum := sha256.Sum256(archive)
			type version struct {
				Hash     string
				Complete bool
			}
			got := version{Hash: restarted.loadedArchiveHash("pkg"), Complete: restarted.loadedComplete("pkg")}
			if diff := cmp.Diff(version{Hash: hex.EncodeToString(sum[:]), Complete: tc.wantComplete}, got); diff != "" {
				t.Errorf("version after a restart mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestAHeldBackScanStillLoadsTheListedZipOnceItIsNoLongerHeldBack(t *testing.T) {
	binary, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	one := loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "upload.txt": "1"})
	two := loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "upload.txt": "2"})
	versionOne := bundleVersion{uploadNumber: 1, contentHash: twoSTRHash(one)}
	versionTwo := bundleVersion{uploadNumber: 2, contentHash: twoSTRHash(two)}
	type step struct {
		listed  bundleVersion
		pending bool
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{
			name:  "the new zip lands while this STR's list still says its copy is pending",
			steps: []step{{listed: versionOne, pending: true}, {listed: versionTwo}},
		},
		{
			name:  "the new zip lands before the list names it, then a download blip holds it back",
			steps: []step{{listed: versionOne}, {listed: versionTwo, pending: true}, {listed: versionTwo}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			toolsDir := t.TempDir()
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			listed, pending := versionOne, false
			p.SetListing(func(string) (int, string, bool, bool) { return listed.uploadNumber, listed.contentHash, true, true })
			p.SetFetchPending(func(string) bool { return pending })
			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), one)
			loadTestScan(t, p)
			if got := p.loadedArchiveHash("pkg"); got != versionOne.contentHash {
				t.Fatalf("loaded before the new upload = %s, want upload 1", got)
			}

			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), two)
			for _, s := range tc.steps {
				listed, pending = s.listed, s.pending
				loadTestScan(t, p)
			}

			if got := p.loadedArchiveHash("pkg"); got != versionTwo.contentHash {
				t.Errorf("loaded after the list names upload 2 and nothing holds it back = %s, want upload 2 (%s)", got, versionTwo.contentHash)
			}
		})
	}
}

func TestAVersionWhoseToolsCannotRunHereIsAFailedLoadAndTheWorkingVersionKeepsServing(t *testing.T) {
	t.Parallel()
	foreignMachine := uint16(0x3e)
	if runtime.GOARCH == "amd64" {
		foreignMachine = 0xb7
	}
	binary, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	working := loadTestArchive(t, map[string]string{"go_test_tool": string(binary), "upload.txt": "1"})
	foreign := loadTestArchive(t, map[string]string{
		"manifest.yaml": "version: 1\ntools:\n  remote_tool:\n    runtime: binary\n",
		"remote_tool":   elfHeader(foreignMachine),
	})
	toolsDir := t.TempDir()
	var reports []recordedLoadFailure
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetLoadFailedHook(loadFailureRecorder(&reports))
	listed := bundleVersion{uploadNumber: 1, contentHash: twoSTRHash(working)}
	p.SetListing(func(string) (int, string, bool, bool) { return listed.uploadNumber, listed.contentHash, true, true })
	clock := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	loadTestUpload(t, filepath.Join(toolsDir, "pkg"), working)
	loadTestScan(t, p)

	listed = bundleVersion{uploadNumber: 2, contentHash: twoSTRHash(foreign)}
	loadTestUpload(t, filepath.Join(toolsDir, "pkg"), foreign)
	for range packageLoadAttempts {
		loadTestScan(t, p)
		clock = clock.Add(packageLoadRetryDelay)
	}

	if got := p.loadedArchiveHash("pkg"); got != twoSTRHash(working) {
		t.Errorf("version served during the tries of an upload whose tools cannot run here = %s, want the working upload", got)
	}
	if len(reports) != 1 || reports[0].version != listed || !strings.Contains(reports[0].reason, "cannot run on this host") || strings.Contains(reports[0].reason, ".staging") {
		t.Errorf("failed reports = %+v, want one for upload 2 with the host reason and no staging path", reports)
	}
}
