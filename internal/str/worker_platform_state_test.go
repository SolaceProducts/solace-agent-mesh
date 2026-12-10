// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
)

const (
	stateTestInvokePrefix = "test-ns/a2a/v1/sam_remote_tool/invoke/"
	stateTestInitPrefix   = "test-ns/a2a/v1/sam_remote_tool/init/"
)

func answerListsGone(s *platformState, names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.gone == nil {
		s.gone = make(map[string]struct{}, len(names))
	}
	for _, name := range names {
		s.gone[name] = struct{}{}
	}
}

func stateTestWorker(t *testing.T, brk broker.Broker) *Worker {
	t.Helper()
	w := newTestWorker(t, &testServices{brk: brk}, writeAlphaBetaManifest(t))
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := w.syncSubscriptions(); err != nil {
		t.Fatalf("syncSubscriptions: %v", err)
	}
	return w
}

func stateTestHold(t *testing.T, w *Worker, brk broker.Broker, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if err := brk.Subscribe(w.queue, stateTestInvokePrefix+tool); err != nil {
			t.Fatalf("Subscribe(%q): %v", tool, err)
		}
		w.subsMu.Lock()
		w.subscribedTools[tool] = struct{}{}
		w.subsMu.Unlock()
	}
}

func stateTestBound(w *Worker, brk *flakyBroker, tools ...string) map[string]bool {
	bound := map[string]bool{}
	for _, tool := range tools {
		bound[tool] = brk.bound(w.queue, stateTestInvokePrefix+tool)
	}
	return bound
}

func TestGoneSubscriptionIsRemovedOnlyOnThePlatformsWord(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		state     string
		wantBound map[string]bool
	}{
		{
			name:      "tool of a toolset the platform no longer lists is removed",
			state:     `{"toolsets":[],"skills":[],"goneTools":["weather__radar"]}`,
			wantBound: map[string]bool{"weather__radar": false, "weather__forecast": true, "alpha_tool": true},
		},
		{
			name:      "gone name this STR still has loaded is kept",
			state:     `{"toolsets":[],"skills":[],"goneTools":["alpha_tool"]}`,
			wantBound: map[string]bool{"weather__radar": true, "weather__forecast": true, "alpha_tool": true},
		},
		{
			name:      "gone tool of a listed toolset is removed although this STR has not loaded that upload",
			state:     `{"toolsets":[{"name":"weather","uploadNumber":2,"contentHash":"abc"}],"skills":[],"goneTools":["weather__radar"]}`,
			wantBound: map[string]bool{"weather__radar": false, "weather__forecast": true, "alpha_tool": true},
		},
		{
			name:      "gone tool of a listed toolset that failed is removed",
			state:     `{"toolsets":[{"name":"weather","uploadNumber":2,"contentHash":"abc","failed":true}],"skills":[],"goneTools":["weather__radar"]}`,
			wantBound: map[string]bool{"weather__radar": false, "weather__forecast": true, "alpha_tool": true},
		},
		{
			name:      "tool nobody lists as gone is kept although it is not loaded",
			state:     `{"toolsets":[],"skills":[],"goneTools":[]}`,
			wantBound: map[string]bool{"weather__radar": true, "weather__forecast": true, "alpha_tool": true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestWorker(t, brk)
			stateTestHold(t, w, brk, "weather__radar", "weather__forecast")

			w.handlePlatformState(answerLatestAsk(t, w, tc.state))
			w.releaseGoneTools()

			if diff := cmp.Diff(tc.wantBound, stateTestBound(w, brk, "weather__radar", "weather__forecast", "alpha_tool")); diff != "" {
				t.Errorf("subscriptions on the queue after state %s mismatch (-want +got):\n%s", tc.state, diff)
			}
		})
	}
}

func TestToolThatLeavesTheManifestKeepsItsSubscriptionAndIsNotReportedRemoved(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestWorker(t, brk)
	removed := hopTap(t, brk, "removed-tap", "test-ns/a2a/v1/sam_remote_tool/removed/>")

	const bundled = "charts__render"
	w.manifest.Register(bundled, &ManifestEntry{ToolName: "render"})
	if err := w.syncSubscriptions(); err != nil {
		t.Fatalf("syncSubscriptions with %s loaded: %v", bundled, err)
	}
	if !brk.bound(w.queue, stateTestInvokePrefix+bundled) {
		t.Fatalf("%s is not on the queue after it was loaded", bundled)
	}

	w.manifest.Unregister(bundled)
	if w.manifest.GetTool(bundled) != nil {
		t.Fatalf("%s is still in the manifest after Unregister", bundled)
	}
	w.applyManifestDiff(t.Context(), &ManifestDiff{Removed: map[string]struct{}{bundled: {}}})

	if !brk.bound(w.queue, stateTestInvokePrefix+bundled) {
		t.Errorf("%s left the queue when it left the manifest, want it kept until the platform lists it as gone", bundled)
	}
	if got := hopDrain(t, brk, removed, hopQuietPeriod); len(got) != 0 {
		t.Errorf("removed notifications published by the STR = %d, want none", len(got))
	}
}

type orderRecordingBroker struct {
	*flakyBroker
	mu           sync.Mutex
	steps        []string
	failAnnounce bool
}

func (b *orderRecordingBroker) record(step string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.steps = append(b.steps, step)
}

func (b *orderRecordingBroker) PublishGuaranteed(ctx context.Context, topic string, msg *broker.Message) error {
	if tool, ok := strings.CutPrefix(topic, stateTestInitPrefix); ok {
		if b.failAnnounce {
			return errors.New("simulated publish failure")
		}
		b.record("announce " + tool)
	}
	return b.flakyBroker.PublishGuaranteed(ctx, topic, msg)
}

func (b *orderRecordingBroker) Subscribe(q broker.Queue, topic string) error {
	err := b.flakyBroker.Subscribe(q, topic)
	if tool, ok := strings.CutPrefix(topic, stateTestInvokePrefix); ok && err == nil {
		b.record("subscribe " + tool)
	}
	return err
}

func (b *orderRecordingBroker) stepsFor(tool string) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	steps := []string{}
	for _, s := range b.steps {
		if strings.HasSuffix(s, " "+tool) {
			steps = append(steps, s)
		}
	}
	return steps
}

