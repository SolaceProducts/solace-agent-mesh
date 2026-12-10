// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	memstore "github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const mib = int64(1) << 20

type fakeDisk struct {
	*diskGuard
	mu     sync.Mutex
	free   int64
	known  bool
	sizes  map[string]int64
	total  int64
	fsSize int64
	clock  time.Time
	killed []int
}

func newFakeDisk(t *testing.T) *fakeDisk {
	t.Helper()
	f := &fakeDisk{known: true, sizes: map[string]int64{}, clock: time.Unix(1_000_000, 0)}
	f.diskGuard = newDiskGuard(SandboxConfig{
		WorkBaseDir:         t.TempDir(),
		WorkDiskReserveMB:   100,
		PerCallDiskBudgetMB: 10,
		PerCallDiskLimitMB:  50,
	}, slog.Default(), nil)
	f.statfs = func(string) (diskFree, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return diskFree{bytes: f.free, total: f.fsSize}, f.known
	}
	f.measure = func(_ string, dirs map[string]int64) diskUse {
		f.mu.Lock()
		defer f.mu.Unlock()
		for d := range dirs {
			dirs[d] = f.sizes[d]
		}
		return diskUse{bytes: f.total}
	}
	f.kill = func(pid int) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.killed = append(f.killed, pid)
		return nil
	}
	f.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.clock
	}
	return f
}

func (f *fakeDisk) setFree(free int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.free = free
}

func (f *fakeDisk) setSize(dir string, size int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sizes[filepath.Clean(dir)] = size
}

func (f *fakeDisk) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fakeDisk) kills() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.killed...)
}

func admitWithin(t *testing.T, g *diskGuard, d time.Duration) (*diskCall, error) {
	t.Helper()
	return admitPreparedWithin(t, g, 0, d)
}

func admitPreparedWithin(t *testing.T, g *diskGuard, prepared int64, d time.Duration) (*diskCall, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	return g.admit(ctx, "tool", prepared)
}

