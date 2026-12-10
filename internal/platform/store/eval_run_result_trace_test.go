// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

const evalRunResultTraceIDSQLiteVersion = 137

func TestEvalRunResultTraceIDMigration_RoundTrip(t *testing.T) {
	t.Parallel()

	db, openErr := Open("sqlite:///"+filepath.Join(t.TempDir(), "eval_run_result_trace_id.db"), nil)
	if openErr != nil {
		t.Fatalf("open: %v", openErr)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := t.Context()

	assertColumn := func(want bool, when string) {
		t.Helper()
		if got := columnExists(t, db, "eval_run_results", "trace_id"); got != want {
			t.Errorf("%s: eval_run_results.trace_id present = %v, want %v", when, got, want)
		}
	}

	if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), evalRunResultTraceIDSQLiteVersion-1); err != nil {
		t.Fatalf("migrate up to %d: %v", evalRunResultTraceIDSQLiteVersion-1, err)
	}
	assertColumn(false, "before the migration")
	if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), evalRunResultTraceIDSQLiteVersion); err != nil {
		t.Fatalf("migrate up to %d: %v", evalRunResultTraceIDSQLiteVersion, err)
	}
	assertColumn(true, "after the migration")
	if err := dbutil.MigrateDownTo(ctx, db.migrateConfig(), evalRunResultTraceIDSQLiteVersion-1); err != nil {
		t.Fatalf("roll back: %v", err)
	}
	assertColumn(false, "after rollback")
	if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), evalRunResultTraceIDSQLiteVersion); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	assertColumn(true, "after re-apply")
}

func TestEvalRunResultRepo_TraceIDRoundTrips(t *testing.T) {
	db := TestDB(t)
	resRepo := NewEvalRunResultRepo(db)
	ctx := t.Context()

	dID := newTestDataset(ctx, t, NewEvalDatasetRepo(db), "Trace Dataset")
	ex := &EvalExample{DatasetID: dID, SequenceNumber: 1, Prompt: "p"}
	if err := NewEvalExampleRepo(db).Create(ctx, ex); err != nil {
		t.Fatalf("create example: %v", err)
	}
	exp := &EvalExperiment{Name: "Trace Exp", DatasetID: &dID, TargetAgent: "agent-a", Models: "[]", CreatedBy: "u", UpdatedBy: "u"}
	if err := NewEvalExperimentRepo(db).Create(ctx, exp, nil); err != nil {
		t.Fatalf("create experiment: %v", err)
	}
	run := &EvalRun{ExperimentID: exp.ID, Status: "completed", Model: "general", StartedBy: "u"}
	if err := NewEvalRunRepo(db).Create(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}

	sent, bulkSent := "trace-created", "trace-bulk"
	if err := resRepo.Create(ctx, &EvalRunResult{RunID: run.ID, ExampleID: ex.ID, TrialIndex: 0, TraceID: &sent}); err != nil {
		t.Fatalf("create result: %v", err)
	}
	if err := resRepo.BulkCreate(ctx, []*EvalRunResult{
		{RunID: run.ID, ExampleID: ex.ID, TrialIndex: 1, TraceID: &bulkSent},
		{RunID: run.ID, ExampleID: ex.ID, TrialIndex: 2},
	}); err != nil {
		t.Fatalf("bulk create: %v", err)
	}
	want := map[int]*string{0: &sent, 1: &bulkSent, 2: nil}

	check := func(read string, rows []*EvalRunResultWithScores) {
		t.Helper()
		if len(rows) != len(want) {
			t.Fatalf("%s: %d results, want %d", read, len(rows), len(want))
		}
		for _, r := range rows {
			got, w := r.TraceID, want[r.TrialIndex]
			if (got == nil) != (w == nil) || (got != nil && *got != *w) {
				t.Errorf("%s: trial %d trace = %v, want %v", read, r.TrialIndex, got, w)
			}
		}
	}

	listed, err := resRepo.ListByRun(ctx, run.ID)
	if err != nil {
		t.Fatalf("list by run: %v", err)
	}
	check("ListByRun", listed)
	page, _, err := resRepo.ListByRunPaginated(ctx, run.ID, 1, 10)
	if err != nil {
		t.Fatalf("list by run paginated: %v", err)
	}
	check("ListByRunPaginated", page)
}

func TestEvalRunResultRepo_ListTrialTracesTakesMoreRunsThanOneInClause(t *testing.T) {
	db := TestDB(t)
	resRepo := NewEvalRunResultRepo(db)
	ctx := t.Context()

	dID := newTestDataset(ctx, t, NewEvalDatasetRepo(db), "Many Runs Dataset")
	ex := &EvalExample{DatasetID: dID, SequenceNumber: 1, Prompt: "p"}
	if err := NewEvalExampleRepo(db).Create(ctx, ex); err != nil {
		t.Fatalf("create example: %v", err)
	}
	exp := &EvalExperiment{Name: "Many Runs Exp", DatasetID: &dID, TargetAgent: "agent-a", Models: "[]", CreatedBy: "u", UpdatedBy: "u"}
	if err := NewEvalExperimentRepo(db).Create(ctx, exp, nil); err != nil {
		t.Fatalf("create experiment: %v", err)
	}
	run := &EvalRun{ExperimentID: exp.ID, Status: "completed", Model: "general", StartedBy: "u"}
	if err := NewEvalRunRepo(db).Create(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}
	trace := "trace-past-the-cap"
	if err := resRepo.Create(ctx, &EvalRunResult{RunID: run.ID, ExampleID: ex.ID, TraceID: &trace}); err != nil {
		t.Fatalf("create result: %v", err)
	}

	runIDs := make([]string, 0, dbutil.InClauseCap+1)
	for i := range dbutil.InClauseCap {
		runIDs = append(runIDs, fmt.Sprintf("0190f5f3-0000-7000-8000-%012d", i))
	}
	runIDs = append(runIDs, run.ID)

	traces, err := resRepo.ListTrialTraces(ctx, runIDs)
	if err != nil {
		t.Fatalf("ListTrialTraces over %d runs: %v", len(runIDs), err)
	}
	if len(traces) != 1 || traces[0].RunID != run.ID || traces[0].TraceID == nil || *traces[0].TraceID != trace {
		t.Errorf("ListTrialTraces = %+v, want the one trial of run %s under %s", traces, run.ID, trace)
	}
}
