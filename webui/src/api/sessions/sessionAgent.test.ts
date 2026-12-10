// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient } from "@tanstack/react-query";
import { afterEach, describe, expect, test, vi } from "vitest";

import { sessionKeys } from "./keys";
import { cacheAgentOfFetchedSession, cachedSessionAgent, cacheSessionAgent, forgetSessionAgent, recordSessionLookup } from "./sessionAgent";

const SESSION_ID = "11111111-1111-4111-8111-111111111111";

describe("session agent cache", () => {
    afterEach(() => {
        vi.useRealTimers();
    });

    test("an unknown session has no cached agent", () => {
        expect(cachedSessionAgent(new QueryClient(), SESSION_ID)).toBeUndefined();
    });

    test("a cached agent reads back, and a missing agent reads back as null", () => {
        const queryClient = new QueryClient();
        cacheSessionAgent(queryClient, SESSION_ID, "Builder");
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBe("Builder");
        cacheSessionAgent(queryClient, SESSION_ID, undefined);
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBeNull();
    });

    test("a forgotten session has no cached agent", () => {
        const queryClient = new QueryClient();
        cacheSessionAgent(queryClient, SESSION_ID, "Builder");
        forgetSessionAgent(queryClient, SESSION_ID);
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBeUndefined();
    });

    test("a session lookup caches the found session's agent and forgets a missing session's", () => {
        const queryClient = new QueryClient();
        recordSessionLookup(queryClient, SESSION_ID, { id: SESSION_ID, agentId: "Builder" });
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBe("Builder");
        recordSessionLookup(queryClient, SESSION_ID, null);
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBeUndefined();
    });

    test("a fetched session caches its agent, and a missing session caches nothing", () => {
        const queryClient = new QueryClient();
        cacheAgentOfFetchedSession(queryClient, null);
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBeUndefined();
        cacheAgentOfFetchedSession(queryClient, { id: SESSION_ID, agentId: "Builder" });
        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBe("Builder");
    });

    test("caching the agent leaves the cached session detail and its name untouched", () => {
        const queryClient = new QueryClient();
        const detail = { id: SESSION_ID, name: "Weather build", agentId: "Builder" };
        queryClient.setQueryData(sessionKeys.detail(SESSION_ID), detail);

        cacheSessionAgent(queryClient, SESSION_ID, "Builder");

        expect(queryClient.getQueryData(sessionKeys.detail(SESSION_ID))).toBe(detail);
    });

    test("the cached agent outlives the default garbage-collection window", () => {
        vi.useFakeTimers();
        const queryClient = new QueryClient();
        cacheSessionAgent(queryClient, SESSION_ID, "Builder");

        vi.advanceTimersByTime(60 * 60 * 1000);

        expect(cachedSessionAgent(queryClient, SESSION_ID)).toBe("Builder");
    });
});
