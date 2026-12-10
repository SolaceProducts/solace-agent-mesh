// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

const mockUseSharedSession = vi.fn();
const markShareViewed = vi.fn();
const addNotification = vi.fn();
const providerProps: { onSwitchSession?: (sessionId: string) => void; previewInviteeId?: string | null } = {};

function LocationProbe() {
    return React.createElement("div", { "data-testid": "location-path" }, useLocation().pathname);
}

async function loadPage() {
    vi.resetModules();

    vi.doMock("@/features/share/hooks/useSharedSession", () => ({
        useSharedSession: mockUseSharedSession,
        formatDateYMD: (epochMs: number) => new Date(epochMs).toISOString().slice(0, 10),
    }));

    vi.doMock("@/api/share", () => ({
        useMarkShareViewed: () => ({ mutate: markShareViewed }),
        useUpdateShareSnapshot: () => ({ mutateAsync: vi.fn(), isPending: false, isError: false }),
    }));

    vi.doMock("@/features/chat", () => ({
        ChatMessage: () => React.createElement("div", { "data-testid": "chat-message" }),
    }));

    vi.doMock("@/features/share/SharedSidePanel", () => ({
        SharedSidePanel: () => React.createElement("div", { "data-testid": "side-panel" }),
    }));

    vi.doMock("@/features/share/SharedChatShareControl", () => ({
        SharedChatShareControl: ({ ownedSessionId, onNotify }: { ownedSessionId?: string | null; onNotify?: (message: string, type?: "success" | "info" | "warning") => void }) =>
            React.createElement("button", { "data-testid": "share-control", "data-owned-session-id": ownedSessionId ?? "", onClick: () => onNotify?.("Couldn't copy the link", "warning") }),
    }));

    vi.doMock("@/providers/SharedChatProvider", () => ({
        SharedChatProvider: ({ children, onSwitchSession, previewInviteeId }: { children: React.ReactNode; onSwitchSession?: (sessionId: string) => void; previewInviteeId?: string | null }) => {
            providerProps.onSwitchSession = onSwitchSession;
            providerProps.previewInviteeId = previewInviteeId;
            return React.createElement("div", null, children);
        },
    }));

    vi.doMock("@/common/layout/Header", () => ({
        Header: ({ title, buttons = [] }: { title: string; buttons?: React.ReactNode[] }) => React.createElement("header", { "data-testid": "header" }, title, ...buttons),
    }));

    const mod = await import("@/features/share/SharedChatViewPage");
    const helpers = await import("@/testing/helpers/renderWithProviders");
    const providers = await import("@/testing/providers/StoryProvider");
    return { Page: mod.SharedChatViewPage, renderWithProviders: helpers.renderWithProviders, StoryProvider: providers.StoryProvider };
}

