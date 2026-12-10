// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import type { EvalRunCost, EvalRunResult } from "@/types/eval";

import { coverageNote, formatEvalCost, reportCost, trialCostView, trialsCostView, unpricedRun } from "./evalCost";

const cost = (overrides: Partial<EvalRunCost> = {}): EvalRunCost => ({ total: "0.0142000000", trials: 20, pricedTrials: 20, ...overrides });

const trial = (overrides: Partial<EvalRunResult> = {}): EvalRunResult => ({ id: "r1", runId: "run-1", exampleId: "ex-1", trialIndex: 0, scores: [], createdAt: "", targetType: "workflow", ...overrides });

describe("formatEvalCost", () => {
    test("keeps three decimals, like the usage dashboard's tables", () => {
        expect(formatEvalCost("0.0185000000")).toBe("$0.019");
        expect(formatEvalCost("0.0000100000")).toBe("<$0.001");
        expect(formatEvalCost("12.3456000000")).toBe("$12.346");
    });

    test("reads a missing amount as a dash, never $0", () => {
        expect(formatEvalCost(null)).toBe("—");
        expect(formatEvalCost(undefined)).toBe("—");
    });
});

describe("unpricedRun", () => {
    test("is undefined once a trial is priced", () => {
        expect(unpricedRun(cost(), false)).toBeUndefined();
    });

    test("names why the amounts are missing, and offers prices only when they are the fix", () => {
        const unpriced = { total: null };
        expect(unpricedRun(undefined, false)).toMatchObject({ title: "Cost not available", label: "Not available" });
        expect(unpricedRun(cost({ ...unpriced, trials: 0, pricedTrials: 0 }), false)).toMatchObject({ title: "No cost recorded", label: "No cost recorded" });
        expect(unpricedRun(cost({ ...unpriced, trials: 0, pricedTrials: 0 }), true)).toMatchObject({ title: "No cost yet", label: "No cost yet" });
        expect(unpricedRun(cost({ ...unpriced, pricedTrials: 0 }), false)).toMatchObject({ title: "No run could be priced", label: "No price available" });
    });

    test("waits for spend to be recorded while runs are still going, rather than calling them unpriced", () => {
        expect(unpricedRun(cost({ total: null, trials: 3, pricedTrials: 0 }), true)).toMatchObject({ title: "No cost yet", label: "No cost yet" });
        expect(unpricedRun(cost({ total: null, trials: 3, pricedTrials: 0 }), true, "2026-01-01T00:00:00Z", Date.parse("2026-11-12T00:00:00Z"))).toMatchObject({ label: "No cost yet" });
    });

    test("tells a run whose spend has expired from an unpriced one, so it offers no prices", () => {
        const unpriced = cost({ total: null, pricedTrials: 0 });
        const now = Date.parse("2026-11-12T00:00:00Z");
        expect(unpricedRun(unpriced, false, "2026-08-01T00:00:00Z", now)).toMatchObject({ title: "Cost no longer available", label: "No longer available" });
        expect(unpricedRun(unpriced, false, "2026-10-01T00:00:00Z", now)).toMatchObject({ title: "No run could be priced" });
        expect(unpricedRun(unpriced, false, "not a date", now)).toMatchObject({ title: "No run could be priced" });
    });
});

describe("reportCost", () => {
    test("sums the priced runs exactly and counts every run's trials", () => {
        const runs = [{ cost: cost({ total: "0.0991650000", trials: 4, pricedTrials: 4 }) }, { cost: cost({ total: null, trials: 4, pricedTrials: 0 }) }, { cost: cost({ total: "0.0000000001", trials: 2, pricedTrials: 1 }) }];
        expect(reportCost(runs)).toEqual({ total: "0.0991650001", trials: 10, pricedTrials: 5 });
    });

    test("has no total while no run is priced", () => {
        expect(reportCost([{ cost: cost({ total: null, pricedTrials: 0 }) }, { cost: cost({ total: null, trials: 0, pricedTrials: 0 }) }])).toEqual({ total: null, trials: 20, pricedTrials: 0 });
    });

    test("is unknown when any run's cost is unknown, or there are no runs", () => {
        expect(reportCost([{ cost: cost() }, {}])).toBeUndefined();
        expect(reportCost([])).toBeUndefined();
    });
});

