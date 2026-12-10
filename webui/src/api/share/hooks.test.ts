// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { SharedWithMeItem } from "@/types/share";

const markShareViewedService = vi.fn();
const updateShareSnapshotService = vi.fn();
const listSharedWithMeService = vi.fn();
const viewSharedSessionService = vi.fn();
const getShareUsersService = vi.fn();
const createShareLinkService = vi.fn();
const updateShareLinkService = vi.fn();
const addShareUsersService = vi.fn();
const deleteShareUsersService = vi.fn();
const getShareLinkForSessionService = vi.fn();
let currentUserId = "alice";

async function loadHooks() {
    vi.resetModules();
    vi.doMock("./service", () => ({
        markShareViewed: markShareViewedService,
        updateShareSnapshot: updateShareSnapshotService,
        listSharedWithMe: listSharedWithMeService,
        viewSharedSession: viewSharedSessionService,
        getShareUsers: getShareUsersService,
        createShareLink: createShareLinkService,
        updateShareLink: updateShareLinkService,
        addShareUsers: addShareUsersService,
        deleteShareUsers: deleteShareUsersService,
        getShareLinkForSession: getShareLinkForSessionService,
    }));
    vi.doMock("@/hooks/useCacheUserId", () => ({ useCacheUserId: () => currentUserId }));
    return {
        hooks: await import("./hooks"),
        shareKeys: (await import("./keys")).shareKeys,
    };
}

const item = (id: string, viewedAt: string | null = null): SharedWithMeItem => ({
    id,
    title: id,
    ownerEmail: "owner@example.com",
    accessLevel: "resource_viewer",
    sharedAt: "2024-01-01T00:00:00.000000+00:00",
    shareUrl: `https://example.com/${id}`,
    viewedAt,
});

const VIEWED_AT = "2024-02-02T00:00:00.000000+00:00";

async function markViewed(client: QueryClient, shareId: string) {
    const { hooks } = await loadHooks();
    const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
    const { result } = renderHook(() => hooks.useMarkShareViewed(), { wrapper });
    result.current.mutate(shareId);
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
}

beforeEach(() => {
    vi.clearAllMocks();
    currentUserId = "alice";
    markShareViewedService.mockResolvedValue({ viewedAt: VIEWED_AT });
});

describe("useMarkShareViewed", () => {
    test("posts to the service and patches only the opened share", async () => {
        const { shareKeys } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(shareKeys.sharedWithMe("alice"), [item("s1"), item("s2")]);

        await markViewed(client, "s1");

        expect(markShareViewedService).toHaveBeenCalledWith("s1");
        const list = client.getQueryData<SharedWithMeItem[]>(shareKeys.sharedWithMe("alice"))!;
        expect(list.find(i => i.id === "s1")?.viewedAt).toBe(VIEWED_AT);
        expect(list.find(i => i.id === "s2")?.viewedAt).toBeNull();
    });

    test("does not touch another user's cached list", async () => {
        const { shareKeys } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(shareKeys.sharedWithMe("alice"), [item("s1")]);
        client.setQueryData(shareKeys.sharedWithMe("bob"), [item("s1")]);

        await markViewed(client, "s1");

        expect(client.getQueryData<SharedWithMeItem[]>(shareKeys.sharedWithMe("bob"))![0].viewedAt).toBeNull();
    });

    test("leaves an unpopulated cache alone instead of creating an empty entry", async () => {
        const { shareKeys } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });

        await markViewed(client, "s1");

        expect(client.getQueryData(shareKeys.sharedWithMe("alice"))).toBeUndefined();
    });

    test("a rejected request does not throw or corrupt the cache", async () => {
        const { hooks, shareKeys } = await loadHooks();
        markShareViewedService.mockRejectedValue(new Error("not found"));
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(shareKeys.sharedWithMe("alice"), [item("s1")]);

        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const { result } = renderHook(() => hooks.useMarkShareViewed(), { wrapper });
        result.current.mutate("s1");

        await waitFor(() => expect(result.current.isError).toBe(true));
        expect(client.getQueryData<SharedWithMeItem[]>(shareKeys.sharedWithMe("alice"))![0].viewedAt).toBeNull();
    });
});

