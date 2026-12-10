// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient } from "@tanstack/react-query";
import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

const invalidateQueries = vi.fn();
const subscriptions: { endpoint: string; eventType: string; onMessage: (event: MessageEvent) => void }[] = [];

async function loadHook(shareId: string, revocationId?: string) {
    vi.resetModules();
    subscriptions.length = 0;

    vi.doMock("@/providers/SSEProvider", () => ({
        useSSESubscription: (options: { endpoint: string; eventType: string; onMessage: (event: MessageEvent) => void }) => {
            subscriptions.push(options);
            return { isConnected: true };
        },
    }));

    vi.doMock("@tanstack/react-query", async importOriginal => {
        const actual = (await importOriginal()) as Record<string, unknown>;
        return { ...actual, useQueryClient: () => ({ invalidateQueries }) as unknown as QueryClient };
    });

    const { useArtifactShareRevokedSSE } = await import("./useArtifactShareRevokedSSE");
    renderHook(() => useArtifactShareRevokedSSE(shareId, revocationId));
}

const fire = (data: string) => {
    const subscription = subscriptions.at(-1);
    if (!subscription) throw new Error("no artifact_shared subscription");
    subscription.onMessage({ data } as MessageEvent);
};

const REFETCH_THIS_SHARE = [[{ queryKey: ["artifactShares", "detail", "sh-1"], refetchType: "all" }], [{ queryKey: ["artifactShares", "sharedWithMe"] }]];

beforeEach(() => {
    vi.clearAllMocks();
});

describe("useArtifactShareRevokedSSE", () => {
    test("listens for artifact_shared on the notification stream", async () => {
        await loadHook("sh-1");

        expect(subscriptions.at(-1)).toMatchObject({ endpoint: "/api/v1/sse/notifications", eventType: "artifact_shared" });
    });

    test("reloads the open page when the viewer loses access to it", async () => {
        await loadHook("sh-1");

        fire(JSON.stringify({ shareId: "sh-1", reason: "revoked" }));

        expect(invalidateQueries.mock.calls).toEqual(REFETCH_THIS_SHARE);
    });

    test("refreshes the shared-with-me list when a matching revoke arrives", async () => {
        await loadHook("sh-1");

        fire(JSON.stringify({ shareId: "sh-1", reason: "revoked" }));

        expect(invalidateQueries).toHaveBeenCalledWith({ queryKey: ["artifactShares", "sharedWithMe"] });
    });

    test("reloads the open page when its organization-wide link is narrowed or deleted", async () => {
        await loadHook("sh-1", "rev-1");

        fire(JSON.stringify({ revocationId: "rev-1", reason: "revoked" }));

        expect(invalidateQueries.mock.calls).toEqual(REFETCH_THIS_SHARE);
    });

    test.each([
        ["another share is revoked", JSON.stringify({ shareId: "sh-2", reason: "revoked" })],
        ["another organization-wide link is revoked", JSON.stringify({ revocationId: "rev-2", reason: "revoked" })],
        ["the open share is shared again", JSON.stringify({ shareId: "sh-1", reason: "shared" })],
        ["the event has no reason", JSON.stringify({ shareId: "sh-1" })],
        ["the payload is malformed", "{not json"],
    ])("leaves the open page alone when %s", async (_name, data) => {
        await loadHook("sh-1", "rev-1");

        fire(data);

        expect(invalidateQueries).not.toHaveBeenCalled();
    });

    test("ignores an organization-wide revoke before the page has loaded its revocation id", async () => {
        await loadHook("sh-1");

        fire(JSON.stringify({ reason: "revoked" }));

        expect(invalidateQueries).not.toHaveBeenCalled();
    });

    test("does not connect without a share to watch and ignores events", async () => {
        await loadHook("");

        expect(subscriptions.at(-1)?.endpoint).toBe("");
        fire(JSON.stringify({ shareId: "", reason: "revoked" }));
        expect(invalidateQueries).not.toHaveBeenCalled();
    });
});