func TestToolIsAnnouncedWithAGuaranteedPublishBeforeItIsSubscribed(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		failAnnounce  bool
		failSubscribe bool
		wantSyncError bool
		wantSteps     []string
		wantAfterHeal []string
	}{
		{
			name:          "tool is announced then subscribed",
			wantSteps:     []string{"announce alpha_tool", "subscribe alpha_tool"},
			wantAfterHeal: []string{"announce alpha_tool", "subscribe alpha_tool"},
		},
		{
			name:          "tool whose announcement fails is not subscribed until the announcement goes out",
			failAnnounce:  true,
			wantSyncError: true,
			wantSteps:     []string{},
			wantAfterHeal: []string{"announce alpha_tool", "subscribe alpha_tool"},
		},
		{
			name:          "tool whose subscribe fails is not announced a second time on the retry",
			failSubscribe: true,
			wantSyncError: true,
			wantSteps:     []string{"announce alpha_tool"},
			wantAfterHeal: []string{"announce alpha_tool", "subscribe alpha_tool"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := &orderRecordingBroker{flakyBroker: newFlakyBroker(t), failAnnounce: tc.failAnnounce}
			if tc.failSubscribe {
				brk.failSubscribeOn(stateTestInvokePrefix + "alpha_tool")
			}
			w := newTestWorker(t, &testServices{brk: brk}, writeAlphaBetaManifest(t))
			if err := w.Init(t.Context(), nil); err != nil {
				t.Fatalf("Init: %v", err)
			}

			syncErr := w.syncSubscriptions()
			if (syncErr != nil) != tc.wantSyncError {
				t.Errorf("syncSubscriptions = %v, want an error: %t", syncErr, tc.wantSyncError)
			}
			if diff := cmp.Diff(tc.wantSteps, brk.stepsFor("alpha_tool")); diff != "" {
				t.Errorf("broker steps for alpha_tool mismatch (-want +got):\n%s", diff)
			}

			brk.heal()
			brk.failAnnounce = false
			if err := w.syncSubscriptions(); err != nil {
				t.Fatalf("syncSubscriptions after the broker recovered: %v", err)
			}
			if diff := cmp.Diff(tc.wantAfterHeal, brk.stepsFor("alpha_tool")); diff != "" {
				t.Errorf("broker steps for alpha_tool after the broker recovered mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func stateTestListing(listed map[string]packageListingRow) PackageListingFunc {
	return func(name string) (int, string, bool, bool) {
		row, ok := listed[name]
		return row.upload, row.hash, ok && !row.failed, true
	}
}

type packageListingRow struct {
	upload int
	hash   string
	failed bool
}

func TestPackageIsLoadedOnlyWhenThePlatformListsThatUpload(t *testing.T) {
	t.Parallel()
	archive := loadTestArchive(t, loadTestVersionOne)
	sum := sha256.Sum256(archive)
	archiveHash := hex.EncodeToString(sum[:])
	tests := []struct {
		name        string
		listed      map[string]packageListingRow
		wantTools   []string
		wantArchive string
	}{
		{
			name:        "listed upload with the same hash is loaded",
			listed:      map[string]packageListingRow{"pkg": {upload: 3, hash: archiveHash}},
			wantTools:   []string{"pkg/tool_one"},
			wantArchive: "package.zip.extracted",
		},
		{
			name:        "listed upload with no hash on record is loaded",
			listed:      map[string]packageListingRow{"pkg": {upload: 3}},
			wantTools:   []string{"pkg/tool_one"},
			wantArchive: "package.zip.extracted",
		},
		{
			name:        "zip that is not the listed upload is not loaded",
			listed:      map[string]packageListingRow{"pkg": {upload: 3, hash: "0000"}},
			wantTools:   []string{},
			wantArchive: "package.zip",
		},
		{
			name:        "upload the platform lists as failed is not loaded",
			listed:      map[string]packageListingRow{"pkg": {upload: 3, hash: archiveHash, failed: true}},
			wantTools:   []string{},
			wantArchive: "package.zip",
		},
		{
			name:        "package the platform does not list is not loaded",
			listed:      map[string]packageListingRow{"other": {upload: 1}},
			wantTools:   []string{},
			wantArchive: "package.zip",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolsDir := t.TempDir()
			p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
			p.SetListing(stateTestListing(tc.listed))
			loadTestUpload(t, filepath.Join(toolsDir, "pkg"), archive)

			results := loadTestScan(t, p)

			state := loadTestState(t, toolsDir, results)
			if diff := cmp.Diff(tc.wantTools, state.Executables); diff != "" {
				t.Errorf("loaded tools mismatch (-want +got):\n%s", diff)
			}
			if _, err := os.Stat(filepath.Join(toolsDir, "pkg", tc.wantArchive)); err != nil {
				t.Errorf("archive %s in the package folder: %v, want it there", tc.wantArchive, err)
			}
		})
	}
}

func TestLoadedToolsetIsUnloadedWhenThePlatformListsItAsFailed(t *testing.T) {
	t.Parallel()
	toolsDir := t.TempDir()
	listed := map[string]packageListingRow{"pkg": {upload: 1}}
	p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
	p.SetListing(stateTestListing(listed))
	loadTestUpload(t, filepath.Join(toolsDir, "pkg"), loadTestArchive(t, loadTestVersionOne))
	before := loadTestState(t, toolsDir, loadTestScan(t, p))

	listed["pkg"] = packageListingRow{upload: 1, failed: true}
	after := loadTestState(t, toolsDir, loadTestScan(t, p))

	if diff := cmp.Diff([]string{"pkg/tool_one"}, before.Executables); diff != "" {
		t.Errorf("tools while the toolset is listed as loadable mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{}, after.Executables); diff != "" {
		t.Errorf("tools after the platform listed the toolset as failed mismatch (-want +got):\n%s", diff)
	}
}

func stateTestPackageDir(t *testing.T, toolsDir, name string) string {
	t.Helper()
	dir := filepath.Join(toolsDir, name)
	loadTestUpload(t, dir, []byte("zip"))
	return dir
}

func TestPackagesThePlatformDoesNotListAreRemovedOnceItsListIsKnown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		state       string
		wantLeft    []string
		wantRemoves int64
	}{
		{
			name:        "unlisted package is removed with its mirror entry and listed ones stay",
			state:       `{"toolsets":[{"name":"listed","uploadNumber":1}],"skills":[],"goneTools":[]}`,
			wantLeft:    []string{"listed", "notes"},
			wantRemoves: 1,
		},
		{
			name:        "nothing is removed before the platform has answered",
			state:       "",
			wantLeft:    []string{"listed", "notes", "unlisted"},
			wantRemoves: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			toolsDir := t.TempDir()
			stateTestPackageDir(t, toolsDir, "listed")
			stateTestPackageDir(t, toolsDir, "unlisted")
			if err := os.MkdirAll(filepath.Join(toolsDir, "notes"), 0o755); err != nil {
				t.Fatalf("MkdirAll(notes): %v", err)
			}
			mirror := &recordingMirror{}
			w := &Worker{
				packageProcessor: NewPackageProcessor(toolsDir, discardLogger()),
				packageStore:     mirror,
				logger:           discardLogger(),
				reconcileTrigger: make(chan reconcileReason, 1),
			}
			if tc.state != "" {
				w.handlePlatformState(answerLatestAsk(t, w, tc.state))
			}

			w.pruneUnlistedPackages(t.Context(), reconcileReasonPeriodic)

			entries, err := os.ReadDir(toolsDir)
			if err != nil {
				t.Fatalf("ReadDir: %v", err)
			}
			left := []string{}
			for _, e := range entries {
				left = append(left, e.Name())
			}
			if diff := cmp.Diff(tc.wantLeft, left); diff != "" {
				t.Errorf("folders left mismatch (-want +got):\n%s", diff)
			}
			if got := mirror.removes.Load(); got != tc.wantRemoves {
				t.Errorf("mirror removes = %d, want %d", got, tc.wantRemoves)
			}
		})
	}
}

func stateTestSyncWorker(t *testing.T, brk broker.Broker) *Worker {
	t.Helper()
	w := stateTestWorker(t, brk)
	w.packageStore = &recordingMirror{}
	return w
}

func TestUploadNotificationOnceTheListIsKnownOnlyAsksAndLeavesTheListedVersions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		notify func(w *Worker)
		listed func(w *Worker) a2a.STRBundle
	}{
		{
			name: "toolset",
			notify: func(w *Worker) {
				w.handleToolSyncEvent(t.Context(), "test-ns/sam/v1/sync/tools", syncNotifyPayload{Reason: "tool.uploaded", Name: "weather"})
			},
			listed: func(w *Worker) a2a.STRBundle { b, _, _ := w.platform.toolset("weather"); return b },
		},
		{
			name: "skill",
			notify: func(w *Worker) {
				w.handleSkillSyncEvent(t.Context(), "test-ns/sam/v1/sync/skills", syncNotifyPayload{Reason: "skill.uploaded", Name: "weather"})
			},
			listed: func(w *Worker) a2a.STRBundle { b, _, _ := w.platform.skill("weather"); return b },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestWorker(t, brk)
			w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[{"name":"weather","uploadNumber":4,"contentHash":"h4"}],`+
				`"skills":[{"name":"weather","uploadNumber":4,"contentHash":"h4"}],"goneTools":[]}`))
			for len(w.reconcileTrigger) > 0 {
				<-w.reconcileTrigger
			}
			asks := hopTap(t, brk, "ask-tap", a2a.STRStateRequestTopic("test-ns"))

			tc.notify(w)

			want := a2a.STRBundle{Name: "weather", UploadNumber: 4, ContentHash: "h4"}
			if diff := cmp.Diff(want, tc.listed(w)); diff != "" {
				t.Errorf("listed version after the notification mismatch (-want +got):\n%s", diff)
			}
			if n := len(w.reconcileTrigger); n != 0 {
				t.Errorf("reconcile wake-ups after the notification = %d, want 0 until the answer arrives", n)
			}
			if got := hopDrain(t, brk, asks, hopQuietPeriod); len(got) != 1 {
				t.Errorf("asks after the notification = %d, want 1", len(got))
			}
		})
	}
}

func TestUploadWhoseCopyIsPendingGetsNoVerdict(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestWorker(t, brk)
	w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[{"name":"copying","uploadNumber":2,"contentHash":"h2","copyPending":true},{"name":"copied","uploadNumber":2,"contentHash":"h2"}],`+
		`"skills":[{"name":"copying","uploadNumber":2,"contentHash":"h2","copyPending":true},{"name":"copied","uploadNumber":2,"contentHash":"h2"}],"goneTools":[]}`))

	got := map[string]bool{
		"toolset copying": w.packageFetchPending("copying"), "toolset copied": w.packageFetchPending("copied"),
		"skill copying": w.skillFetchPending("copying"), "skill copied": w.skillFetchPending("copied"),
	}
	want := map[string]bool{"toolset copying": true, "toolset copied": false, "skill copying": true, "skill copied": false}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("waiting without a verdict mismatch (-want +got):\n%s", diff)
	}
}