func TestDiskGuard_AdmitsWhileFreeSpaceAboveTheReserveCoversTheClaims(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		known    bool
		free     int64
		running  int
		prepared int64
		want     bool
	}{
		{"free space not known yet", false, 0, 0, 0, true},
		{"exactly reserve plus one claim", true, 110 * mib, 0, 0, true},
		{"one byte short of reserve plus one claim", true, 110*mib - 1, 0, 0, false},
		{"room for a third claim", true, 130 * mib, 2, 0, true},
		{"no room for a third claim", true, 129 * mib, 2, 0, false},
		{"exactly reserve plus the budget and the known input", true, 130 * mib, 0, 20 * mib, true},
		{"one byte short of reserve plus the budget and the known input", true, 130*mib - 1, 0, 20 * mib, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newFakeDisk(t)
			g.known = tc.known
			g.setFree(tc.free)
			g.step()
			for range tc.running {
				g.calls[&diskCall{claim: g.budget}] = struct{}{}
			}
			call, err := admitPreparedWithin(t, g.diskGuard, tc.prepared, 20*time.Millisecond)
			if got := err == nil && call != nil; got != tc.want {
				t.Fatalf("admitted = %v (err %v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestDiskGuard_CountsOnlyTheUnwrittenPartOfARunningCallsClaim(t *testing.T) {
	t.Parallel()
	g := newFakeDisk(t)
	g.setFree(115 * mib)
	g.step()
	running, err := admitWithin(t, g.diskGuard, time.Second)
	if err != nil {
		t.Fatalf("first call: %v", err)
	}
	g.attach(running, filepath.Join(g.base, "str-1", "w-a"), nil)
	if _, err := admitWithin(t, g.diskGuard, 20*time.Millisecond); err == nil {
		t.Fatal("a second call was admitted while the first one's whole claim was outstanding")
	}

	g.setSize(running.dir, 8*mib)
	g.setFree(107 * mib)
	g.step()
	if _, err := admitWithin(t, g.diskGuard, 20*time.Millisecond); err == nil {
		t.Fatal("a second call was admitted although free space minus the unwritten claim is below the reserve")
	}
	g.setFree(113 * mib)
	g.step()
	if _, err := admitWithin(t, g.diskGuard, time.Second); err != nil {
		t.Fatalf("second call refused with 113 MiB free and 2 MiB of the first claim unwritten: %v", err)
	}
}

func TestDiskGuard_InputPlacedBeforeTheToolStartsLeavesTheWholeBudgetOutstanding(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		free int64
		want bool
	}{
		{"room for reserve and both budgets", 120 * mib, true},
		{"one byte short of reserve and both budgets", 120*mib - 1, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newFakeDisk(t)
			g.setFree(10_000 * mib)
			g.step()
			running, err := admitWithin(t, g.diskGuard, time.Second)
			if err != nil {
				t.Fatalf("first call: %v", err)
			}
			dir := filepath.Join(g.base, "str-1", "w-a")
			g.attach(running, dir, nil)
			g.setSize(dir, 40*mib)
			g.markPrepared(running)
			g.setFree(tc.free)
			g.step()
			call, err := admitWithin(t, g.diskGuard, 20*time.Millisecond)
			if got := err == nil && call != nil; got != tc.want {
				t.Fatalf("second call admitted = %v (err %v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestDiskGuard_AWaitingCallStartsAtTheFirstSampleAfterARunningCallEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeDisk(t)
		g.setFree(115 * mib)
		g.step()
		running, err := admitWithin(t, g.diskGuard, time.Second)
		if err != nil {
			t.Fatalf("admit first call: %v", err)
		}
		admitted := make(chan error, 1)
		go func() {
			_, err := admitWithin(t, g.diskGuard, 10*time.Second)
			admitted <- err
		}()
		synctest.Wait()
		g.release(running)
		synctest.Wait()
		select {
		case err := <-admitted:
			t.Fatalf("admit waiting call before the next sample = %v, want still waiting", err)
		default:
		}
		g.step()
		if err := <-admitted; err != nil {
			t.Fatalf("admit waiting call after release: %v", err)
		}
	})
}

func TestDiskGuard_RefusesAtOnceAClaimLargerThanTheDiskAboveTheReserve(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		fsSize   int64
		sizeMB   int64
		prepared int64
		wantErr  error
	}{
		{"filesystem exactly covers reserve and claim", 130 * mib, 0, 20 * mib, nil},
		{"filesystem one byte short of reserve and claim", 130*mib - 1, 0, 20 * mib, errDiskClaimNeverFits},
		{"configured size exactly covers reserve and budget", 0, 110, 0, nil},
		{"configured size short of reserve and budget", 0, 109, 0, errDiskClaimNeverFits},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				g := newFakeDisk(t)
				g.size = tc.sizeMB << 20
				g.fsSize = tc.fsSize
				g.setFree(10_000 * mib)
				g.step()
				start := time.Now()
				_, err := admitPreparedWithin(t, g.diskGuard, tc.prepared, time.Minute)
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("admit(prepared %d) = %v, want %v", tc.prepared, err, tc.wantErr)
				}
				if waited := time.Since(start); waited != 0 {
					t.Errorf("admit(prepared %d) waited %s, want no wait", tc.prepared, waited)
				}
			})
		})
	}
}

func TestDiskGuard_PreparedBytesStayReservedUntilTheNextSample(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeDisk(t)
		g.setFree(160 * mib)
		g.step()
		running, err := admitPreparedWithin(t, g.diskGuard, 40*mib, time.Second)
		if err != nil {
			t.Fatalf("admit first call: %v", err)
		}
		dir := filepath.Join(g.base, "w-a")
		g.attach(running, dir, nil)
		g.setSize(dir, 40*mib)
		g.setFree(120 * mib)
		g.markPrepared(running)
		if _, err := admitPreparedWithin(t, g.diskGuard, mib, time.Second); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("admit a second call before resampling = %v, want deadline exceeded", err)
		}
	})
}

