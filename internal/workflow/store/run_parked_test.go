// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

func TestRunRepo_ParkedRunsListsThisWorkflowsParkedRunsInExecutionOrderBetweenTheBounds(t *testing.T) {
	db := openTestDB(t)
	runs := NewRunRepo(db)
	soon := wakeNow + 1

	parked := []string{
		parkedWithWake(t, runs, "wf", nil),
		parkedWithWake(t, runs, "wf", &soon),
		parkedWithWake(t, runs, "wf", nil),
	}
	slices.Sort(parked)
	parkedWithWake(t, runs, "other-wf", nil)
	held := idgen.New()
	if _, err := runs.WriteStep(t.Context(), held, Holder{Key: HeldByRequest}, RunState{
		TaskID: "task-" + held, WorkflowName: "wf", StateSnapshot: testState, ExecContext: testContext,
	}); err != nil {
		t.Fatalf("WriteStep: %v", err)
	}
	ended := parkedWithWake(t, runs, "wf", nil)
	run, took, err := runs.TakeOverParked(t.Context(), "wf", ended, "ender")
	if err != nil || !took {
		t.Fatalf("TakeOverParked: took=%v err=%v", took, err)
	}
	if err = runs.End(t.Context(), ended, Holder{Key: "ender", Epoch: run.HolderEpoch}); err != nil {
		t.Fatalf("End: %v", err)
	}
	before := idgen.New()
	parkedLater := parkedWithWake(t, runs, "wf", nil)

	all, err := runs.ParkedRuns(t.Context(), "wf", "", before, 10)
	if err != nil {
		t.Fatalf("ParkedRuns: %v", err)
	}
	if diff := cmp.Diff(parked, all); diff != "" {
		t.Errorf("ParkedRuns(wf) mismatch (-want +got):\n%s", diff)
	}
	if slices.Contains(all, parkedLater) {
		t.Errorf("ParkedRuns listed run %s, which was created after the upper bound", parkedLater)
	}

	first, err := runs.ParkedRuns(t.Context(), "wf", "", before, 2)
	if err != nil {
		t.Fatalf("ParkedRuns first page: %v", err)
	}
	rest, err := runs.ParkedRuns(t.Context(), "wf", first[len(first)-1], before, 2)
	if err != nil {
		t.Fatalf("ParkedRuns next page: %v", err)
	}
	if diff := cmp.Diff(parked, append(first, rest...)); diff != "" {
		t.Errorf("paged ParkedRuns(wf) mismatch (-want +got):\n%s", diff)
	}
}

func TestRunRepo_ParkedByIsTrueOnlyWhileTheRunIsParkedAsItsHolderLeftIt(t *testing.T) {
	db := openTestDB(t)
	runs := NewRunRepo(db)
	parker := Holder{Key: HeldByRequest}

	parked := parkedWithWake(t, runs, "wf", nil)
	takenOver := parkedWithWake(t, runs, "wf", nil)
	if _, took, err := runs.TakeOverParked(t.Context(), "wf", takenOver, "waker"); err != nil || !took {
		t.Fatalf("TakeOverParked: took=%v err=%v", took, err)
	}
	ended := parkedWithWake(t, runs, "wf", nil)
	if err := endRun(t.Context(), db, ended, nowMillis()); err != nil {
		t.Fatalf("endRun: %v", err)
	}
	neverParked := idgen.New()
	if _, err := runs.WriteStep(t.Context(), neverParked, parker, RunState{
		TaskID: "task-" + neverParked, WorkflowName: "wf", StateSnapshot: testState, ExecContext: testContext,
	}); err != nil {
		t.Fatalf("WriteStep: %v", err)
	}

	for _, tc := range []struct {
		name        string
		executionID string
		holder      Holder
		want        bool
	}{
		{"parked by this holder", parked, parker, true},
		{"parked at another epoch", parked, Holder{Key: HeldByRequest, Epoch: 5}, false},
		{"taken over since", takenOver, parker, false},
		{"ended while parked at the same epoch", ended, parker, false},
		{"held by the same holder, never parked", neverParked, parker, false},
		{"no such run", idgen.New(), parker, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := runs.ParkedBy(t.Context(), tc.executionID, tc.holder)
			if err != nil {
				t.Fatalf("ParkedBy: %v", err)
			}
			if got != tc.want {
				t.Errorf("ParkedBy = %v, want %v", got, tc.want)
			}
		})
	}
}