func TestFailureReportsNameTheirBundleKindAndVersion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		publish func(w *Worker)
		want    remotetool.FailedDiscoveryParams
	}{
		{
			name: "toolset load failure names the toolset and the version it tried",
			publish: func(w *Worker) {
				w.publishToolsetLoadFailed("weather", bundleVersion{contentHash: "h3", uploadNumber: 3}, "setup failed")
			},
			want: remotetool.FailedDiscoveryParams{ToolName: "weather___setup", ErrorMessage: "setup failed", ErrorCode: string(remotetool.ErrSchemaFailed),
				Kind: remotetool.BundleKindToolset, Bundle: "weather", ContentHash: "h3", UploadNumber: 3},
		},
		{
			name: "skill load failure names the skill and the version it tried",
			publish: func(w *Worker) {
				w.publishSkillLoadFailed("charts", bundleVersion{contentHash: "h3", uploadNumber: 3}, "not a zip")
			},
			want: remotetool.FailedDiscoveryParams{ToolName: "charts___setup", ErrorMessage: "not a zip", ErrorCode: string(remotetool.ErrSchemaFailed),
				Kind: remotetool.BundleKindSkill, Bundle: "charts", ContentHash: "h3", UploadNumber: 3},
		},
		{
			name:    "tool failure of a toolset names the toolset and no upload",
			publish: func(w *Worker) { w.publishFailedDiscovery("weather", "one_tool", "schema failed") },
			want: remotetool.FailedDiscoveryParams{ToolName: "weather__one_tool", ErrorMessage: "schema failed", ErrorCode: string(remotetool.ErrSchemaFailed),
				Kind: remotetool.BundleKindToolset, Bundle: "weather", ToolLevel: true},
		},
		{
			name: "tool failure of a skill tool names the skill and no upload",
			publish: func(w *Worker) {
				w.reportUnservable(&ManifestEntry{ToolName: "charts__render", ownerSkill: "charts"}, "binary missing")
			},
			want: remotetool.FailedDiscoveryParams{ToolName: "charts__render", ErrorMessage: "binary missing", ErrorCode: string(remotetool.ErrSchemaFailed),
				Kind: remotetool.BundleKindSkill, Bundle: "charts", ToolLevel: true},
		},
		{
			name:    "tool failure of a built-in tool names no bundle",
			publish: func(w *Worker) { w.reportUnservable(&ManifestEntry{ToolName: "alpha_tool"}, "binary missing") },
			want:    remotetool.FailedDiscoveryParams{ToolName: "alpha_tool", ErrorMessage: "binary missing", ErrorCode: string(remotetool.ErrSchemaFailed)},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestWorker(t, brk)
			failed := hopTap(t, brk, "failed-tap", "test-ns/a2a/v1/sam_remote_tool/failed/>")

			tc.publish(w)

			reports := hopDrain(t, brk, failed, hopReplyTimeout)
			if len(reports) != 1 {
				t.Fatalf("failed reports = %d, want 1", len(reports))
			}
			var got struct {
				Params remotetool.FailedDiscoveryParams `json:"params"`
			}
			if err := json.Unmarshal(reports[0].Payload, &got); err != nil {
				t.Fatalf("failed report payload: %v", err)
			}
			if diff := cmp.Diff(tc.want, got.Params, cmpopts.IgnoreFields(remotetool.FailedDiscoveryParams{}, "RuntimeOS", "RuntimeArch", "RuntimePythonVersion")); diff != "" {
				t.Errorf("failure report mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestRetiredBuiltinToolIsRemovedFromTheQueueAtStart(t *testing.T) {
	saved := retiredBuiltinTools
	retiredBuiltinTools = []string{"old_builtin", "alpha_tool"}
	t.Cleanup(func() { retiredBuiltinTools = saved })
	brk := newFlakyBroker(t)
	w := newTestWorker(t, &testServices{brk: brk}, writeAlphaBetaManifest(t))
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := brk.Subscribe(w.queue, stateTestInvokePrefix+"old_builtin"); err != nil {
		t.Fatalf("Subscribe(old_builtin): %v", err)
	}

	if err := w.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })

	want := map[string]bool{"old_builtin": false, "alpha_tool": true}
	if diff := cmp.Diff(want, stateTestBound(w, brk, "old_builtin", "alpha_tool")); diff != "" {
		t.Errorf("subscriptions after start mismatch (-want +got):\n%s", diff)
	}
}

func TestSTRAsksForThePlatformsListUntilItAnswers(t *testing.T) {
	saved := platformStateAskRetry
	platformStateAskRetry = 30 * time.Millisecond
	t.Cleanup(func() { platformStateAskRetry = saved })
	brk := newFlakyBroker(t)
	asks := hopTap(t, brk, "ask-tap", "test-ns/sam/v1/lifecycle/str/state_request")
	w := newTestWorker(t, &testServices{brk: brk}, writeAlphaBetaManifest(t))
	startTestWorker(t, w)

	for range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), hopReplyTimeout)
		msg, err := brk.Receive(ctx, asks)
		cancel()
		if err != nil {
			t.Fatalf("the STR stopped asking before the platform answered: %v", err)
		}
		msg.Ack()
	}

	answerAsksUntilKnown(t, w, brk, asks, `{"messageId":"m1","toolsets":[{"name":"weather","uploadNumber":7}],"skills":[],"goneTools":[]}`)
	if bundle, listed, _ := w.platform.toolset("weather"); !listed || bundle.UploadNumber != 7 {
		t.Errorf("weather after the state message = %+v listed %t, want upload 7 listed", bundle, listed)
	}
	hopDrain(t, brk, asks, hopQuietPeriod)
	if late := hopDrain(t, brk, asks, 5*platformStateAskRetry); len(late) != 0 {
		t.Errorf("asks after the platform answered = %d, want none until the next check", len(late))
	}
}

