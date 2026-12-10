// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { TaskCost, TaskCostsByTaskId } from "@/api/taskCosts";

import { formatExactUsageMoney, formatTableMoney, sumUsageMoney } from "@/utils/usageMoney";

export interface CostedTaskNode {
    taskId: string;
    children: readonly CostedTaskNode[];
}

export interface TaskCostView {
    text: string;
    title: string;
}

export const NO_PRICE_SET = "No Price Set";

export const addTaskCosts = (costs: readonly TaskCost[]): TaskCost | null => {
    if (costs.length === 0) return null;
    return {
        cost: sumUsageMoney(costs.map(cost => cost.cost)),
        calls: costs.reduce((sum, cost) => sum + cost.calls, 0),
        unpricedCalls: costs.reduce((sum, cost) => sum + cost.unpricedCalls, 0),
    };
};

const subtreeCosts = (tasks: readonly CostedTaskNode[], byTaskId: TaskCostsByTaskId): TaskCost[] =>
    tasks.flatMap(task => {
        const own = byTaskId[task.taskId];
        return [...(own ? [own] : []), ...subtreeCosts(task.children, byTaskId)];
    });

export const subtreeCost = (tasks: readonly CostedTaskNode[], byTaskId: TaskCostsByTaskId): TaskCost | null => addTaskCosts(subtreeCosts(tasks, byTaskId));

export const ownCostNote = (own: TaskCost | undefined): string => `Sub-tasks are included. This task alone: ${own ? taskCostView(own).text : "no recorded cost"}.`;

const callsLabel = (calls: number) => (calls === 1 ? "1 model call" : `${calls.toLocaleString()} model calls`);

export const taskCostView = (cost: TaskCost): TaskCostView => {
    if (cost.unpricedCalls >= cost.calls) {
        return { text: NO_PRICE_SET, title: `Cost: not available. No price is set for the model behind ${callsLabel(cost.calls)}.` };
    }
    const exact = formatExactUsageMoney(cost.cost);
    if (cost.unpricedCalls > 0) {
        return {
            text: `${formatTableMoney(cost.cost)}+`,
            title: `Cost: ${exact} for ${callsLabel(cost.calls - cost.unpricedCalls)}. ${callsLabel(cost.unpricedCalls)} to a model with no price set ${cost.unpricedCalls === 1 ? "is" : "are"} left out.`,
        };
    }
    return { text: formatTableMoney(cost.cost), title: `Cost: ${exact} for ${callsLabel(cost.calls)}, at the prices set on each model.` };
};
