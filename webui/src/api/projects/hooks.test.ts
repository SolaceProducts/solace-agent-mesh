// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

const getProjects = vi.fn();

async function loadHooks() {
    vi.resetModules();
    vi.doMock("./service", () => ({ getProjects }));
    return { hooks: await import("./hooks"), projectKeys: (await import("./keys")).projectKeys };
}

describe("useFetchProjectsOnMount", () => {
    test("reports the list as fetching from the first render, even with a cached list, until the refetch settles", async () => {
        const fresh = { projects: [{ id: "shared-just-now" }], total: 1 };
        getProjects.mockResolvedValue(fresh);
        const { hooks, projectKeys } = await loadHooks();
        const client = new QueryClient();
        client.setQueryData(projectKeys.lists(), { projects: [], total: 0 });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const firstRenders: boolean[] = [];

        const { result } = renderHook(
            () => {
                const query = hooks.useFetchProjectsOnMount();
                if (firstRenders.length === 0) firstRenders.push(query.isFetching);
                return query;
            },
            { wrapper }
        );

        expect(firstRenders).toEqual([true]);
        await waitFor(() => expect(result.current.isFetching).toBe(false));
        expect(result.current.data).toEqual(fresh);
    });
});