func skillTestUpload(t *testing.T, skillsDir, name string, archive []byte) {
	t.Helper()
	dir := filepath.Join(skillsDir, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skill.zip"), archive, 0o600); err != nil {
		t.Fatalf("WriteFile(skill.zip): %v", err)
	}
}

func TestSkillThatCannotBeUnpackedIsReportedAfterThreeTriesAndAgainAfterFiveMinutes(t *testing.T) {
	t.Parallel()
	skillsDir := t.TempDir()
	skillTestUpload(t, skillsDir, "charts", []byte("not a zip"))
	var reports []string
	p := NewSkillProcessor(skillsDir, discardLogger())
	p.SetLoadFailedHook(func(skill string, _ bundleVersion, _ string) { reports = append(reports, skill) })
	clock := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }

	steps := []struct {
		name        string
		advance     time.Duration
		wantReports []string
	}{
		{name: "first try is not reported", advance: 0, wantReports: nil},
		{name: "second try thirty seconds later is not reported", advance: packageLoadRetryDelay, wantReports: nil},
		{name: "third try reports the failed load", advance: packageLoadRetryDelay, wantReports: []string{"charts"}},
		{name: "scan four minutes later does not repeat the report", advance: 4 * time.Minute, wantReports: []string{"charts"}},
		{name: "scan five minutes after the report repeats it", advance: time.Minute, wantReports: []string{"charts", "charts"}},
	}
	for _, step := range steps {
		clock = clock.Add(step.advance)
		if _, err := p.ProcessAll(); err != nil {
			t.Fatalf("%s: ProcessAll: %v", step.name, err)
		}
		if diff := cmp.Diff(step.wantReports, reports); diff != "" {
			t.Fatalf("%s: reports mismatch (-want +got):\n%s", step.name, diff)
		}
	}
}

