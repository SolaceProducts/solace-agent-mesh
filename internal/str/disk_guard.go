// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultWorkDiskReserveMB   = 256
	defaultPerCallDiskBudgetMB = 32
	defaultPerCallDiskLimitMB  = 512

	diskGuardTick = 2 * time.Second

	maxDiskAdmitWait = time.Minute

	diskLowDegradedAfter = 30 * time.Second
)

var errDiskClaimNeverFits = errors.New("disk claim exceeds the work disk capacity above the reserve")

type diskCall struct {
	tool   string
	killed atomic.Bool

	claim    int64
	log      *slog.Logger
	dir      string
	pid      int
	used     int64
	prepared int64
}

type diskGuard struct {
	base    string
	reserve int64
	budget  int64
	limit   int64
	size    int64

	statfs  func(dir string) (diskFree, bool)
	measure func(base string, callDirs map[string]int64) diskUse
	kill    func(pid int) error
	now     func() time.Time
	logger  *slog.Logger
	metrics *strMetrics

	mu            sync.Mutex
	calls         map[*diskCall]struct{}
	released      int64
	free          int64
	freeKnown     bool
	capacity      int64
	capacityKnown bool
	lowSince      time.Time
	lowShown      bool
	relief        chan struct{}
}

func newDiskGuard(cfg SandboxConfig, logger *slog.Logger, m *strMetrics) *diskGuard {
	if logger == nil {
		logger = slog.Default()
	}
	return &diskGuard{
		base:    filepath.Clean(cfg.WorkBaseDir),
		reserve: int64(cfg.WorkDiskReserveMB) << 20,
		budget:  int64(cfg.PerCallDiskBudgetMB) << 20,
		limit:   int64(cfg.PerCallDiskLimitMB) << 20,
		size:    int64(cfg.WorkDiskSizeMB) << 20,
		statfs:  workDiskFree,
		measure: measureWorkDisk,
		kill:    killToolTree,
		now:     time.Now,
		logger:  logger,
		metrics: m,
		calls:   make(map[*diskCall]struct{}),
		relief:  make(chan struct{}),
	}
}

func (g *diskGuard) admit(ctx context.Context, tool string, preparedBytes int64) (*diskCall, error) {
	if g == nil {
		return nil, nil
	}
	claim := g.claimBytes(preparedBytes)
	start := g.now()
	for {
		g.mu.Lock()
		if g.neverFitsLocked(claim) {
			g.mu.Unlock()
			return nil, errDiskClaimNeverFits
		}
		if g.fitsLocked(claim) {
			c := &diskCall{tool: tool, claim: claim, log: g.logger}
			g.calls[c] = struct{}{}
			g.mu.Unlock()
			g.metrics.recordDiskAdmitWait(g.now().Sub(start))
			return c, nil
		}
		relief := g.relief
		g.mu.Unlock()
		select {
		case <-relief:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (g *diskGuard) fitsLocked(claim int64) bool {
	if !g.freeKnown {
		return true
	}
	available := g.free - g.reserve
	return available >= claim && available-claim >= g.outstandingLocked()
}

func (g *diskGuard) neverFitsLocked(claim int64) bool {
	return g.capacityKnown && claim > g.capacity-g.reserve
}

func (g *diskGuard) claimBytes(preparedBytes int64) int64 {
	return g.budget + min(max(preparedBytes, 0), math.MaxInt64-g.budget)
}

func (g *diskGuard) sampledFree() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.free
}

func (g *diskGuard) sampledCapacity() int64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.capacity
}

func (g *diskGuard) outstandingLocked() int64 {
	n := g.released
	for c := range g.calls {
		n += min(max(c.claim-c.used, 0), math.MaxInt64-n)
	}
	return n
}

func (g *diskGuard) attach(c *diskCall, dir string, log *slog.Logger) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c.dir = filepath.Clean(dir)
	if log != nil {
		c.log = log
	}
}

