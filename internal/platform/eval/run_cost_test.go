// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"errors"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const callCost = 1_000

func ledgerCall(trace string, surface spend.Surface, priced bool) store.SpendLedgerEntry {
	e := store.SpendLedgerEntry{
		ID:                  idgen.New(),
		CompletedTime:       1_760_000_000_000,
		UserID:              new(idgen.New()),
		Surface:             string(surface),
		TraceID:             &trace,
		UncachedInputTokens: 10,
		OutputTokens:        5,
	}
	if priced {
		e.ModelConfigID = new(idgen.New())
		e.Cost = &spend.Cost{UncachedInput: 600, Output: 400}
	} else {
		e.ModelName = new("bare-model")
	}
	return e
}

type costedGroup struct {
	db        *store.DB
	groupID   string
	exampleID string
	runA      string
	runB      string
	trials    map[string]int
}

func newCostedGroup(t *testing.T) *costedGroup {
	t.Helper()
	db := store.TestDB(t)
	ctx := t.Context()
	ds := &store.EvalDataset{Name: "cost", CreatedBy: "u", UpdatedBy: "u"}
	if err := store.NewEvalDatasetRepo(db).Create(ctx, ds); err != nil {
		t.Fatalf("create dataset: %v", err)
	}
	ex := &store.EvalExample{DatasetID: ds.ID, SequenceNumber: 1, Prompt: "p"}
	if err := store.NewEvalExampleRepo(db).Create(ctx, ex); err != nil {
		t.Fatalf("create example: %v", err)
	}
	exp := &store.EvalExperiment{Name: "cost", DatasetID: &ds.ID, TargetAgent: "Orchestrator", Models: "[]", CreatedBy: "u", UpdatedBy: "u"}
	if err := store.NewEvalExperimentRepo(db).Create(ctx, exp, nil); err != nil {
		t.Fatalf("create experiment: %v", err)
	}
	g := &costedGroup{db: db, groupID: idgen.New(), exampleID: ex.ID, trials: map[string]int{}}
	newRun := func(model string) string {
		run := &store.EvalRun{ExperimentID: exp.ID, RunGroupID: g.groupID, Status: StatusCompleted, Model: model, StartedBy: "u"}
		if err := store.NewEvalRunRepo(db).Create(ctx, run); err != nil {
			t.Fatalf("create run: %v", err)
		}
		return run.ID
	}
	g.runA, g.runB = newRun("general"), newRun("planning")
	return g
}

func (g *costedGroup) trial(t *testing.T, runID, trace, breakdownTrace string) {
	t.Helper()
	res := &store.EvalRunResult{RunID: runID, ExampleID: g.exampleID, TrialIndex: g.trials[runID], TraceID: nonEmpty(trace)}
	g.trials[runID]++
	if breakdownTrace != "" {
		res.TokenBreakdown = new(`{"traceId":"` + breakdownTrace + `","incomplete":true,"byNode":[],"byModel":{}}`)
	}
	if err := store.NewEvalRunResultRepo(g.db).Create(t.Context(), res); err != nil {
		t.Fatalf("create result: %v", err)
	}
}

func (g *costedGroup) file(t *testing.T, calls ...store.SpendLedgerEntry) {
	t.Helper()
	if _, err := store.NewSpendLedgerRepo(g.db).Insert(t.Context(), calls); err != nil {
		t.Fatalf("file spend: %v", err)
	}
}

func (g *costedGroup) service(ledger traceCostSource) *RunService {
	return NewRunService(RunServiceParams{
		Runs:        store.NewEvalRunRepo(g.db),
		Results:     store.NewEvalRunResultRepo(g.db),
		Experiments: store.NewEvalExperimentRepo(g.db),
		SpendLedger: ledger,
	})
}

const groupWithNoRuns = "0190f5f3-0000-7000-8000-000000000000"