func TestSkillIsUnpackedOnlyWhenThePlatformListsItAsLoadable(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		loadable     bool
		wantUnpacked bool
	}{
		{name: "skill the platform lists as loadable is unpacked", loadable: true, wantUnpacked: true},
		{name: "skill the platform lists as failed or does not list is left packed", loadable: false, wantUnpacked: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			skillsDir := t.TempDir()
			skillTestUpload(t, skillsDir, "charts", loadTestArchive(t, map[string]string{"SKILL.md": "---\nname: charts\ndescription: draws\n---\n"}))
			p := NewSkillProcessor(skillsDir, discardLogger())
			p.SetLoadable(func(string) bool { return tc.loadable })

			if _, err := p.ProcessAll(); err != nil {
				t.Fatalf("ProcessAll: %v", err)
			}

			if got := isExtractedSkillDir(filepath.Join(skillsDir, "charts")); got != tc.wantUnpacked {
				t.Errorf("skill unpacked = %t, want %t", got, tc.wantUnpacked)
			}
		})
	}
}

func TestSkillsThePlatformDoesNotListOrListsAsFailedAreRemoved(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		state       string
		wantLeft    []string
		wantRemoved []string
	}{
		{
			name:        "unlisted and failed skills are removed through the mirror so its download cache forgets them",
			state:       `{"toolsets":[],"skills":[{"name":"listed","uploadNumber":1},{"name":"broken","uploadNumber":2,"failed":true}],"goneTools":[]}`,
			wantLeft:    []string{"listed", "packed"},
			wantRemoved: []string{"broken", "unlisted"},
		},
		{
			name:        "nothing is removed before the platform has answered",
			state:       "",
			wantLeft:    []string{"broken", "listed", "packed", "unlisted"},
			wantRemoved: nil,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			skillsDir := t.TempDir()
			for _, name := range []string{"listed", "broken", "unlisted"} {
				dir := filepath.Join(skillsDir, name)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatalf("MkdirAll(%q): %v", dir, err)
				}
				if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: x\n---\n"), 0o600); err != nil {
					t.Fatalf("WriteFile(SKILL.md): %v", err)
				}
			}
			skillTestUpload(t, skillsDir, "packed", []byte("zip"))
			mirror := &recordingMirror{localDir: skillsDir}
			w := &Worker{
				cfg:              WorkerConfig{SkillsDir: skillsDir},
				skillStore:       mirror,
				logger:           discardLogger(),
				reconcileTrigger: make(chan reconcileReason, 1),
			}
			if tc.state != "" {
				w.handlePlatformState(answerLatestAsk(t, w, tc.state))
			}

			w.pruneUnlistedSkills(t.Context(), reconcileReasonPeriodic)

			entries, err := os.ReadDir(skillsDir)
			if err != nil {
				t.Fatalf("ReadDir: %v", err)
			}
			left := []string{}
			for _, e := range entries {
				left = append(left, e.Name())
			}
			if diff := cmp.Diff(tc.wantLeft, left); diff != "" {
				t.Errorf("skill folders left mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(tc.wantRemoved, mirror.removedNames()); diff != "" {
				t.Errorf("skills removed through the mirror mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

type namedFetchMirror struct {
	recordingMirror

	mu      sync.Mutex
	fetched []string
}

func (m *namedFetchMirror) Fetch(ctx context.Context, name string) error {
	m.mu.Lock()
	m.fetched = append(m.fetched, name)
	m.mu.Unlock()
	return m.recordingMirror.Fetch(ctx, name)
}

func (m *namedFetchMirror) fetchedNames() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := append([]string{}, m.fetched...)
	slices.Sort(names)
	return slices.Compact(names)
}

func TestBootLoadWaitsForThePlatformsListAndFetchesOnlyWhatItNames(t *testing.T) {
	tests := []struct {
		name         string
		answer       string
		wait         time.Duration
		wantFetched  []string
		wantFetchAll int64
	}{
		{
			name:         "answer within the wait: only listed toolsets that did not fail are fetched",
			answer:       `{"toolsets":[{"name":"weather","uploadNumber":1},{"name":"broken","uploadNumber":2,"failed":true}],"skills":[],"goneTools":[]}`,
			wait:         hopReplyTimeout,
			wantFetched:  []string{"weather"},
			wantFetchAll: 0,
		},
		{
			name:         "no answer within the wait: everything in the bucket is fetched",
			wait:         50 * time.Millisecond,
			wantFetched:  []string{},
			wantFetchAll: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			saved := platformStateStartWait
			platformStateStartWait = tc.wait
			t.Cleanup(func() { platformStateStartWait = saved })
			brk := newFlakyBroker(t)
			asks := hopTap(t, brk, "ask-tap", "test-ns/sam/v1/lifecycle/str/state_request")
			w := newTestWorker(t, &testServices{brk: brk}, writeAlphaBetaManifest(t))
			w.cfg.ToolsetsDir = t.TempDir()
			if err := w.Init(t.Context(), nil); err != nil {
				t.Fatalf("Init: %v", err)
			}
			mirror := &namedFetchMirror{}
			w.packageStore = mirror
			if tc.answer != "" {
				go func() {
					ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), hopReplyTimeout)
					defer cancel()
					if msg, err := brk.Receive(ctx, asks); err == nil && msg != nil {
						msg.Ack()
						_ = brk.Publish(ctx, "test-ns/sam/v1/sync/state", &broker.Message{Payload: withRequestID(t, tc.answer, askIDOf(t, msg))})
					}
				}()
			}

			if err := w.Start(t.Context()); err != nil {
				t.Fatalf("Start: %v", err)
			}
			t.Cleanup(func() { _ = w.Stop(context.Background()) })

			if diff := cmp.Diff(tc.wantFetched, mirror.fetchedNames()); diff != "" {
				t.Errorf("toolsets fetched by name at start mismatch (-want +got):\n%s", diff)
			}
			if got := mirror.fetchAll.Load(); got != tc.wantFetchAll {
				t.Errorf("whole-bucket fetches at start = %d, want %d", got, tc.wantFetchAll)
			}
		})
	}
}

