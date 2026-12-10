// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import type { Session } from "@/types/session";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { useRecentChatsViewAllPath } from "./useRecentChatsViewAllPath";

const listedSessions = vi.hoisted(() => ({ current: [] as Partial<Session>[] }));

vi.mock("@/api/sessions", () => ({
    useRecentSessions: () => ({ data: listedSessions.current, isLoading: false }),
}));

function Probe() {
    return <div data-testid="view-all">{useRecentChatsViewAllPath()}</div>;
}

const shown = () => screen.getByTestId("view-all").textContent;

describe("useRecentChatsViewAllPath", () => {
    test("points View All at the Scheduled Tasks tab while a scheduled task's chat is open", () => {
        listedSessions.current = [{ id: "task-1", name: "Nightly report", source: "scheduler" }];
        renderWithProviders(<Probe />, { initialPath: "/chat/task-1", chatContextValues: { sessionId: "task-1" } });
        expect(shown()).toBe("/recent-chats?tab=scheduler");
    });

    test("points View All at the Shared with Me tab while a shared chat is open", () => {
        listedSessions.current = [];
        renderWithProviders(<Probe />, { initialPath: "/shared-chat/share-1", chatContextValues: { sessionId: "" } });
        expect(shown()).toBe("/recent-chats?tab=shared");
    });

    test("points View All at the Chats tab while an own chat is open", () => {
        listedSessions.current = [{ id: "chat-1", name: "Planning", source: "chat" }];
        renderWithProviders(<Probe />, { initialPath: "/chat/chat-1", chatContextValues: { sessionId: "chat-1" } });
        expect(shown()).toBe("/recent-chats");
    });
});
