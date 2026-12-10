// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { type QueryClient, useQueryClient } from "@tanstack/react-query";
import { act, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes, useLocation, useNavigate, useNavigationType } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { cacheSessionAgent } from "@/api/sessions";

import type { RoutedSessionOutcome } from "@/providers/contexts/ChatContext";
import { agentUIMode, FULL_UI_MODE, type UIMode } from "@/providers/contexts/UIModeContext";

import { AGENT_CHAT_NOT_FOUND_MESSAGE, CHAT_NOT_FOUND_MESSAGE, type SessionRouteScope } from "@/utils/chatRoutes";

import { StoryProvider } from "@/testing/providers/StoryProvider";

import { useSessionRoute } from "./useSessionRoute";

const calls = vi.hoisted(() => ({
    open: [] as string[],
    openScopes: [] as Array<string | undefined>,
    verify: [] as Array<[string, string | null]>,
    newSession: 0,
    notifications: [] as Array<[string, string | undefined]>,
}));

const ID_S1 = "00000000-0000-4000-8000-000000000001";
const ID_A = "00000000-0000-4000-8000-000000000002";
const ID_B = "00000000-0000-4000-8000-000000000003";
const ID_BAD = "00000000-0000-4000-8000-000000000004";
const ID_FLAKY = "00000000-0000-4000-8000-000000000005";
const ID_CREATED = "00000000-0000-4000-8000-000000000006";
const ID_SLOW = "00000000-0000-4000-8000-000000000008";
const ID_FAST = "00000000-0000-4000-8000-000000000009";

let outcomes: Record<string, RoutedSessionOutcome> = {};
let builderOutcomes: Record<string, RoutedSessionOutcome> = {};
let pending: Record<string, Promise<RoutedSessionOutcome>> = {};
let sessionAgents: Record<string, string> = {};
let knownAgents: Record<string, string> = {};
let pendingVerify: Record<string, Promise<void>> = {};
let builderFlag = true;
let revealedAgents: Record<string, string> = {};
let harnessQueryClient: QueryClient | null = null;
type HarnessControls = { setSessionId: (id: string) => void; navigate: ReturnType<typeof useNavigate> };
let harnessControls: HarnessControls | null = null;
const captureControls = (next: HarnessControls) => {
    harnessControls = next;
};

const captureQueryClient = (client: QueryClient) => {
    harnessQueryClient = client;
};

function KnownAgentsSeeder({ onReady }: Readonly<{ onReady: (client: QueryClient) => void }>) {
    const queryClient = useQueryClient();
    onReady(queryClient);
    for (const [id, agentId] of Object.entries(knownAgents)) cacheSessionAgent(queryClient, id, agentId);
    return null;
}

function RouteUnderTest() {
    useSessionRoute();
    return null;
}

function BuilderRouteUnderTest() {
    useSessionRoute({ scope: "builder" });
    return null;
}

function Probe() {
    const location = useLocation();
    const navigationType = useNavigationType();
    return (
        <>
            <div data-testid="path">{`${location.pathname}${location.search}`}</div>
            <div data-testid="nav-type">{navigationType}</div>
        </>
    );
}

function Controls({ setSessionId, onReady }: Readonly<{ setSessionId: (id: string) => void; onReady: (controls: HarnessControls) => void }>) {
    onReady({ setSessionId, navigate: useNavigate() });
    return null;
}

type HarnessUIMode = UIMode | "agent-from-url";

function useHarnessUIMode(uiMode: HarnessUIMode): UIMode {
    const location = useLocation();
    return uiMode === "agent-from-url" ? agentUIMode(new URLSearchParams(location.search).get("agent")) : uiMode;
}