func TestRunGroupCostSumsWhatThePricedTrialsOfEachRunSpentAnswering(t *testing.T) {
	g := newCostedGroup(t)
	const judge, agent, decision = spend.SurfaceEvalJudge, spend.SurfaceAgent, spend.SurfaceDecision

	g.trial(t, g.runA, "a-priced", "")
	g.file(t, ledgerCall("a-priced", agent, true), ledgerCall("a-priced", agent, true), ledgerCall("a-priced", judge, true))
	g.trial(t, g.runA, "a-judge-unpriced", "")
	g.file(t, ledgerCall("a-judge-unpriced", agent, true), ledgerCall("a-judge-unpriced", judge, false))
	g.trial(t, g.runA, "a-not-filed-yet", "")
	g.trial(t, g.runA, "", "")

	g.trial(t, g.runB, "", "b-legacy-workflow")
	g.file(t, ledgerCall("b-legacy-workflow", agent, true), ledgerCall("b-legacy-workflow", decision, true))
	g.trial(t, g.runB, "b-only-judged", "")
	g.file(t, ledgerCall("b-only-judged", judge, true))

	detail, err := g.service(store.NewSpendLedgerRepo(g.db)).GetRunGroupDetail(t.Context(), g.groupID)
	if err != nil {
		t.Fatalf("get run group: %v", err)
	}

	want := map[string]RunCost{
		g.runA: {Total: 3 * callCost, Trials: 3, PricedTrials: 2},
		g.runB: {Total: 2 * callCost, Trials: 2, PricedTrials: 1},
	}
	if len(detail.RunCosts) != len(want) {
		t.Fatalf("run costs = %+v, want one per run", detail.RunCosts)
	}
	for runID, w := range want {
		if got := detail.RunCosts[runID]; got != w {
			t.Errorf("run %s cost = %+v, want %+v", runID, got, w)
		}
	}
	wantTotal := RunCost{Total: 5 * callCost, Trials: 5, PricedTrials: 3}
	if detail.Cost == nil || *detail.Cost != wantTotal {
		t.Errorf("group cost = %+v, want %+v", detail.Cost, wantTotal)
	}

	listed, ok := g.service(store.NewSpendLedgerRepo(g.db)).RunGroupCosts(t.Context(), []string{g.groupID, groupWithNoRuns})
	if !ok || len(listed) != 1 || listed[g.groupID] != wantTotal {
		t.Errorf("listed group costs = %+v (read %v), want only %s at %+v", listed, ok, g.groupID, wantTotal)
	}
}

func TestRunGroupCostOfARunWithNoRecordedTracesIsUnknown(t *testing.T) {
	g := newCostedGroup(t)
	g.trial(t, g.runA, "", "")

	detail, err := g.service(store.NewSpendLedgerRepo(g.db)).GetRunGroupDetail(t.Context(), g.groupID)
	if err != nil {
		t.Fatalf("get run group: %v", err)
	}

	if detail.Cost == nil || detail.Cost.Known() || detail.Cost.Trials != 0 {
		t.Errorf("group cost = %+v, want read but unknown: no trial ran under a recorded trace", detail.Cost)
	}
}

func TestRunGroupCostIsLeftOutWhenTheLedgerIsNotRead(t *testing.T) {
	cases := map[string]traceCostSource{
		"no ledger wired":    nil,
		"the lookup failing": failingTraceCosts{err: errors.New("ledger unavailable")},
	}
	for name, ledger := range cases {
		t.Run(name, func(t *testing.T) {
			g := newCostedGroup(t)
			g.trial(t, g.runA, "a-trace", "")

			detail, err := g.service(ledger).GetRunGroupDetail(t.Context(), g.groupID)

			if err != nil {
				t.Fatalf("get run group: %v; a cost lookup must never fail the read", err)
			}
			if detail.Cost != nil || detail.RunCosts != nil {
				t.Errorf("cost = %+v, run costs = %+v; want both left out", detail.Cost, detail.RunCosts)
			}
			if listed, ok := g.service(ledger).RunGroupCosts(t.Context(), []string{g.groupID}); ok || listed != nil {
				t.Errorf("listed group costs = %+v (read %v), want left out", listed, ok)
			}
		})
	}
}
