// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { afterEach, describe, expect, test, vi } from "vitest";

import type { ArtifactWithSession } from "@/api/artifacts";

import { goToArtifactSession } from "./goToArtifactSession";

const ROUTES = { Builder: "/builder" };

function artifact(over: Partial<ArtifactWithSession> = {}): ArtifactWithSession {
    return { filename: "a.txt", sessionId: "s-1", sessionName: null, ...over } as ArtifactWithSession;
}

describe("goToArtifactSession", () => {
    afterEach(() => vi.restoreAllMocks());

    test("agent-owned session dispatches agent-session-navigate and does NOT open the chat", async () => {
        const openChat = vi.fn();
        const eventSpy = vi.fn();
        window.addEventListener("agent-session-navigate", eventSpy as EventListener);

        await goToArtifactSession(artifact({ sessionId: "s-builder", agentId: "Builder" }), ROUTES, { openChat, chatRoute: "/chat" });

        expect(eventSpy).toHaveBeenCalledTimes(1);
        const detail = (eventSpy.mock.calls[0][0] as CustomEvent).detail;
        expect(detail).toEqual({ sessionId: "s-builder", route: "/builder", agentId: "Builder" });
        expect(openChat).not.toHaveBeenCalled();

        window.removeEventListener("agent-session-navigate", eventSpy as EventListener);
    });

    test("non-agent artifact opens its chat", async () => {
        const openChat = vi.fn();
        const eventSpy = vi.fn();
        window.addEventListener("agent-session-navigate", eventSpy as EventListener);

        await goToArtifactSession(artifact({ sessionId: "s-plain", agentId: undefined }), ROUTES, { openChat, chatRoute: "/chat" });

        expect(openChat).toHaveBeenCalledWith("s-plain");
        expect(eventSpy).not.toHaveBeenCalled();

        window.removeEventListener("agent-session-navigate", eventSpy as EventListener);
    });

    test("an agent with no route mapping opens the chat", async () => {
        const openChat = vi.fn();

        await goToArtifactSession(artifact({ sessionId: "s-x", agentId: "agent_1234" }), ROUTES, { openChat, chatRoute: "/chat" });

        expect(openChat).toHaveBeenCalledWith("s-x");
    });

    test("opens the chat when the chat route is not the default one", async () => {
        const openChat = vi.fn();

        await goToArtifactSession(artifact({ sessionId: "s-2" }), ROUTES, { openChat, chatRoute: "/agent-mode/chat" });

        expect(openChat).toHaveBeenCalledWith("s-2");
    });
});