function Harness({ initialSessionId, uiMode: requestedUIMode }: Readonly<{ initialSessionId: string; uiMode: HarnessUIMode }>) {
    const [sessionId, setSessionId] = useState(initialSessionId);
    const uiMode = useHarnessUIMode(requestedUIMode);
    const verifySessionForRoute = async (id: string, scope?: SessionRouteScope): Promise<boolean> => {
        calls.verify.push([id, uiMode.pinnedAgentName]);
        await pendingVerify[id];
        return sessionAgents[id] === (scope === "builder" ? "Builder" : uiMode.pinnedAgentName);
    };
    const openSessionFromRoute = async (id: string, scope?: SessionRouteScope): Promise<RoutedSessionOutcome> => {
        calls.open.push(id);
        calls.openScopes.push(scope);
        if (revealedAgents[id]) cacheSessionAgent(harnessQueryClient!, id, revealedAgents[id]);
        const outcome = await (pending[id] ?? (scope === "builder" ? builderOutcomes[id] : undefined) ?? outcomes[id] ?? "opened");
        if (outcome === "opened") setSessionId(id);
        return outcome;
    };
    const handleNewSession = async () => {
        calls.newSession += 1;
        setSessionId("");
    };
    const addNotification = (message: string, type?: string) => {
        calls.notifications.push([message, type]);
    };
    return (
        <StoryProvider chatContextValues={{ sessionId, openSessionFromRoute, verifySessionForRoute, handleNewSession, addNotification }} uiModeContextValues={uiMode} flagValues={{ builder: builderFlag }}>
            <KnownAgentsSeeder onReady={captureQueryClient} />
            <Routes>
                <Route path="/chat/:sessionId?" element={<RouteUnderTest />} />
                <Route path="/agent-mode/chat/:sessionId?" element={<RouteUnderTest />} />
                <Route path="/builder/:sessionId?" element={<BuilderRouteUnderTest />} />
                <Route path="/agents" element={null} />
            </Routes>
            <Probe />
            <Controls setSessionId={setSessionId} onReady={captureControls} />
        </StoryProvider>
    );
}

function renderAt(entries: string[], initialSessionId = "", uiMode: HarnessUIMode = FULL_UI_MODE) {
    return render(
        <MemoryRouter initialEntries={entries} initialIndex={entries.length - 1}>
            <Harness initialSessionId={initialSessionId} uiMode={uiMode} />
        </MemoryRouter>
    );
}

const path = () => screen.getByTestId("path").textContent;
const navType = () => screen.getByTestId("nav-type").textContent;
const controls = () => harnessControls!;