describe("useUpdateShareSnapshot", () => {
    test("moves the cutoff with one call and marks the owner's link and the shared view stale", async () => {
        updateShareSnapshotService.mockResolvedValue({ snapshotTime: "2024-02-01T00:00:00.000Z" });
        const { hooks, shareKeys } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(shareKeys.link("session-1"), { id: "s1", hasUnsharedMessages: true });
        client.setQueryData(shareKeys.view("s1"), { id: "s1", hasUnsharedMessages: true });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const { result } = renderHook(() => hooks.useUpdateShareSnapshot(), { wrapper });

        result.current.mutate({ shareId: "s1" });
        await waitFor(() => expect(result.current.isSuccess).toBe(true));

        expect(updateShareSnapshotService).toHaveBeenCalledTimes(1);
        expect(updateShareSnapshotService).toHaveBeenCalledWith("s1", undefined);
        expect(client.getQueryState(shareKeys.link("session-1"))?.isInvalidated).toBe(true);
        expect(client.getQueryState(shareKeys.view("s1"))?.isInvalidated).toBe(true);
    });
});

describe("reads that a revoke must not leave behind", () => {
    test("shared with me asks the server again each time a list mounts", async () => {
        const { hooks } = await loadHooks();
        listSharedWithMeService.mockResolvedValueOnce([item("s1")]).mockResolvedValueOnce([]);
        const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 5 * 60 * 1000 } } });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const first = renderHook(() => hooks.useSharedWithMe(), { wrapper });
        await waitFor(() => expect(first.result.current.data).toEqual([item("s1")]));
        first.unmount();

        const second = renderHook(() => hooks.useSharedWithMe(), { wrapper });

        await waitFor(() => expect(second.result.current.data).toEqual([]));
        expect(listSharedWithMeService).toHaveBeenCalledTimes(2);
    });

    test("a shared chat closed and opened again shows nothing until the server answers", async () => {
        const { hooks, shareKeys } = await loadHooks();
        viewSharedSessionService.mockResolvedValueOnce({ id: "s1" }).mockReturnValueOnce(new Promise(() => {}));
        const client = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 5 * 60 * 1000 } } });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const first = renderHook(() => hooks.useSharedSessionView("s1"), { wrapper });
        await waitFor(() => expect(first.result.current.data).toEqual({ id: "s1" }));
        first.unmount();
        await waitFor(() => expect(client.getQueryState(shareKeys.view("s1"))).toBeUndefined());

        const second = renderHook(() => hooks.useSharedSessionView("s1"), { wrapper });

        expect(second.result.current.data).toBeUndefined();
        expect(second.result.current.isLoading).toBe(true);
    });
});

describe("useShareUsers", () => {
    test("asks for nothing until there is a share", async () => {
        const { hooks } = await loadHooks();
        getShareUsersService.mockResolvedValue({ users: [] });
        const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const { result, rerender } = renderHook(({ shareId }: { shareId?: string }) => hooks.useShareUsers(shareId), { wrapper, initialProps: {} });

        expect(result.current.fetchStatus).toBe("idle");
        expect(getShareUsersService).not.toHaveBeenCalled();

        rerender({ shareId: "s1" });

        await waitFor(() => expect(result.current.data).toEqual({ users: [] }));
        expect(getShareUsersService).toHaveBeenCalledWith("s1");
    });
});

describe("useUpdateShareGeneralAccess", () => {
    test("writes the new access into every cached view of the share, previews included", async () => {
        updateShareLinkService.mockResolvedValue({ id: "s1", sessionId: "session-1", generalAccess: "organization" });
        const { hooks, shareKeys } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(shareKeys.viewAs("s1", null), { id: "s1", generalAccess: "invited" });
        client.setQueryData(shareKeys.viewAs("s1", "invitee-1"), { id: "s1", generalAccess: "invited" });
        client.setQueryData(shareKeys.viewAs("s2", null), { id: "s2", generalAccess: "invited" });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const { result } = renderHook(() => hooks.useUpdateShareGeneralAccess(), { wrapper });

        result.current.mutate({ shareId: "s1", generalAccess: "organization" });
        await waitFor(() => expect(result.current.isSuccess).toBe(true));

        expect(client.getQueryData(shareKeys.viewAs("s1", null))).toEqual({ id: "s1", generalAccess: "organization" });
        expect(client.getQueryData(shareKeys.viewAs("s1", "invitee-1"))).toEqual({ id: "s1", generalAccess: "organization" });
        expect(client.getQueryData(shareKeys.viewAs("s2", null))).toEqual({ id: "s2", generalAccess: "invited" });
    });
});