func TestDiskGuard_StopsOnlyARunningCallPastThePerCallLimit(t *testing.T) {
	t.Parallel()
	g := newFakeDisk(t)
	metrics := &recordingMetrics{}
	g.metrics = newSTRMetrics(metrics)
	g.setFree(10_000 * mib)
	g.step()
	calls := map[string]struct {
		pid      int
		prepared int64
		size     int64
	}{
		"w-over":                {pid: 100, size: 51 * mib},
		"w-at-limit":            {pid: 200, size: 50 * mib},
		"w-not-started":         {pid: 0, size: 80 * mib},
		"w-input-grew-to-limit": {pid: 300, prepared: 40 * mib, size: 90 * mib},
		"w-input-grew-past":     {pid: 400, prepared: 40 * mib, size: 91 * mib},
	}
	byName := map[string]*diskCall{}
	for name, c := range calls {
		call, err := admitWithin(t, g.diskGuard, time.Second)
		if err != nil {
			t.Fatalf("admit %s: %v", name, err)
		}
		dir := filepath.Join(g.base, "str-1", name)
		g.attach(call, dir, nil)
		g.setSize(dir, c.prepared)
		g.markPrepared(call)
		g.watch(call, c.pid)
		g.setSize(dir, c.size)
		byName[name] = call
	}

	g.step()
	g.step()

	if diff := cmp.Diff([]int{100, 400}, slices.Sorted(slices.Values(g.kills()))); diff != "" {
		t.Fatalf("stopped pids (-want +got):\n%s", diff)
	}
	got := map[string]bool{}
	for name, c := range byName {
		got[name] = g.stopped(c)
	}
	want := map[string]bool{
		"w-over": true, "w-at-limit": false, "w-not-started": false,
		"w-input-grew-to-limit": false, "w-input-grew-past": true,
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("stopped calls (-want +got):\n%s", diff)
	}
	wantCounters := []recordedSample{
		{name: "str.disk_guard.kills", value: 1, labels: []string{"tool", "tool"}},
		{name: "str.disk_guard.kills", value: 1, labels: []string{"tool", "tool"}},
	}
	if diff := cmp.Diff(wantCounters, metrics.counters, cmp.AllowUnexported(recordedSample{})); diff != "" {
		t.Errorf("disk watchdog counters (-want +got):\n%s", diff)
	}
}

func TestDiskGuard_SizedWorkDiskTakesFreeSpaceFromTheConfiguredSize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		fsFree   int64
		fsKnown  bool
		total    int64
		wantFree int64
	}{
		{"filesystem has more room than the size", 10_000 * mib, true, 324 * mib, 700 * mib},
		{"filesystem has less room than the size", 500 * mib, true, 324 * mib, 500 * mib},
		{"filesystem not readable", 0, false, 324 * mib, 700 * mib},
		{"usage exceeds configured capacity", 10_000 * mib, true, 1025 * mib, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newFakeDisk(t)
			g.size = 1024 * mib
			g.total = tc.total
			g.known = tc.fsKnown
			g.setFree(tc.fsFree)
			g.step()
			if !g.freeKnown || g.diskGuard.free != tc.wantFree {
				t.Fatalf("free = %d MiB (known %v), want %d MiB", g.diskGuard.free>>20, g.freeKnown, tc.wantFree>>20)
			}
		})
	}
}

func TestDiskGuard_ReportsLowDiskOnlyAfterItStaysBelowTheReserve(t *testing.T) {
	t.Parallel()
	g := newFakeDisk(t)
	g.setFree(50 * mib)
	g.step()
	if err := g.lowDiskErr(); err != nil {
		t.Fatalf("low disk reported at once: %v", err)
	}
	g.advance(diskLowDegradedAfter)
	g.step()
	err := g.lowDiskErr()
	if err == nil || !strings.Contains(err.Error(), "50 MiB free, reserve 100 MiB") {
		t.Fatalf("lowDiskErr = %v, want the free space and the reserve", err)
	}
	g.setFree(100 * mib)
	g.step()
	if err := g.lowDiskErr(); err != nil {
		t.Fatalf("low disk still reported after free space came back: %v", err)
	}
}

func gaugesNamed(m *recordingMetrics, name string) []recordedSample {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(m.gauges), func(s recordedSample) bool { return s.name != name })
}