describe("useSessionRoute", () => {
    beforeEach(() => {
        calls.open = [];
        calls.openScopes = [];
        calls.verify = [];
        calls.newSession = 0;
        calls.notifications = [];
        outcomes = {};
        builderOutcomes = {};
        revealedAgents = {};
        pending = {};
        sessionAgents = {};
        knownAgents = {};
        pendingVerify = {};
        harnessControls = null;
    });

    test("opens the chat named in the URL on first load", async () => {
        renderAt([`/chat/${ID_S1}`]);

        await waitFor(() => expect(calls.open).toEqual([ID_S1]));
        expect(path()).toBe(`/chat/${ID_S1}`);
    });

    test("does not reload the chat the URL already shows", async () => {
        renderAt([`/chat/${ID_S1}`], ID_S1);

        await act(async () => {});
        expect(calls.open).toEqual([]);
        expect(path()).toBe(`/chat/${ID_S1}`);
    });

    test("a rejected chat replaces the URL with /chat and shows a toast", async () => {
        outcomes = { [ID_BAD]: "rejected" };
        renderAt([`/chat/${ID_BAD}`]);

        await waitFor(() => expect(path()).toBe("/chat"));
        expect(navType()).toBe("REPLACE");
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(1);
        expect(calls.open).toEqual([ID_BAD]);
    });

    test("a chat that failed to load keeps its URL and shows no toast", async () => {
        outcomes = { [ID_FLAKY]: "failed" };
        renderAt([`/chat/${ID_FLAKY}`]);

        await waitFor(() => expect(calls.open).toEqual([ID_FLAKY]));
        await act(async () => {});
        expect(path()).toBe(`/chat/${ID_FLAKY}`);
        expect(calls.notifications).toEqual([]);
    });

    test("a chat that failed to load has its URL replaced when the first message creates a session", async () => {
        outcomes = { [ID_FLAKY]: "failed" };
        renderAt([`/chat/${ID_FLAKY}`]);
        await waitFor(() => expect(calls.open).toEqual([ID_FLAKY]));
        await act(async () => {});

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_CREATED}`));
        expect(navType()).toBe("REPLACE");
        expect(calls.open).toEqual([ID_FLAKY]);
    });

    test("a chat that failed to load while another chat is open puts that chat's URL back", async () => {
        outcomes = { [ID_FLAKY]: "failed" };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_FLAKY}`);
        });

        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        expect(navType()).toBe("REPLACE");
        await act(async () => {});
        expect(calls.open).toEqual([ID_FLAKY]);
        expect(calls.notifications).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("replaces /chat with /chat/:id when the first message creates the session", async () => {
        renderAt(["/chat"]);

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_CREATED}`));
        expect(navType()).toBe("REPLACE");
        expect(calls.open).toEqual([]);
    });

    test("pushes a history entry when the app switches chats itself", async () => {
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => controls().setSessionId(ID_B));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_B}`));
        expect(navType()).toBe("PUSH");
        expect(calls.open).toEqual([]);
    });

    test("replaces the URL with /chat when the app resets to a new chat", async () => {
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => controls().setSessionId(""));

        await waitFor(() => expect(path()).toBe("/chat"));
        expect(navType()).toBe("REPLACE");
    });

    test("Back and Forward restore the matching chat without looping", async () => {
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_B}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B]));

        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B, ID_A]));
        expect(path()).toBe(`/chat/${ID_A}`);

        act(() => {
            controls().navigate(1);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B, ID_A, ID_B]));
        expect(path()).toBe(`/chat/${ID_B}`);

        await act(async () => {});
        expect(calls.open).toEqual([ID_B, ID_A, ID_B]);
        expect(calls.newSession).toBe(0);
    });

    test("Back to a /chat entry starts a new chat", async () => {
        renderAt(["/chat", `/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(-1);
        });

        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(path()).toBe("/chat");
    });

    test("pushing /chat without state while a chat is open keeps that chat and puts it in the URL", async () => {
        renderAt(["/agents"], ID_A);

        act(() => {
            controls().navigate("/chat");
        });

        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        expect(navType()).toBe("REPLACE");
        expect(calls.newSession).toBe(0);
        expect(calls.open).toEqual([]);
    });

    test("pushing /chat with navigation state leaves the chat to the state's receiver", async () => {
        renderAt(["/agents"], ID_A);

        act(() => {
            controls().navigate("/chat", { state: { promptText: "hi" } });
        });

        await act(async () => {});
        expect(path()).toBe("/chat");
        expect(calls.newSession).toBe(0);
    });

    test("ignores a rejection that arrives after the user moved on", async () => {
        let rejectSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (rejectSlow = () => resolve("rejected"))) };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate(`/chat/${ID_FAST}`);
        });
        await waitFor(() => expect(path()).toBe(`/chat/${ID_FAST}`));
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW, ID_FAST]));

        await act(async () => rejectSlow());

        expect(path()).toBe(`/chat/${ID_FAST}`);
        expect(calls.notifications).toEqual([]);
    });

    function holdSlowOpen(): () => Promise<void> {
        let openSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (openSlow = () => resolve("opened"))) };
        return async () => {
            await act(async () => openSlow());
        };
    }

    test("stays on /chat when a slow chat finishes opening after the user started a new chat", async () => {
        const finishSlowOpen = holdSlowOpen();
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate("/chat");
            controls().setSessionId("");
        });
        await waitFor(() => expect(path()).toBe("/chat"));

        await finishSlowOpen();

        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(path()).toBe("/chat");
        expect(calls.open).toEqual([ID_SLOW]);
    });

    test("stays on the /chat entry when a slow chat finishes opening after the user went Back to it", async () => {
        const finishSlowOpen = holdSlowOpen();
        renderAt(["/chat"]);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(path()).toBe("/chat"));

        await finishSlowOpen();
        await act(async () => {});

        expect(path()).toBe("/chat");
        expect(navType()).toBe("POP");
        expect(calls.open).toEqual([ID_SLOW]);
    });

    test("a superseded open leaves the URL alone and later opens of the same chat follow the URL", async () => {
        let supersedeSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (supersedeSlow = () => resolve("superseded"))) };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate(`/chat/${ID_FAST}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW, ID_FAST]));
        await act(async () => supersedeSlow());
        expect(path()).toBe(`/chat/${ID_FAST}`);

        act(() => controls().setSessionId(ID_SLOW));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_SLOW}`));
        expect(navType()).toBe("PUSH");
        expect(calls.open).toEqual([ID_SLOW, ID_FAST]);
    });

    test.each([
        ["a path-traversal param", "..%2F..%2Fadmin"],
        ["a non-UUID param", "not-a-session"],
    ])("rejects %s without asking the provider to load it", async (_label, param) => {
        renderAt([`/chat/${param}`]);

        await waitFor(() => expect(path()).toBe("/chat"));
        expect(navType()).toBe("REPLACE");
        expect(calls.open).toEqual([]);
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(1);
    });

    test("a rejected chat link while another chat is open keeps that chat, puts its URL back and shows a toast", async () => {
        outcomes = { [ID_BAD]: "rejected" };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_BAD}`);
        });

        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        expect(navType()).toBe("REPLACE");
        await act(async () => {});
        expect(calls.open).toEqual([ID_BAD]);
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(0);
    });

    test("a non-UUID chat link while another chat is open keeps that chat and puts its URL back", async () => {
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate("/chat/not-a-session");
        });

        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        await act(async () => {});
        expect(calls.open).toEqual([]);
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(0);
    });

    test("Back to the open chat while another chat is still opening stays on the open chat", async () => {
        const finishSlowOpen = holdSlowOpen();
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));

        await finishSlowOpen();
        await act(async () => {});

        expect(path()).toBe(`/chat/${ID_A}`);
        expect(calls.open).toEqual([ID_SLOW, ID_A]);
        expect(calls.newSession).toBe(0);
    });

    test("a chat left with Back whose open then fails can still be switched to later", async () => {
        let failSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (failSlow = () => resolve("failed"))) };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        await act(async () => failSlow());

        act(() => controls().setSessionId(ID_SLOW));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_SLOW}`));
        expect(calls.open).toEqual([ID_SLOW]);
        expect(calls.newSession).toBe(0);
    });

    test("ignores a rejection that arrives after the user left the chat page", async () => {
        let rejectSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (rejectSlow = () => resolve("rejected"))) };
        renderAt([`/chat/${ID_SLOW}`]);
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));

        act(() => {
            controls().navigate("/agents");
        });
        await waitFor(() => expect(path()).toBe("/agents"));

        await act(async () => rejectSlow());

        expect(path()).toBe("/agents");
        expect(calls.notifications).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("an open superseded without a URL change lets the URL follow the chat that is shown", async () => {
        let supersedeSlow: () => void = () => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (supersedeSlow = () => resolve("superseded"))) };
        renderAt([`/chat/${ID_A}`], ID_A);

        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        act(() => controls().setSessionId(""));
        await act(async () => supersedeSlow());

        await waitFor(() => expect(path()).toBe("/chat"));

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(`/chat/${ID_CREATED}`));
        expect(calls.open).toEqual([ID_SLOW]);
    });

    test("a superseded open does not abandon a newer open of the same chat", async () => {
        let supersedeFirst: () => void = () => {};
        let openSecond: () => void = () => {};
        const first = new Promise<RoutedSessionOutcome>(resolve => (supersedeFirst = () => resolve("superseded")));
        const second = new Promise<RoutedSessionOutcome>(resolve => (openSecond = () => resolve("opened")));
        renderAt([`/chat/${ID_A}`], ID_A);

        pending = { [ID_SLOW]: first };
        act(() => {
            controls().navigate(`/chat/${ID_SLOW}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));
        pending = { [ID_SLOW]: second };
        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(path()).toBe(`/chat/${ID_A}`));
        act(() => {
            controls().navigate(1);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW, ID_SLOW]));

        await act(async () => supersedeFirst());
        expect(path()).toBe(`/chat/${ID_SLOW}`);

        await act(async () => openSecond());
        expect(path()).toBe(`/chat/${ID_SLOW}`);
    });
});

