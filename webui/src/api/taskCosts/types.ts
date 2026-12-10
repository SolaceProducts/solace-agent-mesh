// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { UsageMoney } from "@/api/usage";

export interface TaskCostRow {
    taskId: string;
    traceId: string;
    cost: UsageMoney;
    calls: number;
    unpricedCalls: number;
}

export interface TaskCostsRequest {
    traceIds: string[];
}

export interface TaskCost {
    cost: UsageMoney;
    calls: number;
    unpricedCalls: number;
}

export type TaskCostsByTaskId = Readonly<Record<string, TaskCost>>;

export const MAX_TRACES_PER_REQUEST = 100;
