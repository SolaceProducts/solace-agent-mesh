// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const twoSTRToolset = "weather"

type twoSTRRow struct {
	version    bundleVersion
	loadFailed int
	good       bool
	bucketHash string
}

func (r twoSTRRow) copyPending() bool {
	return r.version.contentHash != "" && r.bucketHash != r.version.contentHash
}

type twoSTRReport struct {
	from    int
	version bundleVersion
}

type twoSTRNode struct {
	dir      string
	p        *PackageProcessor
	view     twoSTRRow
	viewSet  bool
	fetched  string
	blipping bool
}

type twoSTRWorld struct {
	t       *testing.T
	rng     *rand.Rand
	clock   time.Time
	row     twoSTRRow
	bucket  []byte
	staging map[string][]byte
	rowZip  []byte
	strs    [2]*twoSTRNode
	inbox   []twoSTRReport
	uploads int
	log     []string
	tool    string
}

func newTwoSTRWorld(t *testing.T, seed uint64) *twoSTRWorld {
	tool, err := os.ReadFile(getGoTestTool(t))
	if err != nil {
		t.Fatalf("read the test tool: %v", err)
	}
	w := &twoSTRWorld{t: t, rng: rand.New(rand.NewPCG(seed, seed)), clock: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC), staging: map[string][]byte{}, tool: string(tool)}
	for i := range w.strs {
		w.restart(i)
	}
	return w
}

func (w *twoSTRWorld) restart(i int) {
	node := &twoSTRNode{dir: w.t.TempDir()}
	node.p = NewPackageProcessor(node.dir, discardLogger())
	node.p.now = func() time.Time { return w.clock }
	node.p.SetListing(func(string) (int, string, bool, bool) {
		if !node.viewSet {
			return 0, "", true, false
		}
		return node.view.version.uploadNumber, node.view.version.contentHash, node.view.loadFailed != node.view.version.uploadNumber, true
	})
	node.p.SetFetchPending(func(string) bool { return node.blipping || (node.viewSet && node.view.copyPending()) })
	node.p.SetLoadFailedHook(func(_ string, version bundleVersion, _ string) {
		w.inbox = append(w.inbox, twoSTRReport{from: i, version: version})
	})
	w.strs[i] = node
	w.log = append(w.log, fmt.Sprintf("restart STR %d", i))
}

func twoSTRHash(zip []byte) string {
	sum := sha256.Sum256(zip)
	return hex.EncodeToString(sum[:])
}

func (w *twoSTRWorld) upload(zip []byte, good bool) {
	hash := twoSTRHash(zip)
	w.staging[hash] = zip
	switch w.rng.IntN(4) {
	case 0:
		w.log = append(w.log, "upload whose gateway died before the save")
		return
	case 1:
		w.save(zip, good)
		w.log = append(w.log, fmt.Sprintf("upload %d good=%t, gateway died before the copy", w.row.version.uploadNumber, good))
	default:
		w.save(zip, good)
		w.copyZip()
		w.log = append(w.log, fmt.Sprintf("upload %d good=%t", w.row.version.uploadNumber, good))
	}
}

func (w *twoSTRWorld) save(zip []byte, good bool) {
	w.row.version = bundleVersion{contentHash: twoSTRHash(zip), uploadNumber: w.row.version.uploadNumber + 1}
	w.row.good = good
	w.rowZip = zip
}

func (w *twoSTRWorld) copyZip() {
	if !w.row.copyPending() {
		return
	}
	w.bucket = w.staging[w.row.version.contentHash]
	w.row.bucketHash = w.row.version.contentHash
	delete(w.staging, w.row.bucketHash)
	w.log = append(w.log, fmt.Sprintf("copy of upload %d", w.row.version.uploadNumber))
}

func (w *twoSTRWorld) newZip(good bool) []byte {
	w.uploads++
	version := map[string]string{"go_test_tool": w.tool, "upload.txt": fmt.Sprint(w.uploads)}
	switch {
	case good:
		return loadTestArchive(w.t, version)
	case w.uploads%2 == 0:
		version["dep.whl"] = "a wheel fails setup"
		return loadTestArchive(w.t, version)
	default:
		return []byte(fmt.Sprintf("not a zip %d", w.uploads))
	}
}

func (w *twoSTRWorld) fetch(i int, blip bool) {
	node := w.strs[i]
	node.blipping = blip
	if blip || w.bucket == nil {
		w.log = append(w.log, fmt.Sprintf("STR %d download blip=%t", i, blip))
		return
	}
	if hash := twoSTRHash(w.bucket); hash != node.fetched {
		loadTestUpload(w.t, filepath.Join(node.dir, twoSTRToolset), w.bucket)
		node.fetched = hash
	}
	w.log = append(w.log, fmt.Sprintf("STR %d download", i))
}

func (w *twoSTRWorld) tellState(i int) {
	w.strs[i].view, w.strs[i].viewSet = w.row, true
	w.log = append(w.log, fmt.Sprintf("STR %d gets the list", i))
}

