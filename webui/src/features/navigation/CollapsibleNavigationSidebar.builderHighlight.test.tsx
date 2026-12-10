// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, screen } from "@testing-library/react";
import { LayoutGrid, Sparkles } from "lucide-react";
import { describe, expect, test, vi } from "vitest";

import type { NavItemConfig } from "@/types/nav";
import type { Session } from "@/types/session";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { CollapsibleNavigationSidebar } from "./CollapsibleNavigationSidebar";
import { BUILDER_NAV_ITEM_ID } from "./constants";

const listed = vi.hoisted(() => ({ sessions: [] as Partial<Session>[] }));

vi.mock("@/api/sessions", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/sessions")>()),
    useRecentSessions: () => ({
        data: listed.sessions,
        isLoading: false,
        isFetching: false,
        isError: false,
        refetch: vi.fn(),
    }),
}));

vi.mock("@/api/share", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/share")>()),
    useSharedWithMe: () => ({ data: [], isLoading: false }),
}));

const navItems: NavItemConfig[] = [
    {
        id: "systemManagement",
        label: "Builder",
        icon: LayoutGrid,
        position: "top",
        children: [{ id: BUILDER_NAV_ITEM_ID, label: "Quick Build", icon: Sparkles, route: "/builder", routeMatch: "/builder" }],
    },
];

function renderSidebar({ sessionId, isCollapsed }: { sessionId: string; isCollapsed: boolean }) {
    listed.sessions = [{ id: "builder-1", agentId: "Builder", name: "Inventory agent build", updatedAt: new Date().toISOString() }];
    renderWithProviders(<CollapsibleNavigationSidebar items={navItems} activeItemId={BUILDER_NAV_ITEM_ID} isCollapsed={isCollapsed} showRecentChats />, {
        initialPath: "/builder",
        featureFlags: { builder: true },
        configContextValues: { persistenceEnabled: true },
        chatContextValues: { sessionId },
    });
}

async function quickBuildItem() {
    const visible = screen.queryByRole("link", { name: "Quick Build" });
    if (visible) return visible;
    fireEvent.click(screen.getByRole("button", { name: "Builder" }));
    return screen.findByRole("link", { name: "Quick Build" });
}

describe("CollapsibleNavigationSidebar — Builder item next to a Builder chat", () => {
    test("leaves the Builder item unhighlighted while the open build's row is shown in Recent Chats", async () => {
        renderSidebar({ sessionId: "builder-1", isCollapsed: false });

        expect(screen.getByText("Inventory agent build")).toBeInTheDocument();
        expect(await quickBuildItem()).not.toHaveAttribute("aria-current");
        expect(screen.getByRole("button", { name: "Builder" })).not.toHaveAttribute("data-highlighted");
    });

    test("highlights the Builder item for a new build that is not in Recent Chats yet", async () => {
        renderSidebar({ sessionId: "builder-new", isCollapsed: false });

        expect(await quickBuildItem()).toHaveAttribute("aria-current", "page");
    });

    test("keeps the Builder group highlighted when the sidebar is collapsed and no chat rows are shown", () => {
        renderSidebar({ sessionId: "builder-1", isCollapsed: true });

        expect(screen.queryByText("Inventory agent build")).not.toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Builder" })).toHaveAttribute("data-highlighted", "true");
    });
});
