// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen, within } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import type { EvalRunResult } from "@/types/eval";

import { ExamplesTable } from "./ExamplesTable";

const EVALUATOR = "ev-1";

function trial(overrides: Partial<EvalRunResult> = {}): EvalRunResult {
    return { id: "r1", runId: "run-1", exampleId: "ex-1", trialIndex: 0, inputPrompt: "Summarise the ticket.", scores: [{ id: "s1", evaluatorId: EVALUATOR, score: 1 }], createdAt: "", targetType: "workflow", ...overrides } as EvalRunResult;
}

function renderTable(resultsByModel: Record<string, EvalRunResult[]>, showCost = true) {
    const models = Object.keys(resultsByModel);
    return render(<ExamplesTable resultsByModel={resultsByModel} models={models} allModels={models} evaluatorNameMap={new Map([[EVALUATOR, "LLM Judge"]])} showCost={showCost} />);
}

describe("ExamplesTable cost column", () => {
    test("adds an estimated cost per model", () => {
        renderTable({ general: [trial({ cost: "0.0142000000" })], planning: [trial({ id: "r2", runId: "run-2" })] });

        expect(within(screen.getByTestId("examplesTable")).getAllByText("Cost")).toHaveLength(2);
        expect(screen.getByTestId("example-cost-ex-1-general").textContent).toBe("$0.014");
        expect(screen.getByTestId("example-cost-ex-1-planning").textContent).toBe("No price available");
    });

    test("leaves the column out for a user who can't see usage", () => {
        renderTable({ general: [trial({ cost: "0.0142000000" })] }, false);

        expect(within(screen.getByTestId("examplesTable")).queryByText("Cost")).toBeNull();
        expect(screen.queryByTestId("example-cost-ex-1-general")).toBeNull();
    });

    test("sums an example's trials when every one is priced", () => {
        renderTable({ general: [trial({ cost: "0.0100000000" }), trial({ id: "r2", trialIndex: 1, cost: "0.0250000000" })] });

        expect(screen.getByTestId("example-cost-ex-1-general").textContent).toBe("$0.035");
    });

    test("keeps the column even with no evaluator visible", () => {
        render(<ExamplesTable resultsByModel={{ general: [trial({ cost: "0.0100000000" })] }} models={["general"]} allModels={["general"]} evaluatorNameMap={new Map()} showCost />);

        expect(screen.getByTestId("example-cost-ex-1-general").textContent).toBe("$0.010");
    });

    test("prices an agent trial too, and says why an errored one has no cost", () => {
        renderTable({ general: [trial({ targetType: "agent", cost: "0.0142000000" })], planning: [trial({ id: "r2", runId: "run-2", targetType: "agent", errorMessage: "timed out" })] });

        expect(screen.getByTestId("example-cost-ex-1-general").textContent).toBe("$0.014");
        expect(screen.getByTestId("example-cost-ex-1-planning").textContent).toBe("Ended early");
    });
});