func (w *twoSTRWorld) scan(i int) {
	if _, _, err := w.strs[i].p.ProcessAll(w.t.Context()); err != nil {
		w.t.Fatalf("STR %d ProcessAll: %v", i, err)
	}
	w.log = append(w.log, fmt.Sprintf("STR %d scan", i))
}

func (w *twoSTRWorld) deliverReports(dropSome bool) {
	w.rng.Shuffle(len(w.inbox), func(a, b int) { w.inbox[a], w.inbox[b] = w.inbox[b], w.inbox[a] })
	kept := w.inbox[:0]
	for _, r := range w.inbox {
		switch {
		case dropSome && w.rng.IntN(4) == 0:
			w.log = append(w.log, fmt.Sprintf("report from STR %d lost", r.from))
		case dropSome && w.rng.IntN(3) == 0:
			kept = append(kept, r)
		default:
			w.judge(r)
		}
	}
	w.inbox = kept
}

func (w *twoSTRWorld) judge(r twoSTRReport) {
	current := w.row.version
	if r.version == current && w.row.loadFailed != current.uploadNumber {
		w.row.loadFailed = current.uploadNumber
		w.log = append(w.log, fmt.Sprintf("upload %d failed for every STR by STR %d", current.uploadNumber, r.from))
		return
	}
	w.log = append(w.log, fmt.Sprintf("report from STR %d about upload %d ignored", r.from, r.version.uploadNumber))
}

func (w *twoSTRWorld) step() {
	ops := []func(){
		func() { w.upload(w.newZip(true), true) },
		func() { w.upload(w.newZip(false), false) },
		func() {
			if w.rowZip != nil {
				w.upload(bytes.Clone(w.rowZip), w.row.good)
			}
		},
		func() {
			i := w.rng.IntN(2)
			w.restart(i)
			w.tellState(i)
		},
		func() { w.tellState(w.rng.IntN(2)) },
		func() { w.tellState(w.rng.IntN(2)) },
		func() { w.deliverReports(true) },
		func() { w.deliverReports(true) },
		w.strCheck,
		w.strCheck,
		w.strCheck,
		w.strCheck,
		w.copyZip,
	}
	ops[w.rng.IntN(len(ops))]()
}

func (w *twoSTRWorld) strCheck() {
	i := w.rng.IntN(2)
	w.clock = w.clock.Add(packageLoadRetryDelay)
	w.fetch(i, w.rng.IntN(3) == 0)
	w.scan(i)
}

func (w *twoSTRWorld) settle() {
	w.copyZip()
	for range packageLoadAttempts + 2 {
		for i := range w.strs {
			w.tellState(i)
			w.fetch(i, false)
			w.scan(i)
		}
		w.deliverReports(false)
		w.clock = w.clock.Add(packageLoadRetryDelay)
	}
}

func (w *twoSTRWorld) check(seed uint64) {
	w.t.Helper()
	if w.row.version.uploadNumber == 0 {
		return
	}
	failed := w.row.loadFailed == w.row.version.uploadNumber
	loadable := w.row.good && twoSTRHash(w.bucket) == w.row.version.contentHash
	loaded := [2]string{w.strs[0].p.loadedArchiveHash(twoSTRToolset), w.strs[1].p.loadedArchiveHash(twoSTRToolset)}
	switch {
	case loadable && failed:
		w.t.Fatalf("seed %d: good upload %d was failed for every STR\nsteps:\n%v", seed, w.row.version.uploadNumber, w.log)
	case loadable && (loaded[0] != w.row.version.contentHash || loaded[1] != w.row.version.contentHash):
		w.t.Fatalf("seed %d: STRs serve %v, want both on upload %d\nsteps:\n%v", seed, loaded, w.row.version.uploadNumber, w.log)
	case !loadable && !failed:
		w.t.Fatalf("seed %d: upload %d no STR can load is not failed\nsteps:\n%v", seed, w.row.version.uploadNumber, w.log)
	case !loadable && (loaded[0] != "" || loaded[1] != ""):
		w.t.Fatalf("seed %d: STRs still serve %v of failed upload %d\nsteps:\n%v", seed, loaded, w.row.version.uploadNumber, w.log)
	}
}

func TestTwoSTRsAgreeOnEveryUploadAfterRandomEvents(t *testing.T) {
	t.Parallel()
	base, runs := uint64(time.Now().UnixNano()), uint64(8)
	if replay, err := strconv.ParseUint(os.Getenv("TWO_STR_SEED"), 10, 64); err == nil {
		base, runs = replay, 1
	}
	if soak, err := strconv.ParseUint(os.Getenv("TWO_STR_RUNS"), 10, 64); err == nil && soak > 0 {
		runs = soak
	}
	t.Logf("first seed %d", base)
	for run := range runs {
		seed := base + run
		w := newTwoSTRWorld(t, seed)
		for range 6 {
			for range 25 {
				w.step()
			}
			w.settle()
			w.check(seed)
		}
	}
}