describe("coverageNote", () => {
    test("appears only when some, not all or none, of the trials are priced", () => {
        expect(coverageNote(cost({ pricedTrials: 18 }))).toBe("18 of 20 runs priced");
        expect(coverageNote(cost())).toBeUndefined();
        expect(coverageNote(cost({ total: null, pricedTrials: 0 }))).toBeUndefined();
        expect(coverageNote(undefined)).toBeUndefined();
    });
});

describe("trialCostView", () => {
    test("shows a priced trial's exact amount on hover only when three decimals round it", () => {
        expect(trialCostView(trial({ cost: "0.0142000000" }))).toEqual({ text: "$0.014", reason: "$0.0142" });
        expect(trialCostView(trial({ cost: "0.0140000000" }))).toEqual({ text: "$0.014", reason: undefined });
    });

    test("shows $0 only for a trial that was never sent", () => {
        expect(trialCostView(trial({ cost: "0.0000000000", failureKind: "invalid_input" }))).toEqual({ text: "$0.000", reason: "Not sent: the input didn't fit the workflow's schema." });
    });

    test("says a trial never sent called no model, even when the deployment doesn't track spend", () => {
        expect(trialCostView(trial({ failureKind: "invalid_input" }))).toMatchObject({ text: "Not sent", unpriced: true, reason: expect.stringMatching(/no model was called/) });
    });

    test("explains an unpriced trial", () => {
        expect(trialCostView(trial({ failureKind: "timeout" })).reason).toMatch(/stopped before it finished/);
        expect(trialCostView(trial({ failureKind: "cancelled" })).reason).toMatch(/stopped before it finished/);
        expect(trialCostView(trial()).reason).toMatch(/no price/);
        expect(trialCostView(trial())).toMatchObject({ text: "No price available", unpriced: true });
    });

    test("treats an agent trial that ended in an error as stopped, but not one stopped at a sign-in", () => {
        expect(trialCostView(trial({ targetType: "agent", errorMessage: "timed out" })).reason).toMatch(/stopped before it finished/);
        expect(trialCostView(trial({ targetType: "agent", errorMessage: "Authentication required: x", failureKind: "auth_required" })).reason).toMatch(/no price/);
        expect(trialCostView(trial({ targetType: "workflow", errorMessage: "node failed", failureKind: "node_failed" })).reason).toMatch(/no price/);
    });
});

describe("trialsCostView", () => {
    test("sums an example's trials only when every one is priced", () => {
        expect(trialsCostView([trial({ cost: "0.0100000000" }), trial({ cost: "0.0200000000" })])).toEqual({ text: "$0.030", reason: "$0.03 across 2 runs" });
        expect(trialsCostView([trial({ cost: "0.0100000000" }), trial()])).toMatchObject({ text: "Partly priced", unpriced: true });
        expect(trialsCostView([trial(), trial({ id: "r2", trialIndex: 1 })])).toMatchObject({ text: "No price available", unpriced: true });
        expect(trialsCostView([trial({ failureKind: "timeout" }), trial({ id: "r2", trialIndex: 1, failureKind: "cancelled" })])).toMatchObject({ text: "Ended early", unpriced: true });
    });

    test("reads an example whose trials were never sent as $0, like one such trial", () => {
        const notSent = trial({ cost: "0.0000000000", failureKind: "invalid_input" });
        expect(trialsCostView([notSent, { ...notSent, trialIndex: 1 }])).toEqual(trialCostView(notSent));
    });

    test("is pending while the example has no trial yet", () => {
        expect(trialsCostView(undefined)).toBeUndefined();
        expect(trialsCostView([])).toBeUndefined();
    });
});