func withRequestID(t *testing.T, state, requestID string) []byte {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(state), &fields); err != nil {
		t.Fatalf("state %s: %v", state, err)
	}
	fields["requestId"] = requestID
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	return out
}

func answerLatestAsk(t *testing.T, w *Worker, state string) []byte {
	t.Helper()
	return withRequestID(t, state, w.platform.newAsk())
}

func answerWhileTheWorkerAsks(t *testing.T, w *Worker, state string) {
	t.Helper()
	for !w.platform.isKnown() {
		w.handlePlatformState(answerLatestAsk(t, w, state))
	}
}

func askIDOf(t *testing.T, ask *broker.Message) string {
	t.Helper()
	var req a2a.STRStateRequest
	if err := json.Unmarshal(ask.Payload, &req); err != nil {
		t.Fatalf("ask payload %s: %v", ask.Payload, err)
	}
	return req.RequestID
}

func answerAsksUntilKnown(t *testing.T, w *Worker, brk broker.Broker, asks broker.Queue, state string) {
	t.Helper()
	deadline := time.Now().Add(hopReplyTimeout)
	for !w.platform.isKnown() {
		if time.Now().After(deadline) {
			t.Fatal("the STR did not take the platform's list from the sync topic")
		}
		ctx, cancel := context.WithTimeout(t.Context(), platformStateAskRetry)
		ask, err := brk.Receive(ctx, asks)
		cancel()
		if err != nil || ask == nil {
			continue
		}
		ask.Ack()
		if err := brk.PublishGuaranteed(t.Context(), "test-ns/sam/v1/sync/state", &broker.Message{Payload: withRequestID(t, state, askIDOf(t, ask))}); err != nil {
			t.Fatalf("publish state: %v", err)
		}
	}
}

func TestSTRAppliesOnlyTheAnswerToItsLatestAsk(t *testing.T) {
	t.Parallel()
	const weatherListed = `{"toolsets":[{"name":"weather","uploadNumber":3}],"skills":[],"goneTools":[]}`
	tests := []struct {
		name       string
		answers    string
		wantListed bool
		wantAsks   int
	}{
		{
			name:       "answer to the latest ask is applied",
			answers:    "latest ask",
			wantListed: true,
			wantAsks:   0,
		},
		{
			name:       "answer to an earlier ask is ignored",
			answers:    "earlier ask",
			wantListed: false,
			wantAsks:   0,
		},
		{
			name:       "list pushed without an ask is not applied and makes the STR ask",
			answers:    "no ask",
			wantListed: false,
			wantAsks:   1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestWorker(t, brk)
			asks := hopTap(t, brk, "ask-tap", "test-ns/sam/v1/lifecycle/str/state_request")

			requestID := ""
			switch tc.answers {
			case "latest ask":
				requestID = w.platform.newAsk()
			case "earlier ask":
				requestID = w.platform.newAsk()
				w.platform.newAsk()
			}

			w.handlePlatformState(withRequestID(t, weatherListed, requestID))

			if _, listed, _ := w.platform.toolset("weather"); listed != tc.wantListed {
				t.Errorf("weather listed after the state message = %t, want %t", listed, tc.wantListed)
			}
			if got := len(hopDrain(t, brk, asks, hopQuietPeriod)); got != tc.wantAsks {
				t.Errorf("asks sent after the state message = %d, want %d", got, tc.wantAsks)
			}
		})
	}
}

func TestDeleteNotificationMakesTheSTRAskForAFreshList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		skill  bool
		reason string
	}{
		{name: "toolset deleted", reason: "tool.deleted"},
		{name: "skill deleted", skill: true, reason: "skill.deleted"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestSyncWorker(t, brk)
			w.skillStore = &recordingMirror{}
			asks := hopTap(t, brk, "ask-tap", "test-ns/sam/v1/lifecycle/str/state_request")
			payload := syncNotifyPayload{Reason: tc.reason, Name: "weather"}

			if tc.skill {
				w.handleSkillSyncEvent(t.Context(), "test-ns/sam/v1/sync/skills", payload)
			} else {
				w.handleToolSyncEvent(t.Context(), "test-ns/sam/v1/sync/tools", payload)
			}

			if got := len(hopDrain(t, brk, asks, hopQuietPeriod)); got != 1 {
				t.Errorf("asks after a %s notification = %d, want 1", tc.reason, got)
			}
		})
	}
}