func (g *diskGuard) markPrepared(c *diskCall) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	dir := c.dir
	g.mu.Unlock()
	if dir == "" {
		return
	}
	sizes := map[string]int64{dir: 0}
	g.measure(dir, sizes)
	g.mu.Lock()
	defer g.mu.Unlock()
	c.prepared = sizes[dir]
	c.claim = max(c.claim, g.claimBytes(c.prepared))
}

func (g *diskGuard) watch(c *diskCall, pid int) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	c.pid = pid
}

func (g *diskGuard) unwatch(c *diskCall) {
	g.watch(c, 0)
}

func (g *diskGuard) release(c *diskCall) {
	if g == nil || c == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.calls, c)
	g.released += min(max(c.claim, c.used), math.MaxInt64-g.released)
}

func (g *diskGuard) wakeLocked() {
	close(g.relief)
	g.relief = make(chan struct{})
}

func (g *diskGuard) stopped(c *diskCall) bool {
	return g != nil && c != nil && c.killed.Load()
}

func (g *diskGuard) run(ctx context.Context, tick time.Duration) {
	g.step()
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			g.step()
		}
	}
}

type diskFree struct {
	bytes       int64
	total       int64
	inodes      int64
	inodesKnown bool
}

type diskUse struct {
	bytes   int64
	entries int64
}

type diskKill struct {
	call     *diskCall
	pid      int
	log      *slog.Logger
	used     int64
	prepared int64
}

func (g *diskGuard) step() {
	g.mu.Lock()
	dirs := make(map[string]int64, len(g.calls))
	for c := range g.calls {
		if c.dir != "" {
			dirs[c.dir] = 0
		}
	}
	releasedBeforeSample := g.released
	g.mu.Unlock()

	used := g.measure(g.base, dirs)
	st, stKnown := statWorkDisk(g.base, g.statfs)
	free, known := g.freeSpace(used.bytes, st.bytes, stKnown)
	capacity, capacityKnown := g.effectiveSize(st, stKnown)

	var over []diskKill
	g.mu.Lock()
	for c := range g.calls {
		size, measured := dirs[c.dir]
		if !measured {
			continue
		}
		c.used = size
		if size-c.prepared > g.limit && c.pid > 0 && !c.killed.Load() {
			over = append(over, diskKill{call: c, pid: c.pid, log: c.log, used: size, prepared: c.prepared})
		}
	}
	g.free, g.freeKnown = free, known
	g.capacity, g.capacityKnown = capacity, capacityKnown
	g.released -= releasedBeforeSample
	reserved := g.outstandingLocked()
	change := g.trackLowLocked()
	low := g.lowShown
	g.wakeLocked()
	g.mu.Unlock()

	g.logLowDiskChange(change, free)
	for _, k := range over {
		g.stopOverLimit(k)
	}
	g.metrics.recordDisk(free, known, used.bytes, reserved)
	g.metrics.recordDiskSize(capacity, capacityKnown)
	g.metrics.recordDiskLow(low)
	g.metrics.recordDiskInodes(st.inodes, stKnown && st.inodesKnown, used.entries)
}

func (g *diskGuard) stopOverLimit(k diskKill) {
	g.mu.Lock()
	if k.call.pid != k.pid || k.call.killed.Load() {
		g.mu.Unlock()
		return
	}
	err := g.kill(k.pid)
	if err == nil {
		k.call.killed.Store(true)
	}
	g.mu.Unlock()
	if err != nil {
		k.log.Warn("disk guard could not stop a tool call", "pid", k.pid, "error", err)
		return
	}
	k.log.Warn("disk guard stopped a tool call whose work dir grew past the per-call disk limit",
		"workDirMB", k.used>>20, "preparedMB", k.prepared>>20, "limitMB", g.limit>>20)
	g.metrics.recordDiskKill(k.call.tool)
}

