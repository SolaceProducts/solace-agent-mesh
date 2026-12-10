// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

const mockUseSharedSession = vi.fn();
const updateSnapshot = vi.fn();
const shareControlProps: { onNotify?: (message: string, type?: "success" | "info" | "warning") => void } = {};

describe("SharedSessionPage", () => {
    let SharedSessionPage: React.ComponentType;

    beforeEach(async () => {
        vi.resetModules();
        mockUseSharedSession.mockReset();
        updateSnapshot.mockReset();
        updateSnapshot.mockResolvedValue({ snapshotTime: "2024-02-01T00:00:00.000Z" });

        vi.doMock("@/api/share", async importOriginal => ({
            ...(await importOriginal<typeof import("@/api/share")>()),
            useUpdateShareSnapshot: () => ({ mutateAsync: updateSnapshot, isPending: false, isError: false }),
        }));

        vi.doMock("@/features/share/hooks/useSharedSession", () => ({
            useSharedSession: mockUseSharedSession,
            formatDateYMD: (epochMs: number) => new Date(epochMs).toISOString().slice(0, 10),
        }));

        vi.doMock("@/features/chat", () => ({
            ChatMessage: () => React.createElement("div", { "data-testid": "chat-message" }),
        }));

        vi.doMock("@/features/share/SharedChatShareControl", () => ({
            SharedChatShareControl: (props: typeof shareControlProps) => {
                Object.assign(shareControlProps, props);
                return React.createElement("span", { role: "button" }, "Share");
            },
        }));

        vi.doMock("@/features/share/SharedSidePanel", () => ({
            SharedSidePanel: () => React.createElement("div", { "data-testid": "side-panel" }),
        }));

        vi.doMock("@/providers/SharedChatProvider", () => ({
            SharedChatProvider: ({ children }: { children: React.ReactNode }) => React.createElement("div", null, children),
        }));

        const mod = await import("@/features/share/SharedSessionPage");
        SharedSessionPage = mod.SharedSessionPage;
    });

    function renderPage() {
        const queryClient = new QueryClient({
            defaultOptions: { queries: { retry: false } },
        });
        return render(React.createElement(QueryClientProvider, { client: queryClient }, React.createElement(MemoryRouter, null, React.createElement(SharedSessionPage))));
    }

    test("shows spinner when loading", () => {
        mockUseSharedSession.mockReturnValue({
            loading: true,
            error: null,
            session: null,
        });

        renderPage();
        expect(screen.getByText("Loading shared session...")).toBeInTheDocument();
    });

    test("shows error message when there is an error", () => {
        mockUseSharedSession.mockReturnValue({
            loading: false,
            error: "Session access denied",
            session: null,
            navigate: vi.fn(),
        });

        renderPage();
        expect(screen.getByText("Unable to View Shared Session")).toBeInTheDocument();
        expect(screen.getByText("Session access denied")).toBeInTheDocument();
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
        expect(screen.queryByText("Shared Session Not Found")).not.toBeInTheDocument();
        screen.getByRole("button", { name: "Go Home" }).click();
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
        expect(screen.getByText("Shared Session Not Found")).toBeInTheDocument();
    });

    function makeLoadedSession(overrides: Record<string, unknown> = {}) {
        return {
            loading: false,
            error: null,
            session: {
                title: "My Shared Session",
                createdAt: "2023-11-14T22:13:20.000Z",
                snapshotTime: null,
                ownerEmail: "alice@example.com",
                tasks: [{ userId: "anonymous" }],
            },
            messages: [
                {
                    isUser: true,
                    parts: [{ kind: "text", text: "Hello" }],
                    taskId: "task-1",
                    metadata: { messageId: "msg-1" },
                },
                {
                    isUser: false,
                    parts: [{ kind: "text", text: "Hi there" }],
                    taskId: "task-1",
                    metadata: { messageId: "msg-2" },
                },
            ],
            lastMessageIndexByTaskId: new Map([["task-1", 1]]),
            navigate: vi.fn(),
            shareId: "share-123",
            sessionIdForProvider: "session-456",
            convertedArtifacts: [],
            ragData: {},
            handleProviderTabOpen: vi.fn(),
            setSelectedTaskId: vi.fn(),
            selectedTaskId: null,
            isSidePanelCollapsed: false,
            activeSidePanelTab: "files",
            setActiveSidePanelTab: vi.fn(),
            toggleSidePanel: vi.fn(),
            openSidePanelTab: vi.fn(),
            hasRagSources: false,
            handleSharedArtifactDownload: vi.fn(),
            handleForkChat: vi.fn(),
            isForking: false,
            ...overrides,
        };
    }

    test("renders session title when loaded", () => {
        mockUseSharedSession.mockReturnValue(makeLoadedSession());

        renderPage();
        expect(screen.getByText("My Shared Session")).toBeInTheDocument();
    });

    test("offers a Share button in the header so viewers can copy the link", () => {
        mockUseSharedSession.mockReturnValue(makeLoadedSession());

        renderPage();
        expect(screen.getByRole("button", { name: /^Share$/ })).toBeInTheDocument();
    });

    test("uses the shared session header with a Back action that returns home", () => {
        const navigate = vi.fn();
        mockUseSharedSession.mockReturnValue(makeLoadedSession({ navigate }));

        renderPage();
        expect(screen.getByRole("heading", { level: 1, name: "My Shared Session" })).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /^menu$/i })).not.toBeInTheDocument();
        screen.getByRole("button", { name: "Back" }).click();
        expect(navigate).toHaveBeenCalledWith("/");
    });

    test("fork button click triggers handleForkChat", async () => {
        const handleForkChat = vi.fn();
        mockUseSharedSession.mockReturnValue(makeLoadedSession({ handleForkChat }));

        renderPage();
        const forkButton = screen.getByRole("button", { name: /Continue in New Chat/i });
        forkButton.click();
        expect(handleForkChat).toHaveBeenCalledTimes(1);
    });

    test("read-only banner is shown", () => {
        mockUseSharedSession.mockReturnValue(makeLoadedSession());

        renderPage();
        expect(screen.getByText("This chat is read-only. To build off of it, continue a new conversation.")).toBeInTheDocument();
    });

    test("shows the sharer's email, not the anonymized task user, when no snapshot time", () => {
        mockUseSharedSession.mockReturnValue(makeLoadedSession());

        renderPage();
        expect(screen.getByText("alice@example.com")).toBeInTheDocument();
        expect(screen.queryByText("anonymous")).not.toBeInTheDocument();
    });

    test("shows the cutoff time in the header and tells viewers the owner may have continued", () => {
        const session = makeLoadedSession();
        (session.session as Record<string, unknown>).snapshotTime = "2024-01-02T10:30:00.000Z";
        mockUseSharedSession.mockReturnValue(session);

        renderPage();
        expect(screen.getByText(/Snapshot from/)).toBeInTheDocument();
        expect(screen.getByTestId("sharedSnapshotViewerNote")).toHaveTextContent(/^You're seeing a snapshot of this chat from .+\. The owner may have continued it since\.$/);
        expect(screen.queryByTestId("sharedOwnerPreviewBanner")).not.toBeInTheDocument();
        expect(screen.getByText("Viewer")).toBeInTheDocument();
    });

    function makeOwnerSession(hasUnsharedMessages: boolean, generalAccess: "invited" | "organization" = "organization") {
        const navigate = vi.fn();
        const base = makeLoadedSession();
        const loaded = makeLoadedSession({ navigate, session: { ...base.session, snapshotTime: "2024-01-02T10:30:00.000Z", isOwner: true, sessionId: "session-456", hasUnsharedMessages, generalAccess } });
        return { loaded, navigate };
    }

    test("shows the owner a preview with unshared messages and shares them in one call", async () => {
        const { loaded } = makeOwnerSession(true);
        mockUseSharedSession.mockReturnValue(loaded);

        renderPage();
        const banner = screen.getByTestId("sharedOwnerPreviewBanner");
        expect(banner).toHaveTextContent(/^Preview — people in your organization you haven't invited see this snapshot from .+\. Newer messages aren't in it yet\./);
        expect(screen.getByText("Owner")).toBeInTheDocument();
        expect(screen.queryByText("Viewer")).not.toBeInTheDocument();
        expect(screen.queryByTestId("sharedSnapshotViewerNote")).not.toBeInTheDocument();

        await userEvent.click(within(banner).getByRole("button", { name: "Update Snapshot" }));

        expect(updateSnapshot).toHaveBeenCalledTimes(1);
        expect(updateSnapshot).toHaveBeenCalledWith({ shareId: "share-123" });
        expect(await screen.findByText("Snapshot updated")).toBeInTheDocument();
    });

    test("tells the owner on this page when updating the snapshot fails", async () => {
        updateSnapshot.mockRejectedValue(new Error("locked"));
        mockUseSharedSession.mockReturnValue(makeOwnerSession(true).loaded);

        renderPage();
        await userEvent.click(within(screen.getByTestId("sharedOwnerPreviewBanner")).getByRole("button", { name: "Update Snapshot" }));

        expect(await screen.findByText(/^Couldn't update the snapshot/)).toBeInTheDocument();
    });

    test("shows the owner a whole-chat preview without a share button and offers Go to Chat", async () => {
        const { loaded, navigate } = makeOwnerSession(false, "invited");
        mockUseSharedSession.mockReturnValue(loaded);

        renderPage();
        const banner = screen.getByTestId("sharedOwnerPreviewBanner");
        expect(banner).toHaveTextContent(/^Preview — this is the link's snapshot from .+\. It's up to date\. Only people you invite can open the link, and each sees their own snapshot\./);
        expect(within(banner).queryByRole("button", { name: "Update Snapshot" })).not.toBeInTheDocument();
        expect(screen.getByRole("main")).not.toContainElement(banner);
        expect(screen.queryByText("This chat is read-only. To build off of it, continue a new conversation.")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Continue in New Chat/i })).not.toBeInTheDocument();

        await userEvent.click(within(banner).getByRole("button", { name: "Go to Chat" }));

        expect(navigate).toHaveBeenCalledWith("/chat/session-456");
    });

    test("shows empty state when there are no messages", () => {
        mockUseSharedSession.mockReturnValue(makeLoadedSession({ messages: [] }));

        renderPage();
        expect(screen.getByText("No messages in this session.")).toBeInTheDocument();
    });
});
