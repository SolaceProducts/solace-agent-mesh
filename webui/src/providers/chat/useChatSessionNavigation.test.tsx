// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, screen } from "@testing-library/react";
import { useLocation } from "react-router-dom";
import { describe, expect, test, vi } from "vitest";

import { agentUIMode, type UIMode } from "@/providers/contexts/UIModeContext";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { useChatSessionHref, useOpenChat, useStartNewChat } from "./useChatSessionNavigation";

type NavigationHooks = { openChat: ReturnType<typeof useOpenChat>; sessionHref: ReturnType<typeof useChatSessionHref>; startNewChat: ReturnType<typeof useStartNewChat> };
let hooks: NavigationHooks | null = null;
const captureHooks = (next: NavigationHooks) => {
    hooks = next;
};

function Probe({ onRender }: Readonly<{ onRender: (next: NavigationHooks) => void }>) {
    const location = useLocation();
    onRender({ openChat: useOpenChat(), sessionHref: useChatSessionHref(), startNewChat: useStartNewChat() });
    return <div data-testid="location">{`${location.pathname}${location.search}`}</div>;
}

function renderProbe(uiMode?: UIMode) {
    const handleSwitchSession = vi.fn().mockResolvedValue(true);
    const handleNewSession = vi.fn().mockResolvedValue(undefined);
    renderWithProviders(<Probe onRender={captureHooks} />, {
        initialPath: "/recent-chats",
        uiModeContextValues: uiMode,
        chatContextValues: { handleSwitchSession, handleNewSession, agentSessionRoutes: { Builder: "/builder" } },
    });
    return { handleSwitchSession, handleNewSession };
}

const location = () => screen.getByTestId("location").textContent;

describe("useChatSessionNavigation", () => {
    test("sessionHref links chat sessions and Builder sessions, and leaves ephemeral test sessions without a URL", () => {
        renderProbe();

        expect(hooks!.sessionHref({ id: "c1" })).toBe("/chat/c1");
        expect(hooks!.sessionHref({ id: "b1", agentId: "Builder" })).toBe("/builder/b1");
        expect(hooks!.sessionHref({ id: "t1", agentId: "__builder_test__", isEphemeralTest: true })).toBeUndefined();
    });

    test("openChat navigates to /chat/:id in the full UI without switching in memory", async () => {
        const { handleSwitchSession } = renderProbe();

        await act(() => hooks!.openChat("c1"));

        expect(location()).toBe("/chat/c1");
        expect(handleSwitchSession).not.toHaveBeenCalled();
    });

    test("openChat navigates to the agent-mode chat URL, keeping the agent, without switching in memory", async () => {
        const { handleSwitchSession } = renderProbe(agentUIMode("My Agent"));

        await act(() => hooks!.openChat("c1"));

        expect(location()).toBe("/agent-mode/chat/c1?agent=My%20Agent");
        expect(handleSwitchSession).not.toHaveBeenCalled();
    });

    test("sessionHref links agent-mode chats to the agent-mode URL and still leaves Builder sessions without one", () => {
        renderProbe(agentUIMode("My Agent"));

        expect(hooks!.sessionHref({ id: "c1" })).toBe("/agent-mode/chat/c1?agent=My%20Agent");
        expect(hooks!.sessionHref({ id: "b1", agentId: "Builder" })).toBeUndefined();
    });

    test("startNewChat pushes /chat and starts a new session in the full UI", async () => {
        const { handleNewSession } = renderProbe();

        await act(() => hooks!.startNewChat());

        expect(location()).toBe("/chat");
        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });

    test("startNewChat pushes the agent's new-chat route and starts a new session in agent mode", async () => {
        const { handleNewSession } = renderProbe(agentUIMode("My Agent"));

        await act(() => hooks!.startNewChat());

        expect(location()).toBe("/agent-mode/chat?agent=My%20Agent");
        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });
});