func TestDiskGuard_LogsAndGaugesOnlyLowDiskTransitions(t *testing.T) {
	t.Parallel()
	g := newFakeDisk(t)
	var logged bytes.Buffer
	g.logger = slog.New(slog.NewJSONHandler(&logged, nil))
	metrics := &recordingMetrics{}
	g.metrics = newSTRMetrics(metrics)
	for _, free := range []int64{200 * mib, 50 * mib, 40 * mib, 100 * mib, 50 * mib, 200 * mib} {
		g.setFree(free)
		g.step()
	}

	var got []map[string]any
	for _, r := range logRecords(t, &logged) {
		got = append(got, map[string]any{"level": r["level"], "msg": r["msg"], "freeBytes": r["freeBytes"], "reserveBytes": r["reserveBytes"]})
	}
	want := []map[string]any{
		{"level": "WARN", "msg": "work disk free space fell below the reserve", "freeBytes": float64(50 * mib), "reserveBytes": float64(100 * mib)},
		{"level": "INFO", "msg": "work disk free space is back above the reserve", "freeBytes": float64(200 * mib), "reserveBytes": float64(100 * mib)},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("low disk logs (-want +got):\n%s", diff)
	}
	wantLow := []recordedSample{
		{name: "str.disk_guard.low", value: 0},
		{name: "str.disk_guard.low", value: 1},
		{name: "str.disk_guard.low", value: 1},
		{name: "str.disk_guard.low", value: 1},
		{name: "str.disk_guard.low", value: 1},
		{name: "str.disk_guard.low", value: 0},
	}
	if diff := cmp.Diff(wantLow, gaugesNamed(metrics, "str.disk_guard.low"), cmp.AllowUnexported(recordedSample{})); diff != "" {
		t.Errorf("low disk gauge (-want +got):\n%s", diff)
	}
}

func TestDiskGuard_ReportsTheEffectiveWorkDiskSize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		configured int64
		fsSize     int64
		fsKnown    bool
		want       []recordedSample
	}{
		{"configured size wins over the filesystem", 1024 * mib, 10_000 * mib, true, []recordedSample{{name: "str.disk.size_bytes", value: float64(1024 * mib)}}},
		{"configured size without a readable filesystem", 1024 * mib, 0, false, []recordedSample{{name: "str.disk.size_bytes", value: float64(1024 * mib)}}},
		{"filesystem size when none is configured", 0, 5_000 * mib, true, []recordedSample{{name: "str.disk.size_bytes", value: float64(5_000 * mib)}}},
		{"nothing when neither is known", 0, 0, false, []recordedSample{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			g := newFakeDisk(t)
			metrics := &recordingMetrics{}
			g.metrics = newSTRMetrics(metrics)
			g.size = tc.configured
			g.fsSize = tc.fsSize
			g.known = tc.fsKnown
			g.setFree(10_000 * mib)
			g.step()
			if diff := cmp.Diff(tc.want, gaugesNamed(metrics, "str.disk.size_bytes"), cmp.AllowUnexported(recordedSample{})); diff != "" {
				t.Errorf("work disk size gauge (-want +got):\n%s", diff)
			}
		})
	}
}

func TestDiskGuard_RecordsHowLongEachAdmittedCallWaited(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newFakeDisk(t)
		metrics := &recordingMetrics{}
		g.metrics = newSTRMetrics(metrics)
		g.setFree(115 * mib)
		g.step()
		running, err := admitWithin(t, g.diskGuard, time.Second)
		if err != nil {
			t.Fatalf("admit first call: %v", err)
		}
		admitted := make(chan error, 1)
		go func() {
			_, err := admitWithin(t, g.diskGuard, 10*time.Second)
			admitted <- err
		}()
		synctest.Wait()
		g.advance(5 * time.Second)
		g.release(running)
		g.step()
		if err := <-admitted; err != nil {
			t.Fatalf("admit waiting call after release: %v", err)
		}
		want := []recordedSample{
			{name: "str.disk_guard.wait", value: 0},
			{name: "str.disk_guard.wait", value: 5},
		}
		if diff := cmp.Diff(want, metrics.histograms, cmp.AllowUnexported(recordedSample{})); diff != "" {
			t.Errorf("disk admission waits (-want +got):\n%s", diff)
		}
	})
}

func TestDiskGuard_OffGuardAdmitsAndTracksNothing(t *testing.T) {
	t.Parallel()
	var off *diskGuard
	call, err := off.admit(t.Context(), "tool", 0)
	if call != nil || err != nil {
		t.Fatalf("off guard admit = %v, %v; want nil, nil", call, err)
	}
	off.attach(call, "/x", nil)
	off.watch(call, 1)
	off.release(call)
	if off.stopped(call) || off.lowDiskErr() != nil {
		t.Fatal("an off guard must never stop a call or report low disk")
	}
}