describe("SharedChatViewPage", () => {
    let SharedChatViewPage: React.ComponentType;
    let renderWithProviders: Awaited<ReturnType<typeof loadPage>>["renderWithProviders"];
    let StoryProvider: Awaited<ReturnType<typeof loadPage>>["StoryProvider"];

    beforeEach(async () => {
        mockUseSharedSession.mockReset();
        markShareViewed.mockReset();
        addNotification.mockReset();
        ({ Page: SharedChatViewPage, renderWithProviders, StoryProvider } = await loadPage());
    });

    function renderPage() {
        return renderWithProviders(React.createElement(React.Fragment, null, React.createElement(SharedChatViewPage), React.createElement(LocationProbe)), { initialPath: "/shared-chat/share-abc", chatContextValues: { addNotification } });
    }

    test("shows spinner when loading", () => {
        mockUseSharedSession.mockReturnValue({
            loading: true,
            error: null,
            session: null,
        });

        renderPage();
        expect(screen.getByText("Loading shared chat...")).toBeInTheDocument();
    });

    test("shows error message when there is an error", () => {
        mockUseSharedSession.mockReturnValue({
            loading: false,
            error: "Access denied",
            session: null,
            navigate: vi.fn(),
        });

        renderPage();
        expect(screen.getByText("Unable to View Shared Chat")).toBeInTheDocument();
        expect(screen.getByText("Access denied")).toBeInTheDocument();
    });

    test("shows the no-access page instead of not found when the share refuses the viewer", () => {
        const navigate = vi.fn();
        mockUseSharedSession.mockReturnValue({
            loading: false,
            error: "You don't have access to this chat",
            isUnavailable: true,
            session: null,
            navigate,
        });

        renderPage();
        expect(screen.getByRole("heading", { name: "Shared session not found" })).toBeInTheDocument();
        expect(screen.queryByText("Shared Chat Not Found")).not.toBeInTheDocument();
        screen.getByRole("button", { name: "Go to Chat" }).click();
        expect(navigate).toHaveBeenCalled();
    });

    test("shows not found state when session is null without error", () => {
        mockUseSharedSession.mockReturnValue({
            loading: false,
            error: null,
            session: null,
            navigate: vi.fn(),
        });

        renderPage();
        expect(screen.getByText("Shared Chat Not Found")).toBeInTheDocument();
    });

    describe("shared-by stamp", () => {
        test("names the sharer from ownerEmail, not the anonymized task user", () => {
            mockUseSharedSession.mockReturnValue({
                loading: false,
                error: null,
                shareId: "share-abc",
                session: { title: "Q3 planning", ownerEmail: "jordan@example.com", tasks: [{ userId: "anonymous" }], createdAt: 0, isOwner: false, sessionId: null },
                messages: [],
                convertedArtifacts: [],
                ragData: null,
                sessionIdForProvider: "sess-1",
                lastMessageIndexByTaskId: new Map(),
                isSidePanelCollapsed: true,
                handleProviderTabOpen: vi.fn(),
                setSelectedTaskId: vi.fn(),
                handleForkChat: vi.fn(),
                isForking: false,
                navigate: vi.fn(),
            });

            renderPage();

            const header = screen.getByTestId("header");
            expect(header).toHaveTextContent("Shared by jordan@example.com");
            expect(header).not.toHaveTextContent("anonymous");
        });
    });

    describe("marking the share viewed", () => {
        const loadedSession = (shareId: string) => ({
            loading: false,
            error: null,
            shareId,
            session: { title: "Q3 planning", tasks: [], createdAt: 0, isOwner: false, sessionId: null },
            messages: [],
            convertedArtifacts: [],
            ragData: null,
            sessionIdForProvider: "sess-1",
            lastMessageIndexByTaskId: new Map(),
            isSidePanelCollapsed: true,
            handleProviderTabOpen: vi.fn(),
            setSelectedTaskId: vi.fn(),
            handleForkChat: vi.fn(),
            isForking: false,
            navigate: vi.fn(),
        });

        test("marks the share viewed once the share has loaded", () => {
            mockUseSharedSession.mockReturnValue(loadedSession("share-abc"));

            renderPage();

            expect(markShareViewed).toHaveBeenCalledTimes(1);
            expect(markShareViewed).toHaveBeenCalledWith("share-abc");
        });

        test("shows the share dialog's messages as app toasts", () => {
            mockUseSharedSession.mockReturnValue(loadedSession("share-abc"));
            renderPage();

            fireEvent.click(screen.getByTestId("share-control"));

            expect(addNotification).toHaveBeenCalledWith("Couldn't copy the link", "warning");
        });

        test.each([
            ["an invitee gets no owned chat, so no Share button", { isOwner: false, sessionId: null }, ""],
            ["the owner gets their chat to share", { isOwner: true, sessionId: "sess-owned" }, "sess-owned"],
        ])("passes the share control the chat only its owner may share: %s", (_name, ownership, wantOwnedSessionId) => {
            const loaded = loadedSession("share-abc");
            mockUseSharedSession.mockReturnValue({ ...loaded, session: { ...loaded.session, ...ownership } });
            renderPage();

            expect(screen.getByTestId("share-control")).toHaveAttribute("data-owned-session-id", wantOwnedSessionId);
        });

        test("does not mark viewed while still loading", () => {
            mockUseSharedSession.mockReturnValue({ loading: true, error: null, session: null, shareId: "share-abc", navigate: vi.fn() });

            renderPage();

            expect(markShareViewed).not.toHaveBeenCalled();
        });

        test("does not mark viewed when the share errored", () => {
            mockUseSharedSession.mockReturnValue({ loading: false, error: "Access denied", session: null, shareId: "share-abc", navigate: vi.fn() });

            renderPage();

            expect(markShareViewed).not.toHaveBeenCalled();
        });

        test("does not re-post when the page re-renders for the same share", () => {
            mockUseSharedSession.mockReturnValue(loadedSession("share-abc"));

            const tree = () => React.createElement(MemoryRouter, null, React.createElement(StoryProvider, { chatContextValues: { addNotification }, children: React.createElement(SharedChatViewPage) }));
            const { rerender } = render(tree());
            rerender(tree());

            expect(markShareViewed).toHaveBeenCalledTimes(1);
        });
    });

    describe("opening a chat from the shared view", () => {
        const viewedSession = () => ({
            loading: false,
            error: null,
            shareId: "share-abc",
            session: { title: "Q3 planning", tasks: [], createdAt: 0, isOwner: false, sessionId: null },
            messages: [],
            convertedArtifacts: [],
            ragData: null,
            sessionIdForProvider: "sess-shared",
            lastMessageIndexByTaskId: new Map(),
            isSidePanelCollapsed: true,
            handleProviderTabOpen: vi.fn(),
            setSelectedTaskId: vi.fn(),
            handleForkChat: vi.fn(),
            isForking: false,
            navigate: vi.fn(),
        });

        test("a session switch from inside the shared view navigates to /chat/:id", () => {
            mockUseSharedSession.mockReturnValue(viewedSession());

            renderPage();
            act(() => providerProps.onSwitchSession?.("sess-9"));

            expect(screen.getByTestId("location-path")).toHaveTextContent("/chat/sess-9");
        });
    });

    describe("snapshot cutoff", () => {
        const SNAPSHOT_TIME = "2024-01-02T10:30:00.000Z";
        const sessionWith = (session: Record<string, unknown>) => ({
            loading: false,
            error: null,
            shareId: "share-abc",
            session: { title: "Q3 planning", tasks: [], createdAt: 0, snapshotTime: SNAPSHOT_TIME, isOwner: false, sessionId: null, ...session },
            messages: [],
            convertedArtifacts: [],
            ragData: null,
            sessionIdForProvider: "sess-1",
            lastMessageIndexByTaskId: new Map(),
            isSidePanelCollapsed: true,
            handleProviderTabOpen: vi.fn(),
            setSelectedTaskId: vi.fn(),
            handleForkChat: vi.fn(),
            isForking: false,
            navigate: vi.fn(),
        });

        test("tells a viewer which point in time they see and shows no preview banner", () => {
            mockUseSharedSession.mockReturnValue(sessionWith({}));

            renderPage();

            expect(screen.getByTestId("sharedSnapshotViewerNote")).toHaveTextContent(/^You're seeing a snapshot of this chat from .+\. The owner may have continued it since\.$/);
            expect(screen.queryByTestId("sharedOwnerPreviewBanner")).not.toBeInTheDocument();
            expect(screen.getByText("This chat is read-only. To build off of it, continue a new conversation.")).toBeInTheDocument();
            expect(screen.getByRole("button", { name: /Continue in New Chat/i })).toBeInTheDocument();
        });

        test("shows the owner a preview with Go to Chat instead of the viewer's read-only bar", async () => {
            const loaded = sessionWith({ isOwner: true, sessionId: "sess-own", hasUnsharedMessages: false });
            mockUseSharedSession.mockReturnValue(loaded);

            renderPage();

            const banner = screen.getByTestId("sharedOwnerPreviewBanner");
            expect(screen.queryByTestId("sharedSnapshotViewerNote")).not.toBeInTheDocument();
            expect(screen.queryByRole("button", { name: /Continue in New Chat/i })).not.toBeInTheDocument();
            expect(screen.getByText("Owner")).toBeInTheDocument();
            expect(screen.getByTestId("share-control")).toHaveAttribute("data-owned-session-id", "sess-own");

            fireEvent.click(within(banner).getByRole("button", { name: "Go to Chat" }));

            expect(loaded.navigate).toHaveBeenCalledWith("/chat/sess-own");
        });

        test("gives file previews and downloads the snapshot of the person the owner previews", () => {
            mockUseSharedSession.mockReturnValue({ ...sessionWith({ isOwner: true, sessionId: "sess-own", previewOf: { userEmail: "bob@example.com" } }), previewInviteeId: "invitee-7" });

            renderPage();

            expect(providerProps.previewInviteeId).toBe("invitee-7");
        });
    });
});
