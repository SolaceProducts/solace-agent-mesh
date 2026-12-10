// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"context"
	"errors"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

type RunCost struct {
	Total        int64
	Trials       int
	PricedTrials int
}

func (c RunCost) Known() bool {
	return c.PricedTrials > 0
}

func (c *RunCost) add(o RunCost) {
	c.Total += o.Total
	c.Trials += o.Trials
	c.PricedTrials += o.PricedTrials
}

func (c *RunCost) addTrial(spent store.TraceCost, filed bool) {
	c.Trials++
	if !filed || spent.Unpriced > 0 {
		return
	}
	c.PricedTrials++
	c.Total += spent.Cost
}

func trialTrace(t store.EvalTrialTrace) string {
	var recorded string
	if t.TraceID != nil {
		recorded = *t.TraceID
	}
	return trialTraceOf(recorded, decodeTokenBreakdown(t.TokenBreakdown))
}

func trialTraceOf(recorded string, legacy *TokenBreakdown) string {
	if recorded != "" {
		return recorded
	}
	if legacy != nil {
		return legacy.TraceID
	}
	return ""
}

func (s *RunService) RunCosts(ctx context.Context, runIDs []string) (byRun map[string]RunCost, ok bool) {
	if s.spendLedger == nil || len(runIDs) == 0 {
		return nil, false
	}
	trials, err := s.results.ListTrialTraces(ctx, runIDs)
	if err != nil {
		s.logRunCostFailure(err, len(runIDs), 0)
		return nil, false
	}
	traceOf := make([]string, len(trials))
	var traceIDs []string
	for i, t := range trials {
		if traceOf[i] = trialTrace(t); traceOf[i] != "" {
			traceIDs = append(traceIDs, traceOf[i])
		}
	}
	ledger, err := s.spendLedger.CostByTrace(ctx, traceIDs, []spend.Surface{spend.SurfaceEvalJudge})
	if err != nil {
		s.logRunCostFailure(err, len(runIDs), len(traceIDs))
		return nil, false
	}
	byRun = make(map[string]RunCost, len(runIDs))
	for _, id := range runIDs {
		byRun[id] = RunCost{}
	}
	for i, t := range trials {
		if traceOf[i] == "" {
			continue
		}
		cost := byRun[t.RunID]
		spent, filed := ledger[traceOf[i]]
		cost.addTrial(spent, filed)
		byRun[t.RunID] = cost
	}
	return byRun, true
}

func (s *RunService) RunGroupCosts(ctx context.Context, runGroupIDs []string) (byGroup map[string]RunCost, ok bool) {
	if s.spendLedger == nil || len(runGroupIDs) == 0 {
		return nil, false
	}
	runsByGroup, err := s.runs.ListRunIDsByRunGroups(ctx, runGroupIDs)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.Warn("eval: run group cost lookup failed", "runGroups", len(runGroupIDs), "error", err)
		}
		return nil, false
	}
	var runIDs []string
	for _, ids := range runsByGroup {
		runIDs = append(runIDs, ids...)
	}
	byRun, ok := s.RunCosts(ctx, runIDs)
	if !ok {
		return nil, false
	}
	byGroup = make(map[string]RunCost, len(runsByGroup))
	for group, ids := range runsByGroup {
		var total RunCost
		for _, id := range ids {
			total.add(byRun[id])
		}
		byGroup[group] = total
	}
	return byGroup, true
}

func (s *RunService) logRunCostFailure(err error, runs, traces int) {
	if !errors.Is(err, context.Canceled) {
		s.logger.Warn("eval: run cost lookup failed", "runs", runs, "traces", traces, "error", err)
	}
}
