// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { useQueryClient } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test } from "vitest";

import { cachedSessionAgent } from "@/api/sessions";

import { BuilderContext, type BuilderContextValue } from "@/providers/contexts/BuilderContext";
import { ChatContext } from "@/providers/contexts/ChatContext";
import { agentUIMode, type UIMode } from "@/providers/contexts/UIModeContext";

import { CHAT_NOT_FOUND_MESSAGE } from "@/utils/chatRoutes";

import type { Project } from "@/types/projects";

import { useSessionRoute } from "@/features/chat/hooks/useSessionRoute";

import { StoryProvider } from "@/testing/providers/StoryProvider";

import { ChatProvider } from "./ChatProvider";

const TARGET_SESSION_ID = "not-yet-created-session";

function paginationMeta(count: number) {
    return { pagination: { pageNumber: 1, pageSize: 100, count, totalPages: 1, nextPage: null } };
}

const server = setupServer(
    http.get("*/api/v1/sessions/:id/chatTasks", () => new HttpResponse(null, { status: 404 })),
    http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 404 })),
    http.get("*/api/v1/artifacts/:id", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
    http.get("*/api/v1/feedback", () => HttpResponse.json({ data: [], meta: paginationMeta(0) }))
);

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
beforeEach(() => localStorage.clear());
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const builderContextValue: BuilderContextValue = {
    builderMode: false,
    setBuilderMode: () => {},
    builderCreationState: { isBuilding: false, components: [], overallStatus: "idle" },
    setBuilderCreationState: () => {},
    selectedBuilderNode: null,
    setSelectedBuilderNode: () => {},
    builderTabContent: null,
};

function SwitchConsumer({ targetId = TARGET_SESSION_ID }: Readonly<{ targetId?: string }>) {
    const ctx = React.useContext(ChatContext);
    if (!ctx) return <div>no context</div>;
    return (
        <div>
            <span data-testid="session-id">{ctx.sessionId || "none"}</span>
            <span data-testid="loading">{ctx.isLoadingSession ? "loading" : "idle"}</span>
            <span data-testid="message-count">{ctx.messages.length}</span>
            <button data-testid="switch-session" onClick={() => ctx.handleSwitchSession(targetId, { allowUncreated: true })}>
                Switch Session
            </button>
        </div>
    );
}

function renderChatProvider(targetId?: string) {
    return render(
        <MemoryRouter initialEntries={["/"]}>
            <StoryProvider userContextValues={{ userHasCapability: () => false }}>
                <BuilderContext.Provider value={builderContextValue}>
                    <ChatProvider disableBuilderBridge>
                        <SwitchConsumer targetId={targetId} />
                    </ChatProvider>
                </BuilderContext.Provider>
            </StoryProvider>
        </MemoryRouter>
    );
}

describe("ChatProvider session switch to a session the Builder has not created yet", () => {
    test("switching to a not-yet-created session (metadata + chatTasks 404) does NOT surface an error dialog", async () => {
        renderChatProvider();
        fireEvent.click(screen.getByTestId("switch-session"));

        await waitFor(() => expect(screen.getByTestId("session-id")).toHaveTextContent(TARGET_SESSION_ID));
        await waitFor(() => expect(screen.getByTestId("loading")).toHaveTextContent("idle"));

        expect(screen.getByTestId("message-count")).toHaveTextContent("0");
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });

    test("a genuine server error (chatTasks 500) still surfaces the error dialog", async () => {
        server.use(http.get("*/api/v1/sessions/:id/chatTasks", () => new HttpResponse(null, { status: 500 })));

        renderChatProvider();
        fireEvent.click(screen.getByTestId("switch-session"));

        expect(await screen.findByText("Switching Chats Failed")).toBeInTheDocument();
    });
});

const REAL_SESSION_ID = "00000000-0000-4000-8000-0000000000a4";