describe("share changes that can change a chat's share scope", () => {
    const sharedLink = { id: "s1", sessionId: "session-1", generalAccess: "organization" };
    const cases = [
        { hook: "useCreateShareLink", variables: { sessionId: "session-1" } },
        { hook: "useUpdateShareLink", variables: { shareId: "s1", options: { generalAccess: "organization" } } },
        { hook: "useUpdateShareGeneralAccess", variables: { shareId: "s1", generalAccess: "organization" } },
        { hook: "useAddShareUsers", variables: { shareId: "s1", data: { shares: [{ userEmail: "viewer@example.com", accessLevel: "resource_viewer" }] } } },
        { hook: "useDeleteShareUsers", variables: { shareId: "s1", data: { userEmails: ["viewer@example.com"] } } },
    ] as const;

    test.each(cases)("$hook marks the session lists stale so their share icons refresh", async ({ hook, variables }) => {
        for (const service of [createShareLinkService, updateShareLinkService, addShareUsersService, deleteShareUsersService]) {
            service.mockResolvedValue(sharedLink);
        }
        const { hooks } = await loadHooks();
        const { sessionKeys } = await import("@/api/sessions/keys");
        const client = new QueryClient({ defaultOptions: { mutations: { retry: false } } });
        client.setQueryData(sessionKeys.recent("alice", 20), []);
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        const { result } = renderHook(() => (hooks[hook] as () => { mutate: (v: unknown) => void; isSuccess: boolean })(), { wrapper });

        result.current.mutate(variables);
        await waitFor(() => expect(result.current.isSuccess).toBe(true));

        expect(client.getQueryState(sessionKeys.recent("alice", 20))?.isInvalidated).toBe(true);
    });
});

describe("useSessionShareScope", () => {
    const invitedLink = { id: "share-1", sessionId: "session-1", generalAccess: "invited" };

    async function renderScope() {
        const { hooks } = await loadHooks();
        const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
        const wrapper = ({ children }: { children: React.ReactNode }) => React.createElement(QueryClientProvider, { client }, children);
        return renderHook(() => hooks.useSessionShareScope("session-1"), { wrapper });
    }

    beforeEach(() => {
        getShareLinkForSessionService.mockReset();
        getShareUsersService.mockReset();
    });

    test("is unknown, not private, until the people with access load", async () => {
        getShareLinkForSessionService.mockResolvedValue(invitedLink);
        getShareUsersService.mockReturnValue(new Promise(() => {}));

        const { result } = await renderScope();

        await waitFor(() => expect(getShareUsersService).toHaveBeenCalledWith("share-1"));
        expect(result.current.data).toBeNull();
        expect(result.current.isLoading).toBe(true);
    });

    test("stays unknown when the people with access cannot be read", async () => {
        getShareLinkForSessionService.mockResolvedValue(invitedLink);
        getShareUsersService.mockRejectedValue(Object.assign(new Error("Forbidden"), { status: 403 }));

        const { result } = await renderScope();

        await waitFor(() => expect(result.current.error).toBeTruthy());
        expect(result.current.data).toBeNull();
    });

    test("refetch asks again for both the link and its people", async () => {
        getShareLinkForSessionService.mockResolvedValue(invitedLink);
        getShareUsersService.mockResolvedValue({ id: "share-1", ownerEmail: "owner@example.com", canManage: true, generalAccess: "invited", users: [{ userEmail: "viewer@example.com" }] });

        const { result } = await renderScope();
        await waitFor(() => expect(result.current.data).toBe("invited"));

        await result.current.refetch();

        expect(getShareLinkForSessionService).toHaveBeenCalledTimes(2);
        expect(getShareUsersService).toHaveBeenCalledTimes(2);
    });

    test("refetch without a link asks only for the link", async () => {
        getShareLinkForSessionService.mockResolvedValue(null);

        const { result } = await renderScope();
        await waitFor(() => expect(result.current.data).toBe("private"));

        await result.current.refetch();

        expect(getShareLinkForSessionService).toHaveBeenCalledTimes(2);
        expect(getShareUsersService).not.toHaveBeenCalled();
    });
});
