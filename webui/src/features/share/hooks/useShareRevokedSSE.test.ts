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

    const { useShareRevokedSSE } = await import("./useShareRevokedSSE");
    renderHook(() => useShareRevokedSSE(shareId, revocationId));
}

const fire = (data: string) => {
    const subscription = subscriptions.at(-1);
    if (!subscription) throw new Error("no chat_shared subscription");
    subscription.onMessage({ data } as MessageEvent);
};

beforeEach(() => {
    vi.clearAllMocks();
});

describe("useShareRevokedSSE", () => {
    test("listens for chat_shared on the notification stream", async () => {
        await loadHook("sh-1");

        expect(subscriptions.at(-1)).toMatchObject({ endpoint: "/api/v1/sse/notifications", eventType: "chat_shared" });
    });

    test("reloads the open chat when the viewer loses access to it", async () => {
        await loadHook("sh-1");

        fire(JSON.stringify({ shareId: "sh-1", reason: "revoked" }));

        expect(invalidateQueries.mock.calls).toEqual([[{ queryKey: ["shares", "view", "sh-1"], refetchType: "all" }]]);
    });

    test("reloads the open chat when its organization-wide link is revoked", async () => {
        await loadHook("sh-1", "rev-1");

        fire(JSON.stringify({ revocationId: "rev-1", reason: "revoked" }));

        expect(invalidateQueries.mock.calls).toEqual([[{ queryKey: ["shares", "view", "sh-1"], refetchType: "all" }]]);
    });

    test.each([
        ["another chat is revoked", JSON.stringify({ shareId: "sh-2", reason: "revoked" })],
        ["another organization-wide link is revoked", JSON.stringify({ revocationId: "rev-2", reason: "revoked" })],
        ["the open chat is shared again", JSON.stringify({ shareId: "sh-1", reason: "shared" })],
        ["the payload is malformed", "{not json"],
    ])("leaves the open chat alone when %s", async (_name, data) => {
        await loadHook("sh-1", "rev-1");

        fire(data);

        expect(invalidateQueries).not.toHaveBeenCalled();
    });

    test("ignores an organization-wide revoke before the chat has loaded", async () => {
        await loadHook("sh-1");

        fire(JSON.stringify({ reason: "revoked" }));

        expect(invalidateQueries).not.toHaveBeenCalled();
    });

    test("does not connect without a chat to watch", async () => {
        await loadHook("");

        expect(subscriptions.at(-1)?.endpoint).toBe("");
    });
});