function RouteOpenConsumer({ targetId }: Readonly<{ targetId: string }>) {
    const ctx = React.useContext(ChatContext);
    const queryClient = useQueryClient();
    const [outcome, setOutcome] = React.useState("pending");
    if (!ctx) return <div>no context</div>;
    return (
        <div>
            <span data-testid="session-id">{ctx.sessionId || "none"}</span>
            <span data-testid="outcome">{outcome}</span>
            <span data-testid="known-agent">{String(cachedSessionAgent(queryClient, targetId))}</span>
            <button data-testid="open-from-route" onClick={() => ctx.openSessionFromRoute(targetId).then(setOutcome)}>
                Open
            </button>
            <button data-testid="verify-for-route" onClick={() => ctx.verifySessionForRoute(targetId).then(ok => setOutcome(ok ? "openable" : "not-openable"))}>
                Verify
            </button>
            <button data-testid="open-builder-from-route" onClick={() => ctx.openSessionFromRoute(targetId, "builder").then(setOutcome)}>
                Open in Builder
            </button>
            <button data-testid="verify-builder-for-route" onClick={() => ctx.verifySessionForRoute(targetId, "builder").then(ok => setOutcome(ok ? "openable" : "not-openable"))}>
                Verify in Builder
            </button>
        </div>
    );
}

function renderRouteOpen(targetId: string, uiModeContextValues?: UIMode) {
    return render(
        <MemoryRouter initialEntries={["/"]}>
            <StoryProvider userContextValues={{ userHasCapability: () => false }} uiModeContextValues={uiModeContextValues}>
                <BuilderContext.Provider value={builderContextValue}>
                    <ChatProvider disableBuilderBridge>
                        <RouteOpenConsumer targetId={targetId} />
                    </ChatProvider>
                </BuilderContext.Provider>
            </StoryProvider>
        </MemoryRouter>
    );
}

describe("ChatProvider openSessionFromRoute", () => {
    test("rejects a session the server reports as missing and does not switch to it", async () => {
        renderRouteOpen("00000000-0000-4000-8000-0000000000a1");
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });

    test("rejects a session the user has no access to", async () => {
        server.use(http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 403 })));
        renderRouteOpen("00000000-0000-4000-8000-0000000000a2");
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });

    test.each([
        ["a Builder session", { agentId: "Builder" }],
        ["an ephemeral test session", { agentId: "__builder_test__", isEphemeralTest: true }],
    ])("rejects %s", async (_label, extra) => {
        server.use(http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Builder chat", createdAt: "", updatedAt: "", ...extra })));
        renderRouteOpen("00000000-0000-4000-8000-0000000000a3");
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });

    test("opens an existing chat session", async () => {
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
            http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Real chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent" }))
        );
        renderRouteOpen(REAL_SESSION_ID);
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(REAL_SESSION_ID);
    });

    test("reports a failure when the server errors", async () => {
        server.use(http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 500 })));
        renderRouteOpen("00000000-0000-4000-8000-0000000000a5");
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("failed"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(await screen.findByText("Switching Chats Failed")).toBeInTheDocument();
    });

    test("rejects an id that is not a session id without requesting it", async () => {
        const requestedUrls: string[] = [];
        server.events.on("request:start", ({ request }) => {
            requestedUrls.push(request.url);
        });
        renderRouteOpen("..%2F..%2Fadmin");
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        server.events.removeAllListeners("request:start");
        expect(requestedUrls.filter(url => url.includes("/api/v1/sessions/"))).toEqual([]);
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });

    test("encodes the session id in the URLs it requests", async () => {
        const unsafeId = "chat a/b?c";
        const encodedId = encodeURIComponent(unsafeId);
        const requestedUrls: string[] = [];
        server.events.on("request:start", ({ request }) => {
            requestedUrls.push(request.url);
        });
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
            http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Real chat", createdAt: "", updatedAt: "" }))
        );
        renderChatProvider(unsafeId);
        fireEvent.click(screen.getByTestId("switch-session"));

        await waitFor(() => expect(requestedUrls.some(url => url.includes("/chatTasks"))).toBe(true));
        server.events.removeAllListeners("request:start");
        const paths = requestedUrls.map(url => new URL(url)).map(url => url.pathname + url.search);
        expect(paths).toEqual(expect.arrayContaining([`/api/v1/sessions/${encodedId}`, `/api/v1/sessions/${encodedId}/chatTasks`, `/api/v1/feedback?sessionId=${encodedId}&pageSize=100`]));
    });
});