func TestSubscriptionsOfABundleThePlatformDoesNotListAreRemovedOnTheAnswersGoneNames(t *testing.T) {
	t.Parallel()
	const bothGone = `{"toolsets":[{"name":"kept","uploadNumber":1}],"skills":[],"goneTools":["ghost__ping","charts__ping"]}`
	tests := []struct {
		name      string
		state     string
		loaded    []string
		wantBound map[string]bool
	}{
		{
			name:      "toolset and skill the platform no longer lists lose the subscriptions it names gone",
			state:     bothGone,
			wantBound: map[string]bool{"ghost__ping": false, "charts__ping": false, "kept__tool": true},
		},
		{
			name:      "a bundle the platform does not list keeps subscriptions it does not name gone",
			state:     `{"toolsets":[{"name":"kept","uploadNumber":1}],"skills":[],"goneTools":["ghost__ping"]}`,
			wantBound: map[string]bool{"ghost__ping": false, "charts__ping": true, "kept__tool": true},
		},
		{
			name:      "nothing is removed before the platform has answered",
			state:     "",
			wantBound: map[string]bool{"ghost__ping": true, "charts__ping": true, "kept__tool": true},
		},
		{
			name:      "a gone tool this STR still has loaded keeps its subscription",
			state:     bothGone,
			loaded:    []string{"ghost__ping"},
			wantBound: map[string]bool{"ghost__ping": true, "charts__ping": false, "kept__tool": true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			brk := newFlakyBroker(t)
			w := stateTestSyncWorker(t, brk)
			toolsDir := t.TempDir()
			stateTestPackageDir(t, toolsDir, "ghost")
			stateTestPackageDir(t, toolsDir, "kept")
			w.packageProcessor = NewPackageProcessor(toolsDir, discardLogger())
			w.skillStore = &recordingMirror{}
			w.cfg.SkillsDir = t.TempDir()
			stateTestHold(t, w, brk, "ghost__ping", "charts__ping", "kept__tool")
			if tc.state != "" {
				w.handlePlatformState(answerLatestAsk(t, w, tc.state))
			}

			w.pruneUnlistedPackages(t.Context(), reconcileReasonPush)
			w.pruneUnlistedSkills(t.Context(), reconcileReasonPush)
			for _, tool := range tc.loaded {
				w.manifest.Register(tool, &ManifestEntry{ToolName: tool})
			}
			w.releaseGoneTools()

			if diff := cmp.Diff(tc.wantBound, stateTestBound(w, brk, "ghost__ping", "charts__ping", "kept__tool")); diff != "" {
				t.Errorf("subscriptions after the platform's answer mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDeleteNotificationReleasesNothingUntilTheAnswerNamesTheBundlesToolsGone(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestSyncWorker(t, brk)
	w.skillStore = &recordingMirror{}
	w.cfg.SkillsDir = t.TempDir()
	stateTestHold(t, w, brk, "weather__radar", "charts__render", "other__tool")
	w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[{"name":"weather","uploadNumber":1},{"name":"other","uploadNumber":1}],"skills":[{"name":"charts","uploadNumber":1}],"goneTools":[]}`))

	w.handleToolSyncEvent(t.Context(), "test-ns/sam/v1/sync/tools", syncNotifyPayload{Reason: "tool.deleted", Name: "weather"})
	w.handleSkillSyncEvent(t.Context(), "test-ns/sam/v1/sync/skills", syncNotifyPayload{Reason: "skill.deleted", Name: "charts"})
	w.releaseGoneTools()
	afterNotices := stateTestBound(w, brk, "weather__radar", "charts__render", "other__tool")

	w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[{"name":"other","uploadNumber":1}],"skills":[],"goneTools":["weather__radar","charts__render"]}`))
	w.releaseGoneTools()
	afterAnswer := stateTestBound(w, brk, "weather__radar", "charts__render", "other__tool")

	want := map[string]map[string]bool{
		"after the delete notices": {"weather__radar": true, "charts__render": true, "other__tool": true},
		"after the answer":         {"weather__radar": false, "charts__render": false, "other__tool": true},
	}
	got := map[string]map[string]bool{"after the delete notices": afterNotices, "after the answer": afterAnswer}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("subscriptions around a delete mismatch (-want +got):\n%s", diff)
	}
}

func TestAnnouncementNamesItsOwnerAndWhetherItsVersionIsComplete(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestWorker(t, brk)
	toolsDir := t.TempDir()
	w.packageProcessor = NewPackageProcessor(toolsDir, discardLogger())
	loadTestUpload(t, filepath.Join(toolsDir, "full"), loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript, "tool_gone": loadTestScript}))
	loadTestUpload(t, filepath.Join(toolsDir, "part"), loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript}))
	loadTestScan(t, w.packageProcessor)

	type owner struct {
		Kind     string
		Bundle   string
		Hashed   bool
		Complete bool
	}
	ownerOf := func(entry *ManifestEntry) owner {
		params := w.toolInitParams(entry, nil)
		return owner{Kind: params.Kind, Bundle: params.Bundle, Hashed: params.ContentHash != "", Complete: params.PackageComplete}
	}
	got := map[string]owner{
		"tool of a complete toolset": ownerOf(&ManifestEntry{ToolName: "full__tool_one"}),
		"tool of a partial toolset":  ownerOf(&ManifestEntry{ToolName: "part__tool_one"}),
		"skill tool":                 ownerOf(&ManifestEntry{ToolName: "render", ownerSkill: "charts"}),
		"built-in tool":              ownerOf(&ManifestEntry{ToolName: "web_search"}),
	}
	want := map[string]owner{
		"tool of a complete toolset": {Kind: remotetool.BundleKindToolset, Bundle: "full", Hashed: true, Complete: true},
		"tool of a partial toolset":  {Kind: remotetool.BundleKindToolset, Bundle: "part", Hashed: true, Complete: false},
		"skill tool":                 {Kind: remotetool.BundleKindSkill, Bundle: "charts"},
		"built-in tool":              {},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("announcement owner fields mismatch (-want +got):\n%s", diff)
	}
}

func TestPushesLeaveDownloadsAndRemovalsToTheReconcileLoop(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestSyncWorker(t, brk)
	mirror := w.packageStore.(*recordingMirror)
	toolsDir := t.TempDir()
	stateTestPackageDir(t, toolsDir, "weather")
	w.packageProcessor = NewPackageProcessor(toolsDir, discardLogger())

	w.handleToolSyncEvent(t.Context(), "test-ns/sam/v1/sync/tools", syncNotifyPayload{Reason: "tool.uploaded", Name: "radar"})
	w.handleToolSyncEvent(t.Context(), "test-ns/sam/v1/sync/tools", syncNotifyPayload{Reason: "tool.deleted", Name: "weather"})
	_, statErr := os.Stat(filepath.Join(toolsDir, "weather"))
	afterPushes := map[string]any{"fetches": mirror.fetches.Load(), "removed": mirror.removedNames(), "weather folder kept": statErr == nil}

	w.runReconcile(t.Context(), reconcileReasonPush)
	_, statErr = os.Stat(filepath.Join(toolsDir, "weather"))
	afterReconcile := map[string]any{"fetches": mirror.fetches.Load(), "removed": mirror.removedNames(), "weather folder kept": statErr == nil}

	want := map[string]map[string]any{
		"after the pushes":         {"fetches": int64(0), "removed": []string(nil), "weather folder kept": true},
		"after the reconcile loop": {"fetches": int64(1), "removed": []string{"weather"}, "weather folder kept": false},
	}
	got := map[string]map[string]any{"after the pushes": afterPushes, "after the reconcile loop": afterReconcile}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("folder work around pushes mismatch (-want +got):\n%s", diff)
	}
}