func TestMeasureWorkDisk_AttributesFilesToTheirCallDir(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	files := map[string]int{
		"str-1/w-a/output/a.bin":   3000,
		"str-1/w-a/tmp/b.bin":      1000,
		"str-1/w-ab/c.bin":         500,
		"str-2/w-old/leftover.bin": 700,
	}
	for rel, size := range files {
		path := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatalf("os.MkdirAll(dir of %q): %v", rel, err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatalf("os.WriteFile(%q, %d bytes): %v", rel, size, err)
		}
	}
	dirs := map[string]int64{
		filepath.Join(base, "str-1", "w-a"):  0,
		filepath.Join(base, "str-1", "w-ab"): 0,
	}
	use := measureWorkDisk(base, dirs)
	want := map[string]int64{
		filepath.Join(base, "str-1", "w-a"):  testAllocatedBytes(t, base, "str-1/w-a", "str-1/w-a/output", "str-1/w-a/output/a.bin", "str-1/w-a/tmp", "str-1/w-a/tmp/b.bin"),
		filepath.Join(base, "str-1", "w-ab"): testAllocatedBytes(t, base, "str-1/w-ab", "str-1/w-ab/c.bin"),
	}
	wantUse := diskUse{
		bytes: want[filepath.Join(base, "str-1", "w-a")] + want[filepath.Join(base, "str-1", "w-ab")] +
			testAllocatedBytes(t, base, ".", "str-1", "str-2", "str-2/w-old", "str-2/w-old/leftover.bin"),
		entries: 12,
	}
	if use != wantUse {
		t.Fatalf("measureWorkDisk(%s) = %+v, want %+v", base, use, wantUse)
	}
	if diff := cmp.Diff(want, dirs); diff != "" {
		t.Fatalf("per-call sizes (-want +got):\n%s", diff)
	}
}

func testAllocatedBytes(t *testing.T, base string, paths ...string) int64 {
	t.Helper()
	var total int64
	for _, path := range paths {
		info, err := os.Lstat(filepath.Join(base, path))
		if err != nil {
			t.Fatalf("os.Lstat(%q): %v", path, err)
		}
		size, _ := allocatedDiskBytes(info)
		total += size
	}
	return total
}

func TestMeasureWorkDisk_CountsAllocatedBlocksOnceThroughSymlinkedBase(t *testing.T) {
	t.Parallel()
	if goruntime.GOOS != "darwin" && goruntime.GOOS != "linux" {
		t.Skip("allocated blocks are measured on Linux and macOS")
	}
	base := t.TempDir()
	link := filepath.Join(t.TempDir(), "work")
	if err := os.Symlink(base, link); err != nil {
		t.Fatalf("os.Symlink(%q, %q): %v", base, link, err)
	}
	data := filepath.Join(base, "small")
	if err := os.WriteFile(data, []byte{1}, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q): %v", data, err)
	}
	if err := os.Link(data, filepath.Join(base, "hardlink")); err != nil {
		t.Fatalf("os.Link(%q): %v", data, err)
	}
	sparse := filepath.Join(base, "sparse")
	if err := os.WriteFile(sparse, nil, 0o600); err != nil {
		t.Fatalf("os.WriteFile(%q): %v", sparse, err)
	}
	if err := os.Truncate(sparse, 8*mib); err != nil {
		t.Fatalf("os.Truncate(%q): %v", sparse, err)
	}
	dirs := map[string]int64{link: 0}
	use := measureWorkDisk(link, dirs)
	want := diskUse{bytes: testAllocatedBytes(t, base, ".", "small", "sparse"), entries: 4}
	if use != want || dirs[link] != want.bytes {
		t.Errorf("measureWorkDisk(%q) = %+v, call usage %d, want %+v and %d", link, use, dirs[link], want, want.bytes)
	}
	if use.bytes <= 2 || use.bytes >= 8*mib {
		t.Errorf("measureWorkDisk(%q) allocated %d bytes, want block usage above 2 B and below 8 MiB", link, use.bytes)
	}
}

