// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { formatExactUsageMoney, formatTableMoney, isUsageMoney, sumUsageMoney, tableMoneyRoundedExact } from "@/utils/usageMoney";

import type { EvalRunCost, EvalRunResult } from "@/types/eval";

const NOT_PRICED = "—";
const NO_PRICE = "No price available";

export function formatEvalCost(amount: string | null | undefined): string {
    if (amount == null || !isUsageMoney(amount)) return NOT_PRICED;
    return formatTableMoney(amount);
}

export function roundedEvalCost(amount: string | null | undefined): string | undefined {
    return amount == null ? undefined : tableMoneyRoundedExact(amount);
}

export function exactEvalCost(amount: string | null | undefined): string {
    return amount == null ? NOT_PRICED : formatExactUsageMoney(amount);
}

export interface UnpricedRun {
    readonly title: string;
    readonly label: string;
    readonly detail: string;
}

const SPEND_RETENTION_MS = 90 * 24 * 60 * 60 * 1000;

function spendExpired(finishedAt: string | undefined, now: number): boolean {
    if (!finishedAt) return false;
    const finished = Date.parse(finishedAt);
    return !Number.isNaN(finished) && now - finished > SPEND_RETENTION_MS;
}

export function unpricedRun(cost: EvalRunCost | undefined, active: boolean, finishedAt?: string, now = Date.now()): UnpricedRun | undefined {
    if (!cost) {
        return {
            title: "Cost not available",
            label: "Not available",
            detail: "This deployment may not track spend, or the spend couldn't be read.",
        };
    }
    if (cost.total !== null) return undefined;
    if (cost.trials === 0) {
        return active
            ? { title: "No cost yet", label: "No cost yet", detail: "The cost appears as runs finish." }
            : {
                  title: "No cost recorded",
                  label: "No cost recorded",
                  detail: "No run in this report recorded its spend. Reports from before Agent Mesh recorded evaluation costs have none, and neither do runs that were never sent.",
              };
    }
    if (active) {
        return { title: "No cost yet", label: "No cost yet", detail: "Spend is recorded shortly after each run finishes, so the cost appears as it's recorded." };
    }
    if (spendExpired(finishedAt, now)) {
        return { title: "Cost no longer available", label: "No longer available", detail: "Agent Mesh keeps spend records for 90 days, and this report finished longer ago than that." };
    }
    return {
        title: "No run could be priced",
        label: NO_PRICE,
        detail: "A model the agent or workflow called has no price set, or its spend isn't recorded yet. A price applies only to calls recorded after it's set.",
    };
}

export function reportCost(runs: readonly { readonly cost?: EvalRunCost }[]): EvalRunCost | undefined {
    const costs = runs.map(r => r.cost);
    if (costs.length === 0 || costs.some(c => !c)) return undefined;
    const known = costs as EvalRunCost[];
    const priced = known.flatMap(c => (c.total === null ? [] : [c.total]));
    return {
        total: priced.length === 0 ? null : sumUsageMoney(priced),
        trials: known.reduce((n, c) => n + c.trials, 0),
        pricedTrials: known.reduce((n, c) => n + c.pricedTrials, 0),
    };
}

export function coverageNote(cost: EvalRunCost | undefined): string | undefined {
    if (cost?.total == null || cost.pricedTrials >= cost.trials) return undefined;
    return `${cost.pricedTrials} of ${cost.trials} runs priced`;
}

const FAILURE_INVALID_INPUT = "invalid_input";
const STOPPED_WORKFLOW_FAILURES = new Set(["timeout", "cancelled"]);
const FAILURE_AUTH_REQUIRED = "auth_required";

function stoppedEarly(trial: EvalRunResult): boolean {
    if (trial.targetType === "workflow") return !!trial.failureKind && STOPPED_WORKFLOW_FAILURES.has(trial.failureKind);
    return !!trial.errorMessage && trial.failureKind !== FAILURE_AUTH_REQUIRED;
}

export interface TrialCostView {
    readonly text: string;
    readonly reason?: string;
    readonly unpriced?: boolean;
}

export function trialCostView(trial: EvalRunResult): TrialCostView {
    if (trial.cost != null) {
        if (trial.failureKind === FAILURE_INVALID_INPUT) return { text: formatEvalCost(trial.cost), reason: "Not sent: the input didn't fit the workflow's schema." };
        return { text: formatEvalCost(trial.cost), reason: roundedEvalCost(trial.cost) };
    }
    if (trial.failureKind === FAILURE_INVALID_INPUT) {
        return { text: "Not sent", unpriced: true, reason: "Not sent: the input didn't fit the workflow's schema, so no model was called." };
    }
    if (stoppedEarly(trial)) {
        return { text: "Ended early", unpriced: true, reason: "This run stopped before it finished, so its cost isn't shown on its own. The report's total includes what it spent when every call it made has a price." };
    }
    return {
        text: NO_PRICE,
        unpriced: true,
        reason: "Not priced: a model it called has no price, or its spend isn't recorded yet.",
    };
}

export function trialsCostView(trials: EvalRunResult[] | undefined): TrialCostView | undefined {
    if (!trials || trials.length === 0) return undefined;
    if (trials.length === 1 || trials.every(t => t.failureKind === FAILURE_INVALID_INPUT)) return trialCostView(trials[0]);
    const amounts = trials.map(t => t.cost);
    if (amounts.every(a => a == null)) {
        if (trials.every(stoppedEarly)) return trialCostView(trials[0]);
        return { text: NO_PRICE, unpriced: true, reason: "No run of this example could be priced. Open the example to see each run." };
    }
    if (amounts.some(a => a == null)) return { text: "Partly priced", unpriced: true, reason: "Not every run of this example could be priced. Open the example to see each run." };
    const sum = sumUsageMoney(amounts as string[]);
    return { text: formatEvalCost(sum), reason: `${exactEvalCost(sum)} across ${trials.length} runs` };
}
