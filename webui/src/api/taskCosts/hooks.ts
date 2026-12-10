// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";
import { keepPreviousData, skipToken, useQuery } from "@tanstack/react-query";

import { isTaskRunning } from "@/api/tasks/types";

import type { TaskFE } from "@/types";

import { taskCostKeys } from "./keys";
import { getTaskCosts } from "./service";
import type { TaskCostsByTaskId } from "./types";

const NO_COSTS: TaskCostsByTaskId = {};
const SUPERSEDED_COSTS_GC_MS = 60 * 1000;

export const SPEND_RECORDED_WITHIN_MS = 2 * 1000;

type CostedTask = Pick<TaskFE, "traceId" | "lastUpdated" | "status" | "endTime">;

interface UseTaskCostsResult {
    costs: TaskCostsByTaskId;
    refetch: () => Promise<unknown>;
}

export const tracesOf = (tasks: readonly CostedTask[]): string[] => [...new Set(tasks.map(task => task.traceId).filter((id): id is string => !!id))].sort((a, b) => a.localeCompare(b));

export const activityRevision = (tasks: readonly CostedTask[]): string => {
    const latest = tasks.reduce((max, task) => Math.max(max, task.lastUpdated.getTime()), 0);
    return `${latest}:${tasks.filter(isTaskRunning).length}`;
};

export const waitForLastSpend = (tasks: readonly CostedTask[], now: number): number => {
    const ends = tasks.filter(task => !!task.traceId && !!task.endTime).map(task => Date.parse(task.endTime as string));
    const latestEnd = ends.reduce((max, end) => (Number.isNaN(end) ? max : Math.max(max, end)), 0);
    return Math.min(Math.max(latestEnd + SPEND_RECORDED_WITHIN_MS - now, 0), SPEND_RECORDED_WITHIN_MS);
};

const pause = (ms: number, signal: AbortSignal): Promise<void> =>
    new Promise((resolve, reject) => {
        if (ms <= 0) {
            resolve();
            return;
        }
        const timer = setTimeout(resolve, ms);
        signal.addEventListener("abort", () => {
            clearTimeout(timer);
            reject(signal.reason);
        });
    });

export function useTaskCosts(tasks: readonly CostedTask[], enabled = true): UseTaskCostsResult {
    const traceIds = useMemo(() => tracesOf(tasks), [tasks]);
    const revision = useMemo(() => activityRevision(tasks), [tasks]);
    const reads = enabled && traceIds.length > 0;
    const query = useQuery({
        queryKey: taskCostKeys.traces(traceIds, revision),
        queryFn: reads
            ? async ({ signal }) => {
                  await pause(waitForLastSpend(tasks, Date.now()), signal);
                  return getTaskCosts(traceIds);
              }
            : skipToken,
        staleTime: Infinity,
        gcTime: SUPERSEDED_COSTS_GC_MS,
        refetchOnWindowFocus: false,
        retry: false,
        placeholderData: keepPreviousData,
    });
    const { refetch } = query;
    return useMemo(() => ({ costs: query.data ?? NO_COSTS, refetch: () => (reads ? refetch() : Promise.resolve()) }), [query.data, refetch, reads]);
}