func TestParseWorkerConfig_DiskGuard(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		guard   map[string]any
		want    SandboxConfig
		wantErr string
	}{
		{
			name:  "keys read",
			guard: map[string]any{"work_disk_reserve_mb": 64, "work_disk_size_mb": 2048, "per_call_disk_budget_mb": 16, "per_call_disk_limit_mb": 256, "disabled": true},
			want:  SandboxConfig{WorkDiskReserveMB: 64, WorkDiskSizeMB: 2048, PerCallDiskBudgetMB: 16, PerCallDiskLimitMB: 256, DiskGuardDisabled: true},
		},
		{
			name:  "no section leaves the defaults to setDefaults",
			guard: nil,
			want:  SandboxConfig{},
		},
		{
			name:    "negative value refused",
			guard:   map[string]any{"per_call_disk_limit_mb": -1},
			wantErr: "sandbox.disk_guard.per_call_disk_limit_mb must not be negative",
		},
		{
			name:    "size below default reserve and budget refused",
			guard:   map[string]any{"work_disk_size_mb": 287},
			wantErr: "sandbox.disk_guard.work_disk_size_mb must cover the reserve and one call budget",
		},
		{
			name:  "size equal to default reserve and budget accepted",
			guard: map[string]any{"work_disk_size_mb": 288},
			want:  SandboxConfig{WorkDiskSizeMB: 288},
		},
		{
			name:  "disabled guard allows undersized capacity",
			guard: map[string]any{"disabled": true, "work_disk_size_mb": 1},
			want:  SandboxConfig{DiskGuardDisabled: true, WorkDiskSizeMB: 1},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sandbox := map[string]any{"mode": "direct"}
			if tc.guard != nil {
				sandbox["disk_guard"] = tc.guard
			}
			wc, err := ParseWorkerConfig(config.FromMap(map[string]any{
				"namespace": "test-ns",
				"worker_id": "test-worker",
				"sandbox":   sandbox,
			}))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseWorkerConfig: %v", err)
			}
			got := SandboxConfig{
				WorkDiskReserveMB:   wc.Sandbox.WorkDiskReserveMB,
				WorkDiskSizeMB:      wc.Sandbox.WorkDiskSizeMB,
				PerCallDiskBudgetMB: wc.Sandbox.PerCallDiskBudgetMB,
				PerCallDiskLimitMB:  wc.Sandbox.PerCallDiskLimitMB,
				DiskGuardDisabled:   wc.Sandbox.DiskGuardDisabled,
			}
			if diff := cmp.Diff(tc.want, got, cmp.AllowUnexported(SandboxConfig{})); diff != "" {
				t.Fatalf("disk guard config (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSandboxConfig_DiskGuardDefaults(t *testing.T) {
	t.Parallel()
	c := SandboxConfig{}
	c.setDefaults()
	got := [3]int{c.WorkDiskReserveMB, c.PerCallDiskBudgetMB, c.PerCallDiskLimitMB}
	want := [3]int{defaultWorkDiskReserveMB, defaultPerCallDiskBudgetMB, defaultPerCallDiskLimitMB}
	if got != want || c.WorkDiskSizeMB != 0 {
		t.Fatalf("reserve/budget/limit = %v size = %d, want %v and 0", got, c.WorkDiskSizeMB, want)
	}
}

func TestNewSandboxRunner_DiskGuardActivation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode     string
		disabled bool
		want     bool
	}{
		{mode: "direct", want: true},
		{mode: "direct", disabled: true},
		{mode: "kubernetes-job"},
	} {
		r := NewSandboxRunner(SandboxConfig{Mode: tc.mode, DiskGuardDisabled: tc.disabled}, nil)
		if got := r.diskGuard != nil; got != tc.want {
			t.Errorf("NewSandboxRunner(mode=%q, disabled=%t) tracks disk = %t, want %t", tc.mode, tc.disabled, got, tc.want)
		}
	}
}

func TestWorkerHealth_ReportsSustainedLowDiskAsDegraded(t *testing.T) {
	t.Parallel()
	w := newInProcessWorker(t, newTestBroker(t))
	g := newFakeDisk(t)
	w.runner = &SandboxRunner{diskGuard: g.diskGuard}
	g.setFree(50 * mib)
	g.step()
	g.advance(30 * time.Second)
	if err := w.Health(); !errors.Is(err, runtime.ErrDegraded) {
		t.Errorf("Health() = %v after sustained low disk, want ErrDegraded", err)
	}
}

