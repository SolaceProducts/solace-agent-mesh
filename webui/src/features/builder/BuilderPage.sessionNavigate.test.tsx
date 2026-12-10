// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import type { ChatContextValue } from "@/providers/contexts/ChatContext";

class ResizeObserverStub {
    observe() {}
    unobserve() {}
    disconnect() {}
}
(globalThis as unknown as { ResizeObserver: unknown }).ResizeObserver = ResizeObserverStub;

const BUILD_SESSION = "3f2b8c1e-8a4d-4f6b-9c2a-1d2e3f4a5b6c";
const OTHER_BUILD_SESSION = "7c1d2e3f-4a5b-4c6d-8e7f-9a0b1c2d3e4f";
const TEST_SESSION = "test-session";
const PARENT_BUILD_SESSION = "parent-build-session";
const emptyPage = { data: [], meta: { pagination: { pageNumber: 1, pageSize: 0, count: 0, totalPages: 1, nextPage: null } } };

let requests: string[] = [];
const server = setupServer(
    http.get("*/api/v1/agentCards", () => HttpResponse.json({ data: [] })),
    http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json(emptyPage)),
    http.get("*/api/internal/platform/builder/test-agents/lookup", () => HttpResponse.json({ builderSessionId: PARENT_BUILD_SESSION, componentName: "TideAgent", componentKind: "agent" })),
    http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, agentId: params.id === TEST_SESSION ? "agent_test" : "Builder" })),
    http.get("*/api/v1/artifacts/:id", () => HttpResponse.json(emptyPage))
);
server.events.on("request:start", ({ request }) => {
    requests.push(new URL(request.url).pathname);
});

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterAll(() => server.close());

let handleSwitchSession: ReturnType<typeof vi.fn>;
let openSessionFromRoute: ReturnType<typeof vi.fn>;
let navigateSpy: ReturnType<typeof vi.fn<(path: string) => void>>;
let addNotification: ReturnType<typeof vi.fn>;

beforeEach(() => {
    sessionStorage.clear();
    requests = [];
    handleSwitchSession = vi.fn().mockResolvedValue(true);
    openSessionFromRoute = vi.fn().mockResolvedValue("opened");
    navigateSpy = vi.fn();
    addNotification = vi.fn();
});

afterEach(() => {
    server.resetHandlers();
    vi.restoreAllMocks();
    sessionStorage.clear();
    window.location.hash = "";
});

const BUILDER_TEST_TIMEOUT_MS = 20_000;
const waitLong = { timeout: 15_000 };
const settle = () => new Promise(resolve => setTimeout(resolve, 150));

async function renderBuilderWithRedirector(initialPath = "/builder") {
    window.location.hash = `#${initialPath}`;
    vi.resetModules();
    const { BuilderPage } = await import("./BuilderPage");
    const { BuilderSessionRedirector } = await import("@/providers/builder/BuilderEffects");
    const { StoryProvider } = await import("@/testing/providers/StoryProvider");
    const chatContext = {
        sessionId: "",
        handleSwitchSession,
        openSessionFromRoute,
        verifySessionForRoute: vi.fn().mockResolvedValue(true),
        handleNewSession: vi.fn().mockResolvedValue(undefined),
        addNotification,
        setSelectedAgentName: vi.fn(),
        handleSubmit: vi.fn(),
    } as unknown as Partial<ChatContextValue>;
    render(
        <MemoryRouter initialEntries={[initialPath]}>
            <StoryProvider chatContextValues={chatContext}>
                <BuilderSessionRedirector navigate={navigateSpy} />
                <Routes>
                    <Route path="/builder/:sessionId?" element={<BuilderPage />} />
                </Routes>
            </StoryProvider>
        </MemoryRouter>
    );
    await waitFor(() => expect(requests).toContain("/api/v1/agentCards"), waitLong);
    await settle();
}

function clickSidebarSession(detail: { sessionId: string; route: string; agentId: string; isEphemeralTest: boolean }) {
    window.dispatchEvent(new CustomEvent("agent-session-navigate", { detail }));
}

describe("Builder sidebar session click", { timeout: BUILDER_TEST_TIMEOUT_MS }, () => {
    test("navigates to the Builder session's own URL instead of switching in place", async () => {
        await renderBuilderWithRedirector();

        clickSidebarSession({ sessionId: BUILD_SESSION, route: "/builder", agentId: "Builder", isEphemeralTest: false });

        expect(navigateSpy).toHaveBeenCalledWith(`/builder/${BUILD_SESSION}`);
        await settle();
        expect(handleSwitchSession).not.toHaveBeenCalled();
    });

    test("navigates once for each click on a different Builder session", async () => {
        await renderBuilderWithRedirector();

        clickSidebarSession({ sessionId: BUILD_SESSION, route: "/builder", agentId: "Builder", isEphemeralTest: false });
        clickSidebarSession({ sessionId: OTHER_BUILD_SESSION, route: "/builder", agentId: "Builder", isEphemeralTest: false });

        expect(navigateSpy.mock.calls.map(call => call[0])).toEqual([`/builder/${BUILD_SESSION}`, `/builder/${OTHER_BUILD_SESSION}`]);
    });

    test("opens the parent build session of an ephemeral test session, never the test session itself", async () => {
        await renderBuilderWithRedirector();

        clickSidebarSession({ sessionId: TEST_SESSION, route: "/builder", agentId: "agent_test", isEphemeralTest: true });

        await waitFor(() => expect(handleSwitchSession).toHaveBeenCalledWith(PARENT_BUILD_SESSION), waitLong);
        await settle();
        expect(handleSwitchSession).not.toHaveBeenCalledWith(TEST_SESSION);
    });
});

describe("Builder session opened by URL", { timeout: BUILDER_TEST_TIMEOUT_MS }, () => {
    test("opens the session named in the URL as a Builder session", async () => {
        await renderBuilderWithRedirector(`/builder/${BUILD_SESSION}`);

        await waitFor(() => expect(openSessionFromRoute).toHaveBeenCalledWith(BUILD_SESSION, "builder"), waitLong);
        expect(openSessionFromRoute).toHaveBeenCalledTimes(1);
    });

    test("a session id that cannot be opened shows the not-found toast", async () => {
        openSessionFromRoute = vi.fn().mockResolvedValue("rejected");

        await renderBuilderWithRedirector(`/builder/${BUILD_SESSION}`);

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("This chat doesn't exist or you don't have access to it.", "warning"), waitLong);
    });

    test("a non-UUID session id is rejected before any request", async () => {
        await renderBuilderWithRedirector("/builder/not-a-session");

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("This chat doesn't exist or you don't have access to it.", "warning"), waitLong);
        expect(openSessionFromRoute).not.toHaveBeenCalled();
        expect(requests.some(path => path.includes("not-a-session"))).toBe(false);
    });
});
