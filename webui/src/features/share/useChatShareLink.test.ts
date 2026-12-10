// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { createElement } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { shareKeys } from "@/api/share";

import { PRIVATE_LINK_COPIED_MESSAGE } from "@/common/share/generalAccess";

import type { SharedLinkUserInfo, ShareLink } from "@/types/share";

import { useChatShareLink } from "./useChatShareLink";

const clipboard = vi.hoisted(() => ({
    copyToClipboard: vi.fn(async (_text: string) => true),
    copyDeferredToClipboard: vi.fn(async (textPromise: Promise<string>) => {
        await textPromise;
        return true;
    }),
}));

vi.mock("@/utils/clipboard", () => clipboard);

const SESSION_ID = "session-1";
const SHARE_ID = "share-1";
const SHARE_URL = `https://example.com/#/share/${SHARE_ID}`;

const linkPayload: ShareLink = {
    id: SHARE_ID,
    sessionId: SESSION_ID,
    title: "Test",
    isPublic: false,
    requireAuthentication: true,
    allowedDomains: [],
    accessType: "authenticated",
    generalAccess: "invited",
    shareUrl: SHARE_URL,
    createdAt: "2024-01-01T00:00:00.000Z",
    snapshotTime: "2024-01-01T00:00:00.000Z",
};

let linkExists = false;
let linkRequestHangs = false;
let linkRequestFails = false;
let usersRequestFails = false;
let postShouldFail = false;
let patchShouldFail = false;
let deleteShouldFail = false;
let linkPayloadAccess: ShareLink["generalAccess"] = "invited";
let deleteLinkCalls = 0;
let shareUsers: SharedLinkUserInfo[] = [];
const postBodies: unknown[] = [];
const patchBodies: unknown[] = [];

const server = setupServer(
    http.get("*/api/v1/share/link/:sessionId", () =>
        linkRequestFails
            ? HttpResponse.json({ message: "boom" }, { status: 500 })
            : linkRequestHangs
              ? new Promise<never>(() => {})
              : linkExists
                ? HttpResponse.json({ ...linkPayload, generalAccess: linkPayloadAccess })
                : new HttpResponse(null, { status: 404 })
    ),
    http.get("*/api/v1/share/:shareId/users", () => (usersRequestFails ? HttpResponse.json({ message: "forbidden" }, { status: 403 }) : HttpResponse.json({ users: shareUsers, generalAccess: linkPayloadAccess, ownerEmail: "owner@example.com" }))),
    http.post("*/api/v1/share/:sessionId", async ({ request }) => {
        if (postShouldFail) return HttpResponse.json({ message: "boom" }, { status: 500 });
        postBodies.push(await request.json());
        linkExists = true;
        return HttpResponse.json(linkPayload);
    }),
    http.patch("*/api/v1/share/:shareId", async ({ request }) => {
        if (patchShouldFail) return HttpResponse.json({ message: "nope" }, { status: 400 });
        const body = (await request.json()) as { generalAccess: string };
        patchBodies.push(body);
        return HttpResponse.json({ ...linkPayload, generalAccess: body.generalAccess });
    }),
    http.delete("*/api/v1/share/:shareId", () => {
        if (deleteShouldFail) return HttpResponse.json({ message: "locked" }, { status: 500 });
        deleteLinkCalls += 1;
        linkExists = false;
        return new HttpResponse(null, { status: 204 });
    })
);

function setup(isOpen = true) {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    const onNotify = vi.fn();
    const view = renderHook(({ open }) => useChatShareLink({ sessionId: SESSION_ID, isOpen: open, onNotify }), {
        initialProps: { open: isOpen },
        wrapper: ({ children }: { children: ReactNode }) => createElement(QueryClientProvider, { client }, children),
    });
    return { ...view, onNotify, client };
}

