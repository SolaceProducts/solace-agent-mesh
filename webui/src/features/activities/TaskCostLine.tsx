// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";

import type { TaskCost } from "@/api/taskCosts";

import { cn } from "@/utils";

import { taskCostView } from "./taskCost";

interface TaskCostLineProps {
    cost: TaskCost;
    className?: string;
    testId: string;
    note?: string;
}

export const TaskCostLine: React.FC<TaskCostLineProps> = ({ cost, className, testId, note }) => {
    const view = taskCostView(cost);
    return (
        <p className={cn("text-xs leading-5", className)} data-testid={testId} title={note ? `${view.title}\n${note}` : view.title}>
            Cost: {view.text}
        </p>
    );
};
