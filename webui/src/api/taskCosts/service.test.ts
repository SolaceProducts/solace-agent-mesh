// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { afterEach, describe, expect, it, vi } from "vitest";

import { api } from "@/api/client";

import { getTaskCosts } from "./service";

describe("getTaskCosts", () => {
    afterEach(() => vi.restoreAllMocks());

    it("asks for at most 100 traces at a time and keys the answers by task", async () => {
        const post = vi.spyOn(api.platform, "post").mockImplementation(((_path: string, body: unknown) => {
            const { traceIds } = body as { traceIds: string[] };
            return Promise.resolve({ data: traceIds.slice(0, 1).map(traceId => ({ taskId: `task-of-${traceId}`, traceId, cost: "0.5000000000", calls: 2, unpricedCalls: 1 })) });
        }) as typeof api.platform.post);
        const traceIds = Array.from({ length: 150 }, (_, i) => `trace-${i}`);

        const costs = await getTaskCosts(traceIds);

        expect(post.mock.calls.map(([path, body]) => [path, (body as { traceIds: string[] }).traceIds.length])).toEqual([
            ["/api/internal/platform/usage/taskCosts", 100],
            ["/api/internal/platform/usage/taskCosts", 50],
        ]);
        expect(costs).toEqual({
            "task-of-trace-0": { cost: "0.5000000000", calls: 2, unpricedCalls: 1 },
            "task-of-trace-100": { cost: "0.5000000000", calls: 2, unpricedCalls: 1 },
        });
    });

    it("reads an answer without rows as no costs", async () => {
        vi.spyOn(api.platform, "post").mockImplementation((() => Promise.resolve({})) as unknown as typeof api.platform.post);
        expect(await getTaskCosts(["trace-1"])).toEqual({});
    });
});