func TestExecute_FailsWithDiskExceededWhenTheWorkDiskStaysShort(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		fsSize      int64
		timeout     int
		wantAdvice  string
		otherAdvice string
	}{
		{"short for now", 0, 1, "Run fewer calls at the same time", "Use smaller input files"},
		{"never large enough", 105 * mib, 60, "Use smaller input files", "Run fewer calls at the same time"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := newComputeQueueRunnerWith(t, 2, 2)
			g := newFakeDisk(t)
			g.fsSize = tc.fsSize
			g.setFree(50 * mib)
			g.step()
			r.diskGuard = g.diskGuard
			metrics := &recordingMetrics{}
			r.metrics = newSTRMetrics(metrics)

			params := minimalParams()
			params.TimeoutSeconds = tc.timeout
			_, ierr := r.Execute(t.Context(), params, minimalEntry("/bin/true"), nil, func(string) {})
			if ierr == nil || ierr.Code != remotetool.ErrToolDiskExceeded || !strings.Contains(ierr.Message, "did not start") {
				t.Fatalf("Execute() err = %+v, want %s saying the call did not start", ierr, remotetool.ErrToolDiskExceeded)
			}
			if !strings.Contains(ierr.Message, tc.wantAdvice) || strings.Contains(ierr.Message, tc.otherAdvice) {
				t.Errorf("Execute() message = %q, want %q and not %q", ierr.Message, tc.wantAdvice, tc.otherAdvice)
			}
			if got := len(r.inflightSem); got != 0 {
				t.Fatalf("%d in-flight slots still held after the call gave up", got)
			}
			want := []recordedSample{{name: "str.disk_guard.refused", value: 1, labels: []string{"tool", "test_tool"}}}
			if diff := cmp.Diff(want, metrics.counters, cmp.AllowUnexported(recordedSample{})); diff != "" {
				t.Errorf("disk admission counters (-want +got):\n%s", diff)
			}
		})
	}
}

func TestExecute_ReservesTheRequestedArtifactVersionBeforePreload(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	synctest.Test(t, func(t *testing.T) {
		r := newComputeQueueRunner(t)
		g := newFakeDisk(t)
		g.setFree(111 * mib)
		g.step()
		r.diskGuard = g.diskGuard
		params := minimalParams()
		params.AppName, params.UserID, params.SessionID = "test-app", "user", "session"
		params.TimeoutSeconds = 1
		store := &artifact.ScopedService{Inner: memstore.New(), Scope: "namespace", Namespace: params.AppName}
		loc := store.Resolve(params.AppName, params.UserID, params.SessionID, "input.bin")
		version, err := store.Inner.Save(t.Context(), loc, make([]byte, 2*mib), "application/octet-stream")
		if err != nil {
			t.Fatalf("Save(first version): %v", err)
		}
		if _, err := store.Inner.Save(t.Context(), loc, []byte{1}, "application/octet-stream"); err != nil {
			t.Fatalf("Save(latest version): %v", err)
		}
		params.ArtifactReferences = map[string]remotetool.ArtifactReference{"input": {Filename: "input.bin", Version: version}}
		_, ierr := r.Execute(t.Context(), params, minimalEntry("/bin/true"), store, nil)
		if ierr == nil || ierr.Code != remotetool.ErrToolDiskExceeded {
			t.Errorf("Execute(2 MiB artifact version, 1 MiB left after reserve and budget) = %v, want TOOL_DISK_EXCEEDED", ierr)
		}
	})
}

func TestExecute_KeepsTheDiskBudgetWhilePreparedArtifactsWaitForCompute(t *testing.T) {
	t.Parallel()
	r := newComputeQueueRunner(t)
	g := r.diskGuard
	metrics := &recordingMetrics{}
	g.metrics = newSTRMetrics(metrics)
	g.statfs = func(string) (diskFree, bool) { return diskFree{bytes: 1024 * mib}, true }
	g.step()
	params := minimalParams()
	params.AppName, params.UserID, params.SessionID = "test-app", "user", "session"
	store := &artifact.ScopedService{Inner: memstore.New(), Scope: "namespace", Namespace: params.AppName}
	loc := store.Resolve(params.AppName, params.UserID, params.SessionID, "input.bin")
	version, err := store.Inner.Save(t.Context(), loc, make([]byte, 2*mib), "application/octet-stream")
	if err != nil {
		t.Fatalf("Save(artifact): %v", err)
	}
	if err := store.Inner.SaveMetadata(t.Context(), loc, version, &artifact.VersionMetadata{MIMEType: "application/octet-stream"}); err != nil {
		t.Fatalf("SaveMetadata(artifact without size): %v", err)
	}
	params.ArtifactReferences = map[string]remotetool.ArtifactReference{"input": {Filename: "input.bin", Version: version}}
	if err := r.compute.acquire(t.Context()); err != nil {
		t.Fatalf("acquire compute slot: %v", err)
	}
	defer r.compute.release()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = r.Execute(ctx, params, minimalEntry("/bin/true"), store, nil)
	}()
	defer func() {
		cancel()
		<-done
	}()
	waitForComputeWaiters(t, r, 1)
	g.step()
	reserved := slices.DeleteFunc(slices.Clone(metrics.gauges), func(sample recordedSample) bool {
		return sample.name != "str.disk.reserved_bytes"
	})
	want := []recordedSample{
		{name: "str.disk.reserved_bytes", value: 0},
		{name: "str.disk.reserved_bytes", value: float64(32 * mib)},
	}
	if diff := cmp.Diff(want, reserved, cmp.AllowUnexported(recordedSample{})); diff != "" {
		t.Errorf("reserved bytes while waiting for compute (-want +got):\n%s", diff)
	}
}