describe("ChatProvider opening a Builder session from its route", () => {
    const BUILDER_SESSION_ID = "00000000-0000-4000-8000-0000000000d1";
    const serveSession = (agentId: string | undefined, extra: Record<string, unknown> = {}) =>
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
            http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Build", createdAt: "", updatedAt: "", agentId, ...extra }))
        );

    test("remembers the agent of a Builder session it rejects as a chat", async () => {
        serveSession("Builder");
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(screen.getByTestId("known-agent")).toHaveTextContent("Builder");
    });

    test("forgets the remembered agent of a session the server no longer has", async () => {
        serveSession("Builder");
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("open-builder-from-route"));
        await waitFor(() => expect(screen.getByTestId("known-agent")).toHaveTextContent("Builder"));

        server.use(http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 404 })));
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("known-agent")).toHaveTextContent("undefined");
    });

    test("opens a Builder session and remembers its agent", async () => {
        serveSession("Builder");
        renderRouteOpen(BUILDER_SESSION_ID);
        expect(screen.getByTestId("known-agent")).toHaveTextContent("undefined");
        fireEvent.click(screen.getByTestId("open-builder-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(BUILDER_SESSION_ID);
        expect(screen.getByTestId("known-agent")).toHaveTextContent("Builder");
    });

    test.each([
        ["a regular chat", "OrchestratorAgent", {}],
        ["an ephemeral test session", "__builder_test__", { isEphemeralTest: true }],
    ])("rejects %s", async (_label, agentId, extra) => {
        serveSession(agentId, extra);
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("open-builder-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });

    test("keeps a session it cannot check open in the Builder when it is known to be a Builder session", async () => {
        serveSession("Builder");
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("open-builder-from-route"));
        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));

        server.use(http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 500 })));
        fireEvent.click(screen.getByTestId("verify-builder-for-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent(/^openable$/));
    });

    test("reports a session it cannot check because the server errors as not openable in the Builder", async () => {
        server.use(http.get("*/api/v1/sessions/:id", () => new HttpResponse(null, { status: 500 })));
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("verify-builder-for-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent(/^not-openable$/));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });

    test.each([
        ["a Builder session", "Builder", "openable"],
        ["a regular chat", "OrchestratorAgent", "not-openable"],
    ])("verifies %s as %s", async (_label, agentId, expected) => {
        serveSession(agentId);
        renderRouteOpen(BUILDER_SESSION_ID);
        fireEvent.click(screen.getByTestId("verify-builder-for-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent(new RegExp(`^${expected}$`)));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });
});

describe("ChatProvider openSessionFromRoute in agent mode", () => {
    const AGENT_SESSION_ID = "00000000-0000-4000-8000-0000000000b1";

    function serveSessionOwnedBy(agentId: string | null) {
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
            http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Agent chat", createdAt: "", updatedAt: "", agentId }))
        );
    }

    test("opens a chat with the pinned agent", async () => {
        serveSessionOwnedBy("Sales Agent");
        renderRouteOpen(AGENT_SESSION_ID, agentUIMode("Sales Agent"));
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(AGENT_SESSION_ID);
    });

    test.each([
        ["another agent's chat", "Support Agent"],
        ["a chat with no agent", null],
    ])("rejects %s inside a page pinned to one agent", async (_label, agentId) => {
        serveSessionOwnedBy(agentId);
        renderRouteOpen(AGENT_SESSION_ID, agentUIMode("Sales Agent"));
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
    });

    test("rejects a Builder session even when it is the pinned agent", async () => {
        serveSessionOwnedBy("Builder");
        renderRouteOpen(AGENT_SESSION_ID, agentUIMode("Builder"));
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));
    });

    test("opens any agent's chat when agent mode has no pinned agent", async () => {
        serveSessionOwnedBy("Support Agent");
        renderRouteOpen(AGENT_SESSION_ID, agentUIMode(null));
        fireEvent.click(screen.getByTestId("open-from-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));
    });
});

describe("ChatProvider verifySessionForRoute in agent mode", () => {
    const AGENT_SESSION_ID = "00000000-0000-4000-8000-0000000000b2";

    test.each([
        ["the pinned agent's chat", 200, "Sales Agent", "openable"],
        ["another agent's chat", 200, "Support Agent", "not-openable"],
        ["a missing chat", 404, null, "not-openable"],
        ["a chat it cannot check because the server errors", 500, null, "openable"],
    ])("reports %s as %s without switching to it", async (_label, status, agentId, expected) => {
        server.use(http.get("*/api/v1/sessions/:id", ({ params }) => (status === 200 ? HttpResponse.json({ id: params.id, name: "Agent chat", createdAt: "", updatedAt: "", agentId }) : new HttpResponse(null, { status }))));
        renderRouteOpen(AGENT_SESSION_ID, agentUIMode("Sales Agent"));
        fireEvent.click(screen.getByTestId("verify-for-route"));

        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent(new RegExp(`^${expected}$`)));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });
});

describe("ChatProvider drops a chat switch the user has moved on from", () => {
    const SLOW_ID = "00000000-0000-4000-8000-0000000000c1";
    const FAST_ID = "00000000-0000-4000-8000-0000000000c2";

    function SupersedeConsumer() {
        const ctx = React.useContext(ChatContext);
        const [outcomes, setOutcomes] = React.useState<Record<string, string>>({});
        if (!ctx) return <div>no context</div>;
        const record = (key: string) => (outcome: string) => setOutcomes(previous => ({ ...previous, [key]: outcome }));
        return (
            <div>
                <span data-testid="session-id">{ctx.sessionId || "none"}</span>
                <span data-testid="loading">{ctx.isLoadingSession ? "loading" : "idle"}</span>
                <span data-testid="slow-outcome">{outcomes.slow ?? "pending"}</span>
                <span data-testid="fast-outcome">{outcomes.fast ?? "pending"}</span>
                <span data-testid="switch-outcome">{outcomes.switch ?? "pending"}</span>
                <button data-testid="open-slow" onClick={() => ctx.openSessionFromRoute(SLOW_ID).then(record("slow"))}>
                    Open slow
                </button>
                <button data-testid="open-fast" onClick={() => ctx.openSessionFromRoute(FAST_ID).then(record("fast"))}>
                    Open fast
                </button>
                <button data-testid="switch-slow" onClick={() => ctx.handleSwitchSession(SLOW_ID).then(landed => record("switch")(String(landed)))}>
                    Switch slow
                </button>
                <button data-testid="new-chat" onClick={() => ctx.handleNewSession()}>
                    New chat
                </button>
            </div>
        );
    }

    function renderSupersede() {
        return render(
            <MemoryRouter initialEntries={["/"]}>
                <StoryProvider userContextValues={{ userHasCapability: () => false }}>
                    <BuilderContext.Provider value={builderContextValue}>
                        <ChatProvider disableBuilderBridge>
                            <SupersedeConsumer />
                        </ChatProvider>
                    </BuilderContext.Provider>
                </StoryProvider>
            </MemoryRouter>
        );
    }

    function holdSlowSession(slowStatus = 200) {
        let release: () => void = () => {};
        const released = new Promise<void>(resolve => (release = resolve));
        const chatTasksRequested: string[] = [];
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", ({ params }) => {
                chatTasksRequested.push(String(params.id));
                return HttpResponse.json({ data: [], meta: paginationMeta(0) });
            }),
            http.get("*/api/v1/sessions/:id", async ({ params }) => {
                if (params.id !== SLOW_ID) return HttpResponse.json({ id: params.id, name: "Fast chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent" });
                await released;
                if (slowStatus !== 200) return new HttpResponse(null, { status: slowStatus });
                return HttpResponse.json({ id: params.id, name: "Slow chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent" });
            })
        );
        return { release, chatTasksRequested };
    }

    test("a routed open that finishes after New Chat does not open the chat", async () => {
        const slow = holdSlowSession();
        renderSupersede();
        fireEvent.click(screen.getByTestId("open-slow"));
        await waitFor(() => expect(screen.getByTestId("loading")).toHaveTextContent("loading"));
        fireEvent.click(screen.getByTestId("new-chat"));
        await waitFor(() => expect(screen.getByTestId("loading")).toHaveTextContent("idle"));

        slow.release();

        await waitFor(() => expect(screen.getByTestId("slow-outcome")).toHaveTextContent("superseded"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(screen.getByTestId("loading")).toHaveTextContent("idle");
        expect(slow.chatTasksRequested).toEqual([]);
    });

    test("a slow routed open that finishes after a faster one leaves the faster chat open without loading the slow one", async () => {
        const slow = holdSlowSession();
        renderSupersede();
        fireEvent.click(screen.getByTestId("open-slow"));
        fireEvent.click(screen.getByTestId("open-fast"));
        await waitFor(() => expect(screen.getByTestId("fast-outcome")).toHaveTextContent("opened"));

        slow.release();

        await waitFor(() => expect(screen.getByTestId("slow-outcome")).toHaveTextContent("superseded"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(FAST_ID);
        expect(slow.chatTasksRequested).toEqual([FAST_ID]);
    });

    test("a routed open that errors after New Chat shows no error dialog", async () => {
        const slow = holdSlowSession(500);
        renderSupersede();
        fireEvent.click(screen.getByTestId("open-slow"));
        fireEvent.click(screen.getByTestId("new-chat"));

        slow.release();

        await waitFor(() => expect(screen.getByTestId("slow-outcome")).toHaveTextContent("superseded"));
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });

    test("a sidebar switch that finishes after New Chat reports it did not land", async () => {
        const slow = holdSlowSession();
        renderSupersede();
        fireEvent.click(screen.getByTestId("switch-slow"));
        fireEvent.click(screen.getByTestId("new-chat"));

        slow.release();

        await waitFor(() => expect(screen.getByTestId("switch-outcome")).toHaveTextContent("false"));
        expect(screen.getByTestId("session-id")).toHaveTextContent("none");
        expect(slow.chatTasksRequested).toEqual([]);
    });

    test("a sidebar switch that errors after New Chat shows no error dialog", async () => {
        const slow = holdSlowSession(500);
        renderSupersede();
        fireEvent.click(screen.getByTestId("switch-slow"));
        fireEvent.click(screen.getByTestId("new-chat"));

        slow.release();

        await waitFor(() => expect(screen.getByTestId("switch-outcome")).toHaveTextContent("false"));
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });
});

describe("ChatProvider switch to a chat that is gone, from outside a link", () => {
    const OPEN_ID = "00000000-0000-4000-8000-0000000000d1";
    const GONE_ID = "00000000-0000-4000-8000-0000000000d2";

    function GoneSwitchConsumer() {
        useSessionRoute();
        const ctx = React.useContext(ChatContext);
        const location = useLocation();
        const [landed, setLanded] = React.useState("pending");
        if (!ctx) return <div>no context</div>;
        return (
            <div>
                <span data-testid="session-id">{ctx.sessionId || "none"}</span>
                <span data-testid="loading">{ctx.isLoadingSession ? "loading" : "idle"}</span>
                <span data-testid="path">{location.pathname}</span>
                <span data-testid="landed">{landed}</span>
                <ul>
                    {ctx.notifications.map(n => (
                        <li key={n.id} data-testid="toast" data-type={n.type}>
                            {n.message}
                        </li>
                    ))}
                </ul>
                <button data-testid="open-existing" onClick={() => ctx.handleSwitchSession(OPEN_ID)}>
                    Open existing
                </button>
                <button data-testid="switch-gone" onClick={() => ctx.handleSwitchSession(GONE_ID).then(result => setLanded(String(result)))}>
                    Switch gone
                </button>
            </div>
        );
    }

    function serveGoneSession(goneStatus: number) {
        server.use(
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) })),
            http.get("*/api/v1/sessions/:id", ({ params }) => {
                if (params.id === GONE_ID) return new HttpResponse(null, { status: goneStatus });
                return HttpResponse.json({ id: params.id, name: "Open chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent" });
            })
        );
    }

    function renderGoneSwitch() {
        return render(
            <MemoryRouter initialEntries={["/chat"]}>
                <StoryProvider userContextValues={{ userHasCapability: () => false }}>
                    <BuilderContext.Provider value={builderContextValue}>
                        <ChatProvider disableBuilderBridge>
                            <Routes>
                                <Route path="/chat/:sessionId?" element={<GoneSwitchConsumer />} />
                            </Routes>
                        </ChatProvider>
                    </BuilderContext.Provider>
                </StoryProvider>
            </MemoryRouter>
        );
    }

    async function openExistingChat() {
        fireEvent.click(screen.getByTestId("open-existing"));
        await waitFor(() => expect(screen.getByTestId("path")).toHaveTextContent(`/chat/${OPEN_ID}`));
        await waitFor(() => expect(screen.getByTestId("loading")).toHaveTextContent("idle"));
    }

    test.each([
        ["missing", 404],
        ["forbidden", 403],
    ])("a %s chat shows the not-found toast once and leaves the open chat and its URL alone", async (_label, status) => {
        serveGoneSession(status);
        renderGoneSwitch();
        await openExistingChat();

        fireEvent.click(screen.getByTestId("switch-gone"));

        await waitFor(() => expect(screen.getByTestId("landed")).toHaveTextContent("false"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(OPEN_ID);
        expect(screen.getByTestId("path")).toHaveTextContent(`/chat/${OPEN_ID}`);
        expect(screen.getByTestId("loading")).toHaveTextContent("idle");
        const toasts = screen.getAllByTestId("toast");
        expect(toasts).toHaveLength(1);
        expect(toasts[0]).toHaveTextContent(CHAT_NOT_FOUND_MESSAGE);
        expect(toasts[0]).toHaveAttribute("data-type", "warning");
        expect(screen.queryByText("Switching Chats Failed")).not.toBeInTheDocument();
    });

    test("a server error still shows the error dialog and no toast", async () => {
        serveGoneSession(500);
        renderGoneSwitch();
        await openExistingChat();

        fireEvent.click(screen.getByTestId("switch-gone"));

        expect(await screen.findByText("Switching Chats Failed")).toBeInTheDocument();
        expect(screen.getByTestId("landed")).toHaveTextContent("false");
        expect(screen.getByTestId("session-id")).toHaveTextContent(OPEN_ID);
        expect(screen.queryAllByTestId("toast")).toHaveLength(0);
    });

    test("a routed open of a missing chat adds no toast of its own", async () => {
        serveGoneSession(404);
        let outcome = "";
        function RoutedConsumer() {
            const ctx = React.useContext(ChatContext);
            if (!ctx) return <div>no context</div>;
            return (
                <div>
                    <span data-testid="toast-count">{ctx.notifications.length}</span>
                    <button
                        data-testid="open-routed"
                        onClick={() =>
                            ctx.openSessionFromRoute(GONE_ID).then(result => {
                                outcome = result;
                            })
                        }
                    />
                </div>
            );
        }
        render(
            <MemoryRouter initialEntries={["/"]}>
                <StoryProvider userContextValues={{ userHasCapability: () => false }}>
                    <BuilderContext.Provider value={builderContextValue}>
                        <ChatProvider disableBuilderBridge>
                            <RoutedConsumer />
                        </ChatProvider>
                    </BuilderContext.Provider>
                </StoryProvider>
            </MemoryRouter>
        );

        fireEvent.click(screen.getByTestId("open-routed"));

        await waitFor(() => expect(outcome).toBe("rejected"));
        expect(screen.getByTestId("toast-count")).toHaveTextContent("0");
    });
});

describe("ChatProvider keeps the open chat's state when a switch does not land", () => {
    const LOADING_ID = "00000000-0000-4000-8000-0000000000e1";
    const GONE_ID = "00000000-0000-4000-8000-0000000000e2";

    function LoadConsumer() {
        const ctx = React.useContext(ChatContext);
        const [outcome, setOutcome] = React.useState("pending");
        if (!ctx) return <div>no context</div>;
        return (
            <div>
                <span data-testid="session-id">{ctx.sessionId || "none"}</span>
                <span data-testid="message-count">{ctx.messages.length}</span>
                <span data-testid="outcome">{outcome}</span>
                <button data-testid="open-loading" onClick={() => ctx.handleSwitchSession(LOADING_ID)} />
                <button data-testid="open-gone" onClick={() => ctx.openSessionFromRoute(GONE_ID).then(setOutcome)} />
            </div>
        );
    }

    test("a rejected open while the open chat's history is still loading keeps that history", async () => {
        let releaseTasks: () => void = () => {};
        const tasksHeld = new Promise<void>(resolve => (releaseTasks = resolve));
        server.use(
            http.get("*/api/v1/sessions/:id", ({ params }) => {
                if (params.id === GONE_ID) return new HttpResponse(null, { status: 404 });
                return HttpResponse.json({ id: params.id, name: "Loading chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent" });
            }),
            http.get("*/api/v1/sessions/:id/chatTasks", async () => {
                await tasksHeld;
                return HttpResponse.json({
                    data: [{ id: "task-e1", messageBubbles: JSON.stringify([{ id: "u1", type: "user", text: "hello", parts: [{ kind: "text", text: "hello" }] }]), createdAt: "2026-12-01T00:00:00.000+00:00" }],
                    meta: paginationMeta(1),
                });
            })
        );
        render(
            <MemoryRouter initialEntries={["/"]}>
                <StoryProvider userContextValues={{ userHasCapability: () => false }}>
                    <BuilderContext.Provider value={builderContextValue}>
                        <ChatProvider disableBuilderBridge>
                            <LoadConsumer />
                        </ChatProvider>
                    </BuilderContext.Provider>
                </StoryProvider>
            </MemoryRouter>
        );

        fireEvent.click(screen.getByTestId("open-loading"));
        await waitFor(() => expect(screen.getByTestId("session-id")).toHaveTextContent(LOADING_ID));
        fireEvent.click(screen.getByTestId("open-gone"));
        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("rejected"));

        releaseTasks();

        await waitFor(() => expect(screen.getByTestId("message-count")).not.toHaveTextContent("0"));
        expect(screen.getByTestId("session-id")).toHaveTextContent(LOADING_ID);
    });
});

describe("ChatProvider project of a chat opened before the projects list loads", () => {
    const PROJECT_CHAT_ID = "00000000-0000-4000-8000-0000000000f1";
    const PROJECT = { id: "project-f1", name: "Northwind Freight" } as Project;

    function ProjectOpenConsumer() {
        const ctx = React.useContext(ChatContext);
        const [outcome, setOutcome] = React.useState("pending");
        if (!ctx) return <div>no context</div>;
        return (
            <div>
                <span data-testid="outcome">{outcome}</span>
                <button data-testid="open-project-chat" onClick={() => ctx.openSessionFromRoute(PROJECT_CHAT_ID).then(setOutcome)} />
            </div>
        );
    }

    function withProjects(projects: Project[], setActiveProject: (project: Project | null) => void) {
        return (
            <MemoryRouter initialEntries={["/"]}>
                <StoryProvider userContextValues={{ userHasCapability: () => false }} projectContextValues={{ projects, setActiveProject }}>
                    <BuilderContext.Provider value={builderContextValue}>
                        <ChatProvider disableBuilderBridge>
                            <ProjectOpenConsumer />
                        </ChatProvider>
                    </BuilderContext.Provider>
                </StoryProvider>
            </MemoryRouter>
        );
    }

    test("sets the chat's project once the projects list arrives", async () => {
        server.use(
            http.get("*/api/v1/sessions/:id", ({ params }) => HttpResponse.json({ id: params.id, name: "Project chat", createdAt: "", updatedAt: "", agentId: "OrchestratorAgent", project: { id: PROJECT.id } })),
            http.get("*/api/v1/sessions/:id/chatTasks", () => HttpResponse.json({ data: [], meta: paginationMeta(0) }))
        );
        const activated: Array<Project | null> = [];
        const setActiveProject = (project: Project | null) => {
            activated.push(project);
        };
        const view = render(withProjects([], setActiveProject));

        fireEvent.click(screen.getByTestId("open-project-chat"));
        await waitFor(() => expect(screen.getByTestId("outcome")).toHaveTextContent("opened"));
        expect(activated).toEqual([]);

        view.rerender(withProjects([PROJECT], setActiveProject));

        await waitFor(() => expect(activated).toEqual([PROJECT]));
    });
});
