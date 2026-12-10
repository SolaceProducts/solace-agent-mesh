// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { agentUIMode } from "@/providers/contexts/UIModeContext";

import type { Project } from "@/types/projects";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ProjectChatsSection } from "./ProjectChatsSection";

const sessionsState = vi.hoisted(() => ({ sessions: [] as Array<{ id: string; name: string; updatedAt: string; agentId?: string }> }));

vi.mock("@/api/projects/hooks", () => ({
    useProjectSessions: () => ({ data: sessionsState.sessions, isLoading: false, error: null }),
}));

const project = { id: "p1", name: "Project One" } as Project;

function LocationProbe() {
    return <div data-testid="location-path">{useLocation().pathname}</div>;
}

function renderSection(onChatClick = vi.fn(), uiMode?: ReturnType<typeof agentUIMode>) {
    renderWithProviders(
        <>
            <Routes>
                <Route path="*" element={<ProjectChatsSection project={project} onChatClick={onChatClick} />} />
            </Routes>
            <LocationProbe />
        </>,
        { initialPath: "/projects/p1", uiModeContextValues: uiMode, chatContextValues: { agentSessionRoutes: { Builder: "/builder" } } }
    );
    return onChatClick;
}

function renderSectionWithNewChat() {
    renderWithProviders(<ProjectChatsSection project={project} onChatClick={vi.fn()} onStartNewChat={vi.fn()} />, { initialPath: "/projects/p1" });
    return screen.getByTestId("startNewChatButton");
}

describe("ProjectChatsSection", () => {
    beforeEach(() => {
        sessionsState.sessions = [
            { id: "c1", name: "Project Chat", updatedAt: "2024-01-01T00:00:00Z" },
            { id: "b1", name: "Builder Chat", updatedAt: "2024-01-01T00:00:00Z", agentId: "Builder" },
        ];
    });

    test("a project chat row is a link that opens /chat/:id in the tab", async () => {
        const onChatClick = renderSection();

        const link = screen.getByRole("link", { name: /project chat/i });
        expect(link).toHaveAttribute("href", "/chat/c1");
        await userEvent.click(link);

        expect(screen.getByTestId("location-path")).toHaveTextContent("/chat/c1");
        expect(onChatClick).not.toHaveBeenCalled();
    });

    test("a Builder session row links to the Builder session's own URL", async () => {
        const onChatClick = renderSection();

        const link = screen.getByRole("link", { name: /builder chat/i });
        expect(link).toHaveAttribute("href", "/builder/b1");
        await userEvent.click(link);

        expect(screen.getByTestId("location-path")).toHaveTextContent("/builder/b1");
        expect(onChatClick).not.toHaveBeenCalled();
    });

    test("in agent mode a project chat row links to the agent-mode chat URL", async () => {
        const onChatClick = renderSection(vi.fn(), agentUIMode("My Agent"));

        const link = screen.getByRole("link", { name: /project chat/i });
        expect(link).toHaveAttribute("href", "/agent-mode/chat/c1?agent=My%20Agent");
        await userEvent.click(link);

        expect(screen.getByTestId("location-path")).toHaveTextContent("/agent-mode/chat/c1");
        expect(onChatClick).not.toHaveBeenCalled();
    });

    test("with chats, the header New Chat button is the primary call to action", () => {
        const button = renderSectionWithNewChat();

        expect(button).toHaveTextContent("New Chat");
        expect(button).not.toHaveClass("border");
        expect(screen.queryByTestId("startNewChatButtonNoChats")).not.toBeInTheDocument();
    });

    test("with no chats, the header New Chat button is outlined and the empty state holds the call to action", () => {
        sessionsState.sessions = [];

        const button = renderSectionWithNewChat();

        expect(button).toHaveClass("border");
        expect(screen.getByTestId("startNewChatButtonNoChats")).toHaveTextContent("New Chat");
    });
});