func TestExecute_DiskWatchdogMeasuresGrowthAbovePreparedInputs(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	dir := t.TempDir()
	script := writeScript(t, dir, "tool.sh", `echo '{"status":"started"}' > status.pipe
while [ ! -f proceed ]; do sleep 0.05; done
echo '{"result":{"text":"finished"}}' > result.json`)
	r := NewSandboxRunner(SandboxConfig{
		Mode:                "direct",
		WorkBaseDir:         t.TempDir(),
		WorkDiskReserveMB:   1,
		PerCallDiskBudgetMB: 1,
		PerCallDiskLimitMB:  1,
	}, slog.Default())
	params := minimalParams()
	params.PreloadedArtifacts = map[string]any{"input": map[string]any{
		"filename": "input.bin",
		"content":  base64.StdEncoding.EncodeToString(make([]byte, 2*mib)),
	}}
	params.Args["large_arg"] = strings.Repeat("a", 2*int(mib))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	ready := make(chan string, 1)
	done := make(chan struct{})
	var result *remotetool.InvokeResult
	var ierr *remotetool.InvokeError
	go func() {
		defer close(done)
		result, ierr = r.Execute(ctx, params, minimalEntry(script), nil, func(status string) { ready <- status })
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case status := <-ready:
		if status != "started" {
			t.Fatalf("Execute status = %q, want started", status)
		}
	case <-done:
		t.Fatalf("Execute finished before sampling disk: %v", ierr)
	case <-ctx.Done():
		t.Fatalf("waiting for Execute to start: %v", ctx.Err())
	}
	var workDir string
	waitFor(t, func() bool {
		r.diskGuard.mu.Lock()
		defer r.diskGuard.mu.Unlock()
		for call := range r.diskGuard.calls {
			if call.pid > 0 {
				workDir = call.dir
				return true
			}
		}
		return false
	}, "disk guard to watch the subprocess")
	r.diskGuard.step()
	if err := os.WriteFile(filepath.Join(workDir, "proceed"), nil, 0o600); err != nil {
		t.Fatalf("os.WriteFile(proceed): %v", err)
	}
	<-done
	if ierr != nil || result == nil || result.ToolResult["text"] != "finished" {
		t.Errorf("Execute with large prepared files = %v, %v, want finished", result, ierr)
	}
}

func TestExecute_DiskGuardStopsACallPastItsWorkDirLimit(t *testing.T) {
	t.Parallel()
	skipOnWindows(t)
	dir := t.TempDir()
	writer := writeScript(t, dir, "writer.sh", "head -c 3145728 /dev/zero > output/big.bin; sleep 20")

	r := NewSandboxRunner(SandboxConfig{
		Mode:                  "direct",
		WorkBaseDir:           t.TempDir(),
		DefaultTimeoutSeconds: 60,
		MaxInFlight:           2,
		WorkDiskReserveMB:     1,
		PerCallDiskBudgetMB:   1,
		PerCallDiskLimitMB:    1,
	}, slog.Default())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go r.diskGuard.run(ctx, 20*time.Millisecond)

	select {
	case ierr := <-startExecute(ctx, r, minimalParams(), writer):
		if ierr == nil || ierr.Code != remotetool.ErrToolDiskExceeded || !strings.Contains(ierr.Message, "per-call disk limit") {
			t.Fatalf("err = %+v, want %s for the per-call limit", ierr, remotetool.ErrToolDiskExceeded)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the disk guard did not stop a call whose work dir grew past its limit")
	}
}
