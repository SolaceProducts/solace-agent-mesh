// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { TaskFE } from "@/types";

import { activityRevision, SPEND_RECORDED_WITHIN_MS, tracesOf, useTaskCosts, waitForLastSpend } from "./hooks";
import * as taskCostsService from "./service";
import type { TaskCostsByTaskId } from "./types";

const NOW = Date.parse("2026-01-01T00:10:00Z");
const endedAt = (msBeforeNow: number) => ({ status: "completed", endTime: new Date(NOW - msBeforeNow).toISOString() });
const longEnded = endedAt(60 * 60 * 1000);
const task = (fields: Partial<TaskFE>): TaskFE => ({ taskId: "t", initialRequestText: "", events: [], firstSeen: new Date(0), lastUpdated: new Date(0), ...fields });

function wrapper(client: QueryClient) {
    return ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

describe("tracesOf", () => {
    it("lists each trace once, in a stable order, skipping tasks recorded without one", () => {
        expect(tracesOf([task({ traceId: "b" }), task({ traceId: "a" }), task({}), task({ traceId: "b" })])).toEqual(["a", "b"]);
    });
});

describe("activityRevision", () => {
    it("changes when a task shows new activity or stops running, and not otherwise", () => {
        const idle = [task({ ...longEnded, lastUpdated: new Date(5) })];
        expect(activityRevision(idle)).toBe(activityRevision([task({ ...longEnded, lastUpdated: new Date(5) })]));
        expect(activityRevision([task({ ...longEnded, lastUpdated: new Date(6) })])).not.toBe(activityRevision(idle));
        expect(activityRevision([task({ lastUpdated: new Date(5) })])).not.toBe(activityRevision(idle));
    });
});

describe("waitForLastSpend", () => {
    it("waits out what is left of the recording delay after the latest traced task ended, and no longer", () => {
        expect(waitForLastSpend([task({ traceId: "a", ...endedAt(500) }), task({ traceId: "b", ...longEnded })], NOW)).toBe(SPEND_RECORDED_WITHIN_MS - 500);
        expect(waitForLastSpend([task({ traceId: "a", ...endedAt(-60_000) })], NOW)).toBe(SPEND_RECORDED_WITHIN_MS);
    });

    it("does not wait for running tasks, tasks that ended long ago, untraced tasks or an unreadable end time", () => {
        expect(waitForLastSpend([task({ traceId: "a" }), task({ traceId: "b", ...longEnded })], NOW)).toBe(0);
        expect(waitForLastSpend([task({ ...endedAt(0) })], NOW)).toBe(0);
        expect(waitForLastSpend([task({ traceId: "a", status: "completed", endTime: "not a time" })], NOW)).toBe(0);
        expect(waitForLastSpend([], NOW)).toBe(0);
    });
});

describe("useTaskCosts", () => {
    afterEach(() => {
        vi.useRealTimers();
        vi.restoreAllMocks();
    });

    const costs: TaskCostsByTaskId = { "task-1": { cost: "0.5000000000", calls: 1, unpricedCalls: 0 } };

    it("reads the listed traces at once when every task ended long ago, and again on new activity or a refresh", async () => {
        const getTaskCosts = vi.spyOn(taskCostsService, "getTaskCosts").mockResolvedValue(costs);
        const client = new QueryClient();
        const listed = (lastUpdated: number) => [task({ ...longEnded, taskId: "task-1", traceId: "trace-1", lastUpdated: new Date(lastUpdated) })];

        const { result, rerender } = renderHook(({ tasks }) => useTaskCosts(tasks), { wrapper: wrapper(client), initialProps: { tasks: listed(5) } });
        await waitFor(() => expect(result.current.costs).toEqual(costs));
        expect(getTaskCosts).toHaveBeenCalledExactlyOnceWith(["trace-1"]);

        rerender({ tasks: listed(5) });
        expect(getTaskCosts).toHaveBeenCalledTimes(1);

        rerender({ tasks: listed(9) });
        await waitFor(() => expect(getTaskCosts).toHaveBeenCalledTimes(2));
        expect(result.current.costs).toEqual(costs);

        await act(async () => {
            await result.current.refetch();
        });
        expect(getTaskCosts).toHaveBeenCalledTimes(3);
    });

    it("reads a task that has just ended once, after its last calls have had time to be recorded", async () => {
        vi.useFakeTimers({ now: NOW });
        const getTaskCosts = vi.spyOn(taskCostsService, "getTaskCosts").mockResolvedValue(costs);
        const client = new QueryClient();
        const justEnded = [task({ ...endedAt(500), taskId: "task-1", traceId: "trace-1" })];

        const { result } = renderHook(() => useTaskCosts(justEnded), { wrapper: wrapper(client) });
        await act(() => vi.advanceTimersByTimeAsync(SPEND_RECORDED_WITHIN_MS - 500 - 1));
        expect(getTaskCosts).not.toHaveBeenCalled();

        await act(() => vi.advanceTimersByTimeAsync(1));
        expect(getTaskCosts).toHaveBeenCalledTimes(1);
        await act(() => vi.advanceTimersByTimeAsync(100));
        expect(result.current.costs).toEqual(costs);

        await act(() => vi.advanceTimersByTimeAsync(60_000));
        expect(getTaskCosts).toHaveBeenCalledTimes(1);
    });

    it("asks for nothing when no listed task has a trace, when switched off, or when the read fails", async () => {
        const getTaskCosts = vi.spyOn(taskCostsService, "getTaskCosts").mockRejectedValue(new Error("no platform"));
        const client = new QueryClient();

        const untraced = renderHook(() => useTaskCosts([task({})]), { wrapper: wrapper(client) });
        const switchedOff = renderHook(() => useTaskCosts([task({ ...longEnded, traceId: "trace-1" })], false), { wrapper: wrapper(client) });
        await act(async () => {
            await Promise.all([untraced.result.current.refetch(), switchedOff.result.current.refetch()]);
        });
        expect(getTaskCosts).not.toHaveBeenCalled();
        expect(untraced.result.current.costs).toEqual({});
        expect(switchedOff.result.current.costs).toEqual({});

        const failing = renderHook(() => useTaskCosts([task({ ...longEnded, traceId: "trace-2" })]), { wrapper: wrapper(client) });
        await waitFor(() => expect(getTaskCosts).toHaveBeenCalledTimes(1));
        await waitFor(() => expect(client.isFetching()).toBe(0));
        expect(failing.result.current.costs).toEqual({});
    });
});
