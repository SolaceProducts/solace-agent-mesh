// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import type { SharedWithMeItem } from "@/types/share";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { SharedChatsList } from "./RecentChatsPage";

const item = (over: Partial<SharedWithMeItem>): SharedWithMeItem => ({
    id: "share-1",
    title: "Shared Chat",
    ownerEmail: "owner@example.com",
    accessLevel: "resource_viewer",
    sharedAt: new Date(0).toISOString(),
    shareUrl: "https://example.com/share-1",
    ...over,
});

const renderList = (props: Partial<React.ComponentProps<typeof SharedChatsList>> = {}) => {
    const defaults = {
        sharedChats: [] as SharedWithMeItem[],
        isLoading: false,
        onMarkViewed: vi.fn(),
    };
    const merged = { ...defaults, ...props };
    renderWithProviders(<SharedChatsList {...merged} />);
    return merged;
};

describe("SharedChatsList", () => {
    test("renders neither the empty state nor any item while loading", () => {
        renderList({ isLoading: true });
        expect(screen.queryByText("No shared chats")).not.toBeInTheDocument();
    });

    test("renders the empty state when there are no shared chats", () => {
        renderList();
        expect(screen.getByText("No shared chats")).toBeInTheDocument();
    });

    test("every item is a link to its shared-chat view", () => {
        renderList({ sharedChats: [item({ id: "abc" }), item({ id: "edit", title: "Editable" })] });

        expect(screen.getByRole("link", { name: /shared chat/i })).toHaveAttribute("href", "/shared-chat/abc");
        expect(screen.getByRole("link", { name: /editable/i })).toHaveAttribute("href", "/shared-chat/edit");
    });

    test("shows the unseen indicator for a share the recipient has never opened", () => {
        renderList({ sharedChats: [item({ viewedAt: null })] });
        expect(screen.getByLabelText("Unseen updates")).toBeInTheDocument();
    });

    test("shows the unseen indicator when the owner changed the share after it was read", () => {
        renderList({
            sharedChats: [item({ sharedAt: new Date(2_000).toISOString(), viewedAt: new Date(1_000).toISOString() })],
        });
        expect(screen.getByLabelText("Unseen updates")).toBeInTheDocument();
    });

    test("hides the unseen indicator once the share has been opened", () => {
        renderList({
            sharedChats: [item({ sharedAt: new Date(1_000).toISOString(), viewedAt: new Date(2_000).toISOString() })],
        });
        expect(screen.queryByLabelText("Unseen updates")).not.toBeInTheDocument();
    });

    test("marks the share viewed when it is opened", async () => {
        const user = userEvent.setup();
        const { onMarkViewed } = renderList({ sharedChats: [item({ id: "abc" })] });

        await user.click(screen.getByText("Shared Chat"));

        expect(onMarkViewed).toHaveBeenCalledWith("abc");
    });

    test("selects only the share whose view is open", () => {
        renderWithProviders(<SharedChatsList sharedChats={[item({ id: "abc" }), item({ id: "other", title: "Other Share" })]} isLoading={false} onMarkViewed={vi.fn()} />, {
            initialPath: "/shared-chat/abc",
            chatContextValues: { sessionId: "own-chat" },
        });

        expect(screen.getByRole("link", { name: /shared chat/i })).toHaveAttribute("aria-current", "page");
        expect(screen.getByRole("link", { name: /other share/i })).not.toHaveAttribute("aria-current");
    });

    test("selects no share while an own chat is open", () => {
        renderWithProviders(<SharedChatsList sharedChats={[item({ id: "abc" })]} isLoading={false} onMarkViewed={vi.fn()} />, { initialPath: "/chat/own-chat", chatContextValues: { sessionId: "own-chat" } });

        expect(screen.getByRole("link", { name: /shared chat/i })).not.toHaveAttribute("aria-current");
    });
});