describe("useChatShareLink", () => {
    beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
    afterEach(() => server.resetHandlers());
    afterAll(() => server.close());

    beforeEach(() => {
        linkExists = false;
        linkRequestHangs = false;
        linkRequestFails = false;
        usersRequestFails = false;
        postShouldFail = false;
        patchShouldFail = false;
        deleteShouldFail = false;
        linkPayloadAccess = "invited";
        shareUsers = [];
        deleteLinkCalls = 0;
        postBodies.length = 0;
        patchBodies.length = 0;
        vi.clearAllMocks();
    });

    test("copying before a link exists creates an invited-only link and copies it", async () => {
        const { result, onNotify, client } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        await act(async () => {
            await result.current.copyLink("private");
        });

        expect(postBodies).toEqual([{ generalAccess: "invited" }]);
        expect(clipboard.copyDeferredToClipboard).toHaveBeenCalledTimes(1);
        expect(onNotify).toHaveBeenCalledWith(PRIVATE_LINK_COPIED_MESSAGE, "info");
        expect(result.current.copied).toBe(true);
        expect(client.getQueryData(shareKeys.link(SESSION_ID))).toEqual(linkPayload);
    });

    test("falls back to a plain copy when the deferred clipboard write is unavailable", async () => {
        clipboard.copyDeferredToClipboard.mockResolvedValueOnce(false);
        const { result } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        await act(async () => {
            await result.current.copyLink("private");
        });

        expect(clipboard.copyToClipboard).toHaveBeenCalledWith(SHARE_URL);
        expect(result.current.copied).toBe(true);
    });

    test("reports a failure to create the link when copying", async () => {
        postShouldFail = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        await act(async () => {
            await result.current.copyLink("private");
        });

        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't create the share link/), "warning");
        expect(result.current.copied).toBe(false);
    });

    test("copying a link nobody else can open says it is private", async () => {
        linkExists = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            await result.current.copyLink("private");
        });

        expect(clipboard.copyToClipboard).toHaveBeenCalledWith(SHARE_URL);
        expect(onNotify).toHaveBeenCalledWith(PRIVATE_LINK_COPIED_MESSAGE, "info");
        expect(result.current.copied).toBe(true);
    });

    test("copying an existing link copies its url without creating another", async () => {
        linkExists = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            await result.current.copyLink("invited");
        });

        expect(postBodies).toHaveLength(0);
        expect(clipboard.copyToClipboard).toHaveBeenCalledWith(SHARE_URL);
        expect(onNotify).toHaveBeenCalledWith("Link copied", "success");
    });

    test("reports a clipboard failure without marking the link copied", async () => {
        linkExists = true;
        clipboard.copyToClipboard.mockResolvedValueOnce(false);
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            await result.current.copyLink("invited");
        });

        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/clipboard/i), "warning");
        expect(result.current.copied).toBe(false);
    });

    test("choosing anyone in your organization before a link exists creates the link with that access", async () => {
        const { result, onNotify, client } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        let changed = false;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(true);
        expect(postBodies).toEqual([{ generalAccess: "organization" }]);
        expect(patchBodies).toEqual([]);
        expect(onNotify).toHaveBeenCalledWith("Anyone in your organization with the link can view now", "success");
        expect(client.getQueryData(shareKeys.link(SESSION_ID))).toEqual(linkPayload);
    });

    test("choosing only people invited before a link exists creates nothing", async () => {
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        let changed = false;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("invited");
        });

        expect(changed).toBe(true);
        expect(postBodies).toEqual([]);
        expect(onNotify).not.toHaveBeenCalled();
    });

    test("a failed switch to anyone in your organization before a link exists is reported", async () => {
        postShouldFail = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        let changed = true;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(result.current.shareLink).toBeNull();
        expect(result.current.generalAccess).toBe("invited");
        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't change general access/), "warning");
    });

    test("changing general access on an existing link patches it and updates the cache", async () => {
        linkExists = true;
        const { result, onNotify, client } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            await result.current.changeGeneralAccess("organization");
        });

        expect(postBodies).toEqual([]);
        expect(patchBodies).toEqual([{ generalAccess: "organization" }]);
        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/organization/), "success");
        expect(client.getQueryData<ShareLink>(shareKeys.link(SESSION_ID))?.generalAccess).toBe("organization");
    });

    test("a rejected general access change is reported and returns false", async () => {
        linkExists = true;
        patchShouldFail = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let changed = true;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't change general access/), "warning");
    });

    test("ensureLink reports a creation failure and returns null", async () => {
        postShouldFail = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));

        let link: ShareLink | null = linkPayload;
        await act(async () => {
            link = await result.current.ensureLink();
        });

        expect(link).toBeNull();
        expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't create the share link/), "warning");
    });

    test("copying or changing access before the link has loaded does nothing", async () => {
        linkRequestHangs = true;
        const { result, onNotify } = setup();
        expect(result.current.isLoading).toBe(true);

        let changed = true;
        await act(async () => {
            await result.current.copyLink("private");
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(postBodies).toEqual([]);
        expect(patchBodies).toEqual([]);
        expect(clipboard.copyToClipboard).not.toHaveBeenCalled();
        expect(clipboard.copyDeferredToClipboard).not.toHaveBeenCalled();
        expect(onNotify).not.toHaveBeenCalled();
    });

    test("copying or changing access after the link failed to load does nothing", async () => {
        linkRequestFails = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.loadFailed).toBe(true));

        let changed = true;
        await act(async () => {
            await result.current.copyLink("private");
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(postBodies).toEqual([]);
        expect(clipboard.copyDeferredToClipboard).not.toHaveBeenCalled();
        expect(onNotify).not.toHaveBeenCalled();
    });

    test("copying or changing access after the people with access failed to load does nothing", async () => {
        linkExists = true;
        usersRequestFails = true;
        const { result, onNotify } = setup();
        await waitFor(() => expect(result.current.loadFailed).toBe(true));

        let changed = true;
        await act(async () => {
            await result.current.copyLink("invited");
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(result.current.isAccessKnown).toBe(false);
        expect(patchBodies).toEqual([]);
        expect(clipboard.copyToClipboard).not.toHaveBeenCalled();
        expect(onNotify).not.toHaveBeenCalled();
    });

    test("reopening the dialog asks for the people with access again", async () => {
        linkExists = true;
        let userRequests = 0;
        server.use(
            http.get("*/api/v1/share/:shareId/users", () => {
                userRequests += 1;
                return HttpResponse.json({ users: [], generalAccess: "invited", ownerEmail: "owner@example.com" });
            })
        );
        const { result, rerender } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));
        const before = userRequests;

        rerender({ open: false });
        rerender({ open: true });

        await waitFor(() => expect(userRequests).toBeGreaterThan(before));
    });

    test("closing the dialog never deletes a newly created link", async () => {
        const { result, rerender } = setup();
        await waitFor(() => expect(result.current.isLoading).toBe(false));
        await act(async () => {
            await result.current.ensureLink();
        });

        rerender({ open: false });

        expect(deleteLinkCalls).toBe(0);
    });
});