func statWorkDisk(base string, statfs func(string) (diskFree, bool)) (diskFree, bool) {
	if st, ok := statfs(base); ok {
		return st, true
	}
	return statfs(filepath.Dir(base))
}

func (g *diskGuard) freeSpace(used, free int64, known bool) (int64, bool) {
	if g.size <= 0 {
		return free, known
	}
	sized := max(g.size-used, 0)
	if !known || sized < free {
		return sized, true
	}
	return free, true
}

type lowDiskChange int

const (
	lowDiskUnchanged lowDiskChange = iota
	lowDiskEntered
	lowDiskRecovered
)

func (g *diskGuard) trackLowLocked() lowDiskChange {
	switch {
	case !g.freeKnown || g.free >= g.reserve:
		g.lowSince = time.Time{}
	case g.lowSince.IsZero():
		g.lowSince = g.now()
	}
	return g.showLowLocked()
}

func (g *diskGuard) showLowLocked() lowDiskChange {
	switch {
	case !g.lowShown && !g.lowSince.IsZero():
		g.lowShown = true
		return lowDiskEntered
	case g.lowShown && (!g.freeKnown || g.free >= g.recoveredAbove()):
		g.lowShown = false
		return lowDiskRecovered
	}
	return lowDiskUnchanged
}

func (g *diskGuard) recoveredAbove() int64 {
	return g.reserve + min(g.budget, math.MaxInt64-g.reserve)
}

func (g *diskGuard) logLowDiskChange(change lowDiskChange, free int64) {
	switch change {
	case lowDiskEntered:
		g.logger.Warn("work disk free space fell below the reserve", "freeBytes", free, "reserveBytes", g.reserve)
	case lowDiskRecovered:
		g.logger.Info("work disk free space is back above the reserve", "freeBytes", free, "reserveBytes", g.reserve)
	}
}

func (g *diskGuard) effectiveSize(st diskFree, stKnown bool) (int64, bool) {
	if g.size > 0 {
		return g.size, true
	}
	return st.total, stKnown && st.total > 0
}

func (g *diskGuard) lowDiskErr() error {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.lowSince.IsZero() || g.now().Sub(g.lowSince) < diskLowDegradedAfter {
		return nil
	}
	return fmt.Errorf("work disk low since %s: %d MiB free, reserve %d MiB",
		g.lowSince.UTC().Format(time.RFC3339), g.free>>20, g.reserve>>20)
}

func measureWorkDisk(base string, callDirs map[string]int64) diskUse {
	var use diskUse
	root, err := filepath.EvalSymlinks(base)
	if err != nil {
		return use
	}
	seen := make(map[diskInode]struct{})
	callSeen := make(map[diskInode]struct{})
	var current, currentPrefix string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		use.entries++
		if current != "" && !strings.HasPrefix(path, currentPrefix) {
			current = ""
			clear(callSeen)
		}
		if d.IsDir() {
			logicalPath := path
			if root != base {
				logicalPath = filepath.Join(base, strings.TrimPrefix(path, root))
			}
			if _, ok := callDirs[logicalPath]; ok {
				current = logicalPath
				currentPrefix = path + string(filepath.Separator)
			}
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size, inode := allocatedDiskBytes(info)
		use.bytes += countDiskBytes(size, inode, seen)
		if current != "" {
			callDirs[current] += countDiskBytes(size, inode, callSeen)
		}
		return nil
	})
	return use
}

type diskInode struct {
	device uint64
	number uint64
}

func countDiskBytes(size int64, inode diskInode, seen map[diskInode]struct{}) int64 {
	if inode == (diskInode{}) {
		return size
	}
	if _, exists := seen[inode]; exists {
		return 0
	}
	seen[inode] = struct{}{}
	return size
}

func apparentDiskBytes(info fs.FileInfo) int64 {
	if info.Mode().IsRegular() {
		return info.Size()
	}
	return 0
}