const PINNED = agentUIMode("Sales Agent");
const AGENT_QUERY = "?agent=Sales%20Agent";
const OTHER_AGENT_QUERY = "?agent=Support%20Agent";
const agentChat = (id?: string) => `/agent-mode/chat${id ? `/${id}` : ""}${AGENT_QUERY}`;

describe("useSessionRoute in agent mode", () => {
    beforeEach(() => {
        calls.open = [];
        calls.openScopes = [];
        calls.verify = [];
        calls.newSession = 0;
        calls.notifications = [];
        outcomes = {};
        builderOutcomes = {};
        revealedAgents = {};
        pending = {};
        sessionAgents = {};
        knownAgents = {};
        pendingVerify = {};
        harnessControls = null;
    });

    test("opens the chat named in the agent-mode URL on first load", async () => {
        renderAt([agentChat(ID_S1)], "", PINNED);

        await waitFor(() => expect(calls.open).toEqual([ID_S1]));
        expect(path()).toBe(agentChat(ID_S1));
    });

    test("leaves the new-chat URL alone while no chat exists", async () => {
        renderAt([agentChat()], "", PINNED);

        await act(async () => {});
        expect(path()).toBe(agentChat());
        expect(calls.open).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("replaces the new-chat URL with the chat's URL, keeping the agent, when the first message creates the session", async () => {
        renderAt([agentChat()], "", PINNED);

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(agentChat(ID_CREATED)));
        expect(navType()).toBe("REPLACE");
        expect(calls.open).toEqual([]);
    });

    test("pushes the agent-mode URL when the app switches chats itself", async () => {
        renderAt([agentChat(ID_A)], ID_A, PINNED);

        act(() => controls().setSessionId(ID_B));

        await waitFor(() => expect(path()).toBe(agentChat(ID_B)));
        expect(navType()).toBe("PUSH");
        expect(calls.open).toEqual([]);
    });

    test("replaces the URL with the agent's new-chat route when the app resets to a new chat", async () => {
        renderAt([agentChat(ID_A)], ID_A, PINNED);

        act(() => controls().setSessionId(""));

        await waitFor(() => expect(path()).toBe(agentChat()));
        expect(navType()).toBe("REPLACE");
    });

    test("Back and Forward restore the matching chat and stay in agent mode without looping", async () => {
        renderAt([agentChat(ID_A)], ID_A, PINNED);

        act(() => {
            controls().navigate(agentChat(ID_B));
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B]));

        act(() => {
            controls().navigate(-1);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B, ID_A]));
        expect(path()).toBe(agentChat(ID_A));

        act(() => {
            controls().navigate(1);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B, ID_A, ID_B]));
        expect(path()).toBe(agentChat(ID_B));

        await act(async () => {});
        expect(calls.open).toEqual([ID_B, ID_A, ID_B]);
        expect(calls.newSession).toBe(0);
    });

    test("Back to the agent's new-chat entry starts a new chat", async () => {
        renderAt([agentChat(), agentChat(ID_A)], ID_A, PINNED);

        act(() => {
            controls().navigate(-1);
        });

        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(path()).toBe(agentChat());
    });

    test("a rejected chat replaces the URL with the agent's new-chat route and shows a toast", async () => {
        outcomes = { [ID_BAD]: "rejected" };
        renderAt([agentChat(ID_BAD)], "", PINNED);

        await waitFor(() => expect(path()).toBe(agentChat()));
        expect(navType()).toBe("REPLACE");
        expect(calls.notifications).toEqual([[AGENT_CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(1);
        expect(calls.open).toEqual([ID_BAD]);
    });

    test("a chat that failed to load while another chat is open puts that chat's agent-mode URL back", async () => {
        outcomes = { [ID_FLAKY]: "failed" };
        renderAt([agentChat(ID_A)], ID_A, PINNED);

        act(() => {
            controls().navigate(agentChat(ID_FLAKY));
        });

        await waitFor(() => expect(path()).toBe(agentChat(ID_A)));
        expect(navType()).toBe("REPLACE");
        await act(async () => {});
        expect(calls.open).toEqual([ID_FLAKY]);
        expect(calls.notifications).toEqual([]);
    });

    test.each([
        ["a path-traversal param", "..%2F..%2Fadmin"],
        ["a non-UUID param", "not-a-session"],
    ])("rejects %s without asking the provider to load it", async (_label, param) => {
        renderAt([agentChat(param)], "", PINNED);

        await waitFor(() => expect(path()).toBe(agentChat()));
        expect(navType()).toBe("REPLACE");
        expect(calls.open).toEqual([]);
        expect(calls.notifications).toEqual([[AGENT_CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(1);
    });

    test("changing the agent in the URL keeps the open chat when it uses the new agent", async () => {
        sessionAgents = { [ID_A]: "Support Agent" };
        renderAt([agentChat(ID_A)], ID_A, "agent-from-url");

        act(() => {
            controls().navigate(`/agent-mode/chat/${ID_A}${OTHER_AGENT_QUERY}`);
        });

        await waitFor(() => expect(calls.verify).toEqual([[ID_A, "Support Agent"]]));
        await act(async () => {});
        expect(path()).toBe(`/agent-mode/chat/${ID_A}${OTHER_AGENT_QUERY}`);
        expect(calls.open).toEqual([]);
        expect(calls.newSession).toBe(0);
        expect(calls.notifications).toEqual([]);
    });

    test("changing the agent in the URL starts the new agent's chat with a toast when the open chat uses another agent", async () => {
        sessionAgents = { [ID_A]: "Sales Agent" };
        renderAt([agentChat(ID_A)], ID_A, "agent-from-url");

        act(() => {
            controls().navigate(`/agent-mode/chat/${ID_A}${OTHER_AGENT_QUERY}`);
        });

        await waitFor(() => expect(path()).toBe(`/agent-mode/chat${OTHER_AGENT_QUERY}`));
        expect(navType()).toBe("REPLACE");
        expect(calls.verify).toEqual([[ID_A, "Support Agent"]]);
        expect(calls.notifications).toEqual([[AGENT_CHAT_NOT_FOUND_MESSAGE, "warning"]]);
        expect(calls.newSession).toBe(1);
        expect(calls.open).toEqual([]);
    });

    test("a check of the open chat that finishes after the user has moved to another chat changes nothing", async () => {
        sessionAgents = { [ID_A]: "Sales Agent" };
        let finishVerify = () => {};
        pendingVerify = { [ID_A]: new Promise<void>(resolve => (finishVerify = resolve)) };
        renderAt([agentChat(ID_A)], ID_A, "agent-from-url");

        act(() => {
            controls().navigate(`/agent-mode/chat/${ID_A}${OTHER_AGENT_QUERY}`);
        });
        await waitFor(() => expect(calls.verify).toEqual([[ID_A, "Support Agent"]]));
        act(() => {
            controls().navigate(`/agent-mode/chat/${ID_B}${OTHER_AGENT_QUERY}`);
        });
        await waitFor(() => expect(calls.open).toEqual([ID_B]));

        await act(async () => finishVerify());
        expect(path()).toBe(`/agent-mode/chat/${ID_B}${OTHER_AGENT_QUERY}`);
        expect(calls.notifications).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("changing the agent in the URL while a new chat is open starts a new chat for the new agent", async () => {
        renderAt([agentChat()], "", "agent-from-url");

        act(() => {
            controls().navigate(`/agent-mode/chat${OTHER_AGENT_QUERY}`);
        });

        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(path()).toBe(`/agent-mode/chat${OTHER_AGENT_QUERY}`);
        expect(calls.verify).toEqual([]);
        expect(calls.notifications).toEqual([]);
    });

    test("changing the agent in the URL while a chat is loading opens it again under the new agent", async () => {
        let finishOpen = (_outcome: RoutedSessionOutcome) => {};
        pending = { [ID_SLOW]: new Promise<RoutedSessionOutcome>(resolve => (finishOpen = resolve)) };
        renderAt([agentChat(ID_SLOW)], "", "agent-from-url");
        await waitFor(() => expect(calls.open).toEqual([ID_SLOW]));

        delete pending[ID_SLOW];
        act(() => {
            controls().navigate(`/agent-mode/chat/${ID_SLOW}${OTHER_AGENT_QUERY}`);
        });

        await waitFor(() => expect(calls.open).toEqual([ID_SLOW, ID_SLOW]));
        await act(async () => finishOpen("superseded"));
        expect(path()).toBe(`/agent-mode/chat/${ID_SLOW}${OTHER_AGENT_QUERY}`);
        expect(calls.verify).toEqual([]);
    });

    test("without a pinned agent uses agent-mode URLs with no agent query", async () => {
        renderAt(["/agent-mode/chat"], "", agentUIMode(null));

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(`/agent-mode/chat/${ID_CREATED}`));
        expect(navType()).toBe("REPLACE");
    });
});

describe("useSessionRoute for Builder sessions", () => {
    beforeEach(() => {
        builderFlag = true;
        calls.open = [];
        calls.openScopes = [];
        calls.verify = [];
        calls.newSession = 0;
        calls.notifications = [];
        outcomes = {};
        builderOutcomes = {};
        revealedAgents = {};
        pending = {};
        sessionAgents = {};
        knownAgents = {};
        pendingVerify = {};
        harnessControls = null;
    });

    test("opens the Builder session named in the URL as a Builder session", async () => {
        renderAt([`/builder/${ID_S1}`]);

        await waitFor(() => expect(calls.open).toEqual([ID_S1]));
        expect(calls.openScopes).toEqual(["builder"]);
        expect(path()).toBe(`/builder/${ID_S1}`);
    });

    test("entering the Builder with a chat still open leaves that chat out of the Builder URL", async () => {
        renderAt(["/chat", "/builder"], ID_A);

        await act(async () => {});
        expect(path()).toBe("/builder");
        expect(calls.open).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test.each([
        ["a session the Builder rejects", ID_BAD, "rejected" as RoutedSessionOutcome, 1],
        ["a session id that is not a UUID", "not-a-session", "rejected" as RoutedSessionOutcome, 1],
        ["a session that fails to load", ID_FLAKY, "failed" as RoutedSessionOutcome, 0],
    ])("entering on %s while a chat is open starts a new build instead of showing that chat", async (_label, routeId, outcome, toasts) => {
        outcomes[routeId] = outcome;
        renderAt([`/chat/${ID_A}`, `/builder/${routeId}`], ID_A);

        await waitFor(() => expect(path()).toBe("/builder"));
        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(calls.notifications).toHaveLength(toasts);
        expect(calls.verify).toEqual([]);
    });

    test("entering on the URL of a known Builder session that the server confirms keeps it", async () => {
        knownAgents[ID_A] = "Builder";
        sessionAgents[ID_A] = "Builder";
        renderAt(["/agents", `/builder/${ID_A}`], ID_A);

        await waitFor(() => expect(calls.verify.map(([id]) => id)).toEqual([ID_A]));
        await act(async () => {});
        expect(calls.notifications).toEqual([]);
        expect(path()).toBe(`/builder/${ID_A}`);
    });

    test("entering on the URL of a known Builder session the server no longer has rejects it and starts a new build", async () => {
        knownAgents[ID_A] = "Builder";
        renderAt(["/agents", `/builder/${ID_A}`], ID_A);

        await waitFor(() => expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        await waitFor(() => expect(path()).toBe("/builder"));
        expect(calls.newSession).toBe(1);
    });

    test("a routed open superseded while a regular chat is still open starts a new build instead of showing that chat", async () => {
        outcomes[ID_B] = "superseded";
        renderAt([`/chat/${ID_A}`, `/builder/${ID_B}`], ID_A);

        await waitFor(() => expect(path()).toBe("/builder"));
        await waitFor(() => expect(calls.newSession).toBe(1));
        expect(calls.notifications).toEqual([]);
    });

    test("entering on the URL of a session the client knows is a regular chat rejects it without asking the server", async () => {
        knownAgents[ID_A] = "OrchestratorAgent";
        renderAt([`/chat/${ID_A}`, `/builder/${ID_A}`], ID_A);

        await waitFor(() => expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        await waitFor(() => expect(path()).toBe("/builder"));
        expect(calls.verify).toEqual([]);
        expect(calls.newSession).toBe(1);
    });

    test("entering on a session the Builder rejects while a known Builder session is open falls back to that build", async () => {
        knownAgents[ID_A] = "Builder";
        outcomes[ID_BAD] = "rejected";
        renderAt(["/agents", `/builder/${ID_BAD}`], ID_A);

        await waitFor(() => expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        await waitFor(() => expect(path()).toBe(`/builder/${ID_A}`));
        expect(calls.newSession).toBe(0);
    });

    test("entering on the URL of the chat already open rejects it when it is not a Builder session", async () => {
        sessionAgents[ID_A] = "OrchestratorAgent";
        renderAt([`/chat/${ID_A}`, `/builder/${ID_A}`], ID_A);

        await waitFor(() => expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        expect(calls.verify.map(([id]) => id)).toEqual([ID_A]);
        expect(calls.open).toEqual([]);
        await waitFor(() => expect(path()).toBe("/builder"));
        expect(calls.newSession).toBe(1);
    });

    test("entering on the URL of the Builder session already open keeps it", async () => {
        sessionAgents[ID_A] = "Builder";
        renderAt([`/chat`, `/builder/${ID_A}`], ID_A);

        await waitFor(() => expect(calls.verify.map(([id]) => id)).toEqual([ID_A]));
        await act(async () => {});
        expect(calls.notifications).toEqual([]);
        expect(calls.open).toEqual([]);
        expect(path()).toBe(`/builder/${ID_A}`);
    });

    test("a Builder session that starts on /builder takes over the URL without a new history entry", async () => {
        renderAt(["/builder"]);
        await act(async () => {});

        act(() => controls().setSessionId(ID_CREATED));

        await waitFor(() => expect(path()).toBe(`/builder/${ID_CREATED}`));
        expect(navType()).toBe("REPLACE");
    });

    test("starting a new build keeps the previous build in history so Back returns to it", async () => {
        sessionAgents[ID_A] = "Builder";
        renderAt([`/builder/${ID_A}`], ID_A);
        await act(async () => {});

        act(() => controls().navigate("/builder"));
        act(() => controls().setSessionId(""));
        await waitFor(() => expect(path()).toBe("/builder"));

        act(() => controls().navigate(-1));
        await waitFor(() => expect(path()).toBe(`/builder/${ID_A}`));
    });

    test("a session the Builder cannot open shows the not-found toast and starts a new build", async () => {
        outcomes[ID_BAD] = "rejected";
        renderAt([`/builder/${ID_BAD}`]);

        await waitFor(() => expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        expect(path()).toBe("/builder");
        expect(calls.newSession).toBe(1);
    });

    test("Back and Forward move between Builder sessions", async () => {
        renderAt([`/builder/${ID_A}`]);
        await waitFor(() => expect(calls.open).toEqual([ID_A]));

        act(() => controls().navigate(`/builder/${ID_B}`));
        await waitFor(() => expect(calls.open).toEqual([ID_A, ID_B]));

        act(() => controls().navigate(-1));
        await waitFor(() => expect(calls.open).toEqual([ID_A, ID_B, ID_A]));
        expect(path()).toBe(`/builder/${ID_A}`);
    });
});

describe("useSessionRoute for a Builder session's id on a chat URL", () => {
    beforeEach(() => {
        calls.open = [];
        calls.openScopes = [];
        calls.verify = [];
        calls.newSession = 0;
        calls.notifications = [];
        outcomes = {};
        builderOutcomes = {};
        revealedAgents = {};
        pending = {};
        sessionAgents = {};
        knownAgents = {};
        pendingVerify = {};
        harnessControls = null;
        builderFlag = true;
    });

    test("redirects to the session's Builder URL in place of the chat URL once the server shows it is a Builder session, without a toast", async () => {
        outcomes[ID_A] = "rejected";
        builderOutcomes[ID_A] = "opened";
        revealedAgents[ID_A] = "Builder";
        renderAt(["/agents", `/chat/${ID_A}`]);

        await waitFor(() => expect(path()).toBe(`/builder/${ID_A}`));
        expect(navType()).toBe("REPLACE");
        await waitFor(() => expect(calls.openScopes).toEqual(["chat", "builder"]));
        expect(calls.notifications).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("redirects a session already known to be a Builder session without opening it as a chat", async () => {
        knownAgents[ID_A] = "Builder";
        renderAt(["/agents", `/chat/${ID_A}`]);

        await waitFor(() => expect(path()).toBe(`/builder/${ID_A}`));
        expect(navType()).toBe("REPLACE");
        await waitFor(() => expect(calls.openScopes).toEqual(["builder"]));
        expect(calls.notifications).toEqual([]);
    });

    test("redirects back to the Builder URL when the open Builder session is put on a chat URL", async () => {
        knownAgents[ID_A] = "Builder";
        sessionAgents[ID_A] = "Builder";
        renderAt([`/builder/${ID_A}`], ID_A);
        await act(async () => {});

        act(() => {
            controls().navigate(`/chat/${ID_A}`);
        });

        await waitFor(() => expect(path()).toBe(`/builder/${ID_A}`));
        await act(async () => {});
        expect(calls.notifications).toEqual([]);
        expect(calls.newSession).toBe(0);
    });

    test("keeps the not-found toast when the Builder is not enabled", async () => {
        builderFlag = false;
        outcomes[ID_A] = "rejected";
        knownAgents[ID_A] = "Builder";
        renderAt([`/chat/${ID_A}`]);

        await waitFor(() => expect(path()).toBe("/chat"));
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
    });

    test("keeps the agent-mode toast for a Builder session on an agent-mode chat URL", async () => {
        outcomes[ID_A] = "rejected";
        knownAgents[ID_A] = "Builder";
        renderAt([`/agent-mode/chat/${ID_A}`], "", agentUIMode("Weather"));

        await waitFor(() => expect(calls.notifications).toEqual([[AGENT_CHAT_NOT_FOUND_MESSAGE, "warning"]]));
        expect(path()).not.toContain("/builder");
    });

    test("keeps the not-found toast for a rejected chat whose agent is not the Builder", async () => {
        outcomes[ID_A] = "rejected";
        knownAgents[ID_A] = "Weather";
        renderAt([`/chat/${ID_A}`]);

        await waitFor(() => expect(path()).toBe("/chat"));
        expect(calls.notifications).toEqual([[CHAT_NOT_FOUND_MESSAGE, "warning"]]);
    });
});
