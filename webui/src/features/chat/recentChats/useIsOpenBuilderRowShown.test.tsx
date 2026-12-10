// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import type { Session } from "@/types/session";
import type { SharedWithMeItem } from "@/types/share";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { useIsOpenBuilderRowShown } from "./useIsOpenBuilderRowShown";

const listed = vi.hoisted(() => ({ sessions: [] as Partial<Session>[], shared: [] as Partial<SharedWithMeItem>[] }));

vi.mock("@/api/sessions", () => ({
    useRecentSessions: () => ({ data: listed.sessions, isLoading: false }),
}));

vi.mock("@/api/share", () => ({
    useSharedWithMe: () => ({ data: listed.shared, isLoading: false }),
}));

vi.mock("@/hooks", async () => {
    const actual = await vi.importActual<typeof import("@/hooks")>("@/hooks");
    return { ...actual, useBuilderEnabled: () => true, useIsChatSharingEnabled: () => true };
});

function Probe({ enabled = true }: Readonly<{ enabled?: boolean }>) {
    return <div data-testid="shown">{String(useIsOpenBuilderRowShown({ maxItems: 16, enabled }))}</div>;
}

const shown = () => screen.getByTestId("shown").textContent;
const minutesAgo = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const sharedChat = (index: number): Partial<SharedWithMeItem> => ({ id: `share-${index}`, title: `Shared ${index}`, sharedAt: minutesAgo(index) });

describe("useIsOpenBuilderRowShown", () => {
    test("is true on the Builder page when its open session is a shown Builder chat row", () => {
        listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "My build", updatedAt: minutesAgo(1) }];
        listed.shared = [];
        renderWithProviders(<Probe />, { initialPath: "/builder", chatContextValues: { sessionId: "builder-1" } });
        expect(shown()).toBe("true");
    });

    test("is false on the Builder page for a new build that is not listed yet", () => {
        listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "My build", updatedAt: minutesAgo(1) }];
        listed.shared = [];
        renderWithProviders(<Probe />, { initialPath: "/builder", chatContextValues: { sessionId: "builder-new" } });
        expect(shown()).toBe("false");
    });

    test("is false when newer shared chats push the open build's row off the list", () => {
        listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "My build", updatedAt: minutesAgo(100) }];
        listed.shared = Array.from({ length: 16 }, (_, index) => sharedChat(index + 1));
        renderWithProviders(<Probe />, { initialPath: "/builder", chatContextValues: { sessionId: "builder-1" } });
        expect(shown()).toBe("false");
    });

    test("is false while disabled, even when the open build's session is cached", () => {
        listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "My build", updatedAt: minutesAgo(1) }];
        listed.shared = [];
        renderWithProviders(<Probe enabled={false} />, { initialPath: "/builder", chatContextValues: { sessionId: "builder-1" } });
        expect(shown()).toBe("false");
    });

    test("is false on the Builder page while the open session is still a regular chat, before the new build starts", () => {
        listed.sessions = [{ id: "chat-1", name: "Regular chat", updatedAt: minutesAgo(1) }];
        listed.shared = [];
        renderWithProviders(<Probe />, { initialPath: "/builder", chatContextValues: { sessionId: "chat-1" } });
        expect(shown()).toBe("false");
    });

    test("is false when no session is open", () => {
        listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "My build", updatedAt: minutesAgo(1) }];
        listed.shared = [];
        renderWithProviders(<Probe />, { initialPath: "/builder", chatContextValues: { sessionId: "" } });
        expect(shown()).toBe("false");
    });
});
