// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api } from "@/api/client";

import { MAX_TRACES_PER_REQUEST, type TaskCostRow, type TaskCostsByTaskId, type TaskCostsRequest } from "./types";

const TASK_COSTS_PATH = "/api/internal/platform/usage/taskCosts";

const inRequests = (traceIds: readonly string[]): TaskCostsRequest[] => {
    const requests: TaskCostsRequest[] = [];
    for (let start = 0; start < traceIds.length; start += MAX_TRACES_PER_REQUEST) {
        requests.push({ traceIds: traceIds.slice(start, start + MAX_TRACES_PER_REQUEST) });
    }
    return requests;
};

export const getTaskCosts = async (traceIds: readonly string[]): Promise<TaskCostsByTaskId> => {
    const responses = await Promise.all(inRequests(traceIds).map(request => api.platform.post<{ data?: TaskCostRow[] }>(TASK_COSTS_PATH, request)));
    const byTaskId: Record<string, TaskCostRow> = {};
    for (const response of responses) {
        for (const row of response?.data ?? []) {
            byTaskId[row.taskId] = row;
        }
    }
    return Object.fromEntries(Object.entries(byTaskId).map(([taskId, { cost, calls, unpricedCalls }]) => [taskId, { cost, calls, unpricedCalls }]));
};
