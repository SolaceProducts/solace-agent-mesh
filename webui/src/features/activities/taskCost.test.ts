// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, it } from "vitest";

import type { TaskCost, TaskCostsByTaskId } from "@/api/taskCosts";

import { addTaskCosts, ownCostNote, subtreeCost, taskCostView } from "./taskCost";

const cost = (amount: string, calls: number, unpricedCalls = 0): TaskCost => ({ cost: amount as TaskCost["cost"], calls, unpricedCalls });

describe("taskCostView", () => {
    it("shows a fully priced cost rounded for the row and exact in the title", () => {
        expect(taskCostView(cost("0.0123400000", 3))).toEqual({ text: "$0.012", title: "Cost: $0.01234 for 3 model calls, at the prices set on each model." });
        expect(taskCostView(cost("0.0001000000", 1)).text).toBe("<$0.001");
    });

    it("shows the priced part and says how many calls are left out, never as a full figure", () => {
        expect(taskCostView(cost("2.5000000000", 4, 1))).toEqual({
            text: "$2.500+",
            title: "Cost: $2.50 for 3 model calls. 1 model call to a model with no price set is left out.",
        });
    });

    it("never shows $0 when no call could be priced", () => {
        const view = taskCostView(cost("0.0000000000", 2, 2));
        expect(view.text).toBe("No Price Set");
        expect(view.title).toBe("Cost: not available. No price is set for the model behind 2 model calls.");
    });
});

describe("ownCostNote", () => {
    it("gives the task's own share, or says none was recorded", () => {
        expect(ownCostNote(cost("0.0400000000", 2))).toBe("Sub-tasks are included. This task alone: $0.040.");
        expect(ownCostNote(undefined)).toBe("Sub-tasks are included. This task alone: no recorded cost.");
    });
});

describe("subtreeCost", () => {
    const byTaskId: TaskCostsByTaskId = { root: cost("1.0000000000", 2), sub: cost("0.2500000000", 3, 1), elsewhere: cost("9.0000000000", 1) };
    const tree = [{ taskId: "root", children: [{ taskId: "sub", children: [{ taskId: "uncosted", children: [] }] }] }];

    it("adds a task's own cost to its sub-tasks' and leaves other tasks out", () => {
        expect(subtreeCost(tree, byTaskId)).toEqual({ cost: "1.2500000000", calls: 5, unpricedCalls: 1 });
    });

    it("is absent when no task in the subtree has a recorded cost", () => {
        expect(subtreeCost([{ taskId: "uncosted", children: [] }], byTaskId)).toBeNull();
        expect(addTaskCosts([])).toBeNull();
    });
});