func TestAZipThatIsNotTheListedUploadCountsNoTryAndSendsNoReport(t *testing.T) {
	t.Parallel()
	zip := loadTestArchive(t, loadTestVersionOne)
	otherUpload := bundleVersion{uploadNumber: 2, contentHash: strings.Repeat("e", 64)}
	t.Run("toolset", func(t *testing.T) {
		t.Parallel()
		toolsDir := t.TempDir()
		var reports []recordedLoadFailure
		p := NewPackageProcessor(toolsDir, captureLogger(new(bytes.Buffer)))
		p.SetLoadFailedHook(loadFailureRecorder(&reports))
		p.SetListing(func(string) (int, string, bool, bool) {
			return otherUpload.uploadNumber, otherUpload.contentHash, true, true
		})
		clock := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
		p.now = func() time.Time { return clock }
		loadTestUpload(t, filepath.Join(toolsDir, "pkg"), zip)
		for range 2 * packageLoadAttempts {
			loadTestScan(t, p)
			clock = clock.Add(packageLoadRetryDelay)
		}
		if len(reports) != 0 || p.loadedArchiveHash("pkg") != "" {
			t.Errorf("after %d scans of a zip that is not the listed upload: reports %d, loaded %q, want none and nothing loaded", 2*packageLoadAttempts, len(reports), p.loadedArchiveHash("pkg"))
		}
		if _, due := p.RetryDue(); due {
			t.Error("a retry is due for a zip that is not the listed upload, want none")
		}
	})
	t.Run("skill", func(t *testing.T) {
		t.Parallel()
		skillsDir := t.TempDir()
		archive, _ := skillArchive(t, "charts", "Draw charts.", nil)
		skillTestUpload(t, skillsDir, "charts", archive)
		var reports []string
		p := NewSkillProcessor(skillsDir, discardLogger())
		p.SetListedVersion(func(string) bundleVersion { return otherUpload })
		p.SetLoadFailedHook(func(skill string, _ bundleVersion, _ string) { reports = append(reports, skill) })
		clock := time.Date(2026, 11, 27, 10, 0, 0, 0, time.UTC)
		p.now = func() time.Time { return clock }
		for range 2 * packageLoadAttempts {
			if _, err := p.ProcessAll(); err != nil {
				t.Fatalf("ProcessAll: %v", err)
			}
			clock = clock.Add(packageLoadRetryDelay)
		}
		if len(reports) != 0 || isExtractedSkillDir(filepath.Join(skillsDir, "charts")) {
			t.Errorf("after %d scans of a skill zip that is not the listed upload: reports %v, unpacked %t, want none and not unpacked", 2*packageLoadAttempts, reports, isExtractedSkillDir(filepath.Join(skillsDir, "charts")))
		}
	})
}

type unsubscribeCountingBroker struct {
	*flakyBroker
	mu     sync.Mutex
	counts map[string]int
}

func (b *unsubscribeCountingBroker) Unsubscribe(q broker.Queue, topic string) error {
	b.mu.Lock()
	b.counts[topic]++
	b.mu.Unlock()
	return b.flakyBroker.Unsubscribe(q, topic)
}

func (b *unsubscribeCountingBroker) unsubscribes(topic string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.counts[topic]
}

func TestGoneNameIsUnsubscribedOnceAndAgainOnlyAfterItIsHeldAgain(t *testing.T) {
	t.Parallel()
	brk := &unsubscribeCountingBroker{flakyBroker: newFlakyBroker(t), counts: map[string]int{}}
	w := stateTestWorker(t, brk)
	stateTestHold(t, w, brk, "weather__radar")
	w.handlePlatformState(answerLatestAsk(t, w, `{"toolsets":[],"skills":[],"goneTools":["weather__radar"]}`))
	topic := stateTestInvokePrefix + "weather__radar"

	for range 3 {
		w.releaseGoneTools()
	}
	if got := brk.unsubscribes(topic); got != 1 {
		t.Errorf("unsubscribes of a gone name after three checks = %d, want 1", got)
	}

	stateTestHold(t, w, brk, "weather__radar")
	for range 3 {
		w.releaseGoneTools()
	}
	if got := brk.unsubscribes(topic); got != 2 {
		t.Errorf("unsubscribes of a gone name held again, after three more checks = %d, want 2", got)
	}
}

func TestToolsetWhoseNameHoldsTheSeparatorIsNamedWholeInAnnouncementsAndReports(t *testing.T) {
	t.Parallel()
	brk := newFlakyBroker(t)
	w := stateTestWorker(t, brk)
	toolsDir := t.TempDir()
	w.packageProcessor = NewPackageProcessor(toolsDir, discardLogger())
	loadTestUpload(t, filepath.Join(toolsDir, "a__b"), loadTestArchive(t, map[string]string{"manifest.yaml": loadTestManifestBoth, "tool_one": loadTestScript, "tool_gone": loadTestScript}))
	loadTestScan(t, w.packageProcessor)
	failed := hopTap(t, brk, "failed-tap", "test-ns/a2a/v1/sam_remote_tool/failed/>")
	entry := &ManifestEntry{ToolName: "a__b__tool_one", Parameters: map[string]any{"type": "object"}}

	params := w.toolInitParams(entry, w.groupPackageToolNames([]ManifestEntry{*entry}))
	w.reportUnservable(entry, "binary missing")

	type announced struct {
		Bundle    string
		Hashed    bool
		ToolNames []string
	}
	if diff := cmp.Diff(announced{Bundle: "a__b", Hashed: true, ToolNames: []string{"tool_one"}}, announced{Bundle: params.Bundle, Hashed: params.ContentHash != "", ToolNames: params.PackageToolNames}); diff != "" {
		t.Errorf("announcement of a__b__tool_one mismatch (-want +got):\n%s", diff)
	}
	reports := hopReceive(t, brk, failed, 1)
	if len(reports) != 1 {
		t.Fatalf("failed reports for a__b__tool_one = %d, want 1", len(reports))
	}
	var got struct {
		Params remotetool.FailedDiscoveryParams `json:"params"`
	}
	if err := json.Unmarshal(reports[0].Payload, &got); err != nil {
		t.Fatalf("unmarshal failed report %s: %v", reports[0].Payload, err)
	}
	if got.Params.Bundle != "a__b" {
		t.Errorf("failed report for a__b__tool_one names bundle %q, want %q", got.Params.Bundle, "a__b")
	}
}
