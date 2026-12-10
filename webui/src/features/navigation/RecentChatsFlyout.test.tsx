// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

const handleSwitchSession = vi.fn();
const markShareViewed = vi.fn();

type MockShared = { id: string; title: string; ownerEmail: string; accessLevel: string; sharedAt: string; shareUrl: string; viewedAt?: string | null };

let mockSessions: Array<{ id: string; name: string | null; updatedAt: string; agentId?: string; source?: string }> = [];
let mockShared: MockShared[] = [];
let mockChatSharing = true;
let mockBuilderEnabled = true;
let mockLoading = false;
let mockError = false;
let mockSharedLoading = false;
let mockSharedError = false;
let mockAgentSessionRoutes: Record<string, string> = {};
let mockExcludeAgentIds: string[] = [];
let mockSessionId = "";

function LocationProbe() {
    const loc = useLocation();
    return (
        <>
            <div data-testid="location-path">{loc.pathname}</div>
            <div data-testid="location-search">{loc.search}</div>
        </>
    );
}

const APP_CONTEXT_MODULES = ["@/hooks/useIsChatSharingEnabled", "@/hooks/useBuilderEnabled", "@/providers/contexts/ChatContext", "@/providers/contexts/ThemeContext"];

async function loadFlyout({ withAppContexts = false }: Readonly<{ withAppContexts?: boolean }> = {}) {
    vi.resetModules();

    vi.doMock("@/api/sessions", () => ({
        useRecentSessions: () => ({ data: mockSessions, isLoading: mockLoading, isError: mockError }),
    }));

    vi.doMock("@/api/share", () => ({
        useSharedWithMe: () => ({ data: mockShared, isLoading: mockSharedLoading, isError: mockSharedError }),
        useMarkShareViewed: () => ({ mutate: markShareViewed }),
    }));

    if (withAppContexts) APP_CONTEXT_MODULES.forEach(module => vi.doUnmock(module));
    else mockAppContexts();

    vi.doMock("@/features/chat/SessionIcon", () => ({
        SessionIcon: () => <span data-testid="session-icon" />,
    }));

    const mod = await import("@/features/navigation/RecentChatsFlyout");
    return mod.RecentChatsFlyout;
}

function mockAppContexts() {
    vi.doMock("@/hooks/useIsChatSharingEnabled", () => ({
        useIsChatSharingEnabled: () => mockChatSharing,
    }));

    vi.doMock("@/hooks/useBuilderEnabled", () => ({
        useBuilderEnabled: () => mockBuilderEnabled,
    }));

    vi.doMock("@/providers/contexts/ChatContext", () => ({
        useChatContext: () => ({
            handleSwitchSession,
            sessionId: mockSessionId,
            agentSessionRoutes: mockAgentSessionRoutes,
            sessionListExcludeAgentIds: mockExcludeAgentIds,
        }),
    }));

    vi.doMock("@/providers/contexts/ThemeContext", () => ({
        useThemeContext: () => ({
            currentTheme: "light",
            themes: [],
            setTheme: () => {},
            toggleTheme: () => {},
        }),
    }));
}

async function renderFlyout(startPath = "/start") {
    const RecentChatsFlyout = await loadFlyout();
    return render(
        <MemoryRouter initialEntries={[startPath]}>
            <Routes>
                <Route
                    path={startPath}
                    element={
                        <>
                            <RecentChatsFlyout />
                            <LocationProbe />
                        </>
                    }
                />
                <Route path="/chat/:sessionId?" element={<LocationProbe />} />
                <Route path="/shared-chat/:shareId" element={<LocationProbe />} />
                <Route path="/recent-chats" element={<LocationProbe />} />
            </Routes>
        </MemoryRouter>
    );
}

async function renderFlyoutAt(path: string) {
    const RecentChatsFlyout = await loadFlyout({ withAppContexts: true });
    const { renderWithProviders } = await import("@/testing/helpers/renderWithProviders");
    return renderWithProviders(<RecentChatsFlyout />, {
        initialPath: path,
        featureFlags: { builder: mockBuilderEnabled, chat_sharing: mockChatSharing },
        configContextValues: { persistenceEnabled: true, identityServiceType: "local" },
        chatContextValues: { sessionId: mockSessionId, handleSwitchSession, agentSessionRoutes: mockAgentSessionRoutes, sessionListExcludeAgentIds: mockExcludeAgentIds },
    });
}

function makeSession(id: string, name: string | null, iso: string, agentId?: string) {
    return { id, name, updatedAt: iso, agentId };
}

describe("RecentChatsFlyout", () => {
    beforeEach(() => {
        handleSwitchSession.mockReset();
        markShareViewed.mockReset();
        mockSessions = [];
        mockShared = [];
        mockChatSharing = true;
        mockBuilderEnabled = true;
        mockLoading = false;
        mockError = false;
        mockSharedLoading = false;
        mockSharedError = false;
        mockAgentSessionRoutes = {};
        mockExcludeAgentIds = [];
        mockSessionId = "";
    });

    test("renders the icon button with the Recent Chats label", async () => {
        await renderFlyout();
        const button = screen.getByRole("button", { name: /recent chats/i });
        expect(button).toBeInTheDocument();
    });

    test("clicking the icon opens the Recent Chats tab that holds the open chat", async () => {
        const user = userEvent.setup();
        mockSessions = [{ id: "task-1", name: "Nightly report", updatedAt: new Date().toISOString(), source: "scheduler" }];
        mockSessionId = "task-1";
        await renderFlyout("/chat/task-1");

        await user.click(screen.getByRole("button", { name: /recent chats/i }));
        expect(await screen.findByText("/recent-chats", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(screen.getByTestId("location-search").textContent).toBe("?tab=scheduler");
    });

    test("clicking the icon navigates to /recent-chats", async () => {
        const user = userEvent.setup();
        await renderFlyout();

        await user.click(screen.getByRole("button", { name: /recent chats/i }));
        expect(await screen.findByText("/recent-chats", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
    });

    test("hovering the icon opens a flyout that lists recent sessions", async () => {
        mockSessions = [makeSession("s1", "Session One", "2024-01-01T00:00:00Z"), makeSession("s2", "Session Two", "2024-01-02T00:00:00Z")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            expect(screen.getByRole("link", { name: /session one/i })).toBeInTheDocument();
        });
        expect(screen.getByRole("link", { name: /session two/i })).toBeInTheDocument();
    });

    test("caps at 8 items even if more are returned", async () => {
        mockSessions = Array.from({ length: 12 }, (_, i) => makeSession(`s${i}`, `Session ${i}`, new Date(Date.now() - i * 1000).toISOString()));
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            const sessionLinks = screen.getAllByRole("link").filter(b => /^Session \d+$/.test(b.textContent ?? ""));
            expect(sessionLinks).toHaveLength(8);
        });
    });

    test("a session row is a link that opens /chat/:id in the tab", async () => {
        mockSessions = [makeSession("s-target", "Pick Me", "2024-01-01T00:00:00Z")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));
        const item = await screen.findByRole("link", { name: /pick me/i });
        expect(item).toHaveAttribute("href", "/chat/s-target");
        await user.click(item);

        expect(await screen.findByText("/chat/s-target", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(handleSwitchSession).not.toHaveBeenCalled();
    });

    test("clicking an ephemeral test session dispatches agent-session-navigate and does NOT call handleSwitchSession", async () => {
        mockAgentSessionRoutes = { Builder: "/builder" };
        mockSessions = [makeSession("s-builder", "Builder Chat", "2024-01-01T00:00:00Z", "__test__tide")];
        const eventSpy = vi.fn();
        window.addEventListener("agent-session-navigate", eventSpy as EventListener);

        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));
        await user.click(await screen.findByRole("button", { name: /builder chat/i }));

        expect(eventSpy).toHaveBeenCalledTimes(1);
        const event = eventSpy.mock.calls[0][0] as CustomEvent<{ sessionId: string; route: string; agentId?: string; isEphemeralTest?: boolean }>;
        expect(event.detail).toEqual({ sessionId: "s-builder", route: "/builder", agentId: "__test__tide", isEphemeralTest: false });
        expect(handleSwitchSession).not.toHaveBeenCalled();

        window.removeEventListener("agent-session-navigate", eventSpy as EventListener);
    });

    test("filters out sessions whose agentId is in sessionListExcludeAgentIds", async () => {
        mockExcludeAgentIds = ["agent-x"];
        mockSessions = [makeSession("keep-1", "Keep Me", "2024-01-01T00:00:00Z"), makeSession("hide-1", "Hide Me", "2024-01-02T00:00:00Z", "agent-x")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            expect(screen.getByRole("link", { name: /keep me/i })).toBeInTheDocument();
        });
        expect(screen.queryByRole("link", { name: /hide me/i })).not.toBeInTheDocument();
    });

    test("hides Builder sessions when the user lacks Builder access", async () => {
        mockBuilderEnabled = false;
        mockSessions = [makeSession("keep-1", "Keep Me", "2024-01-01T00:00:00Z"), makeSession("builder-1", "Builder Chat", "2024-01-02T00:00:00Z", "Builder")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            expect(screen.getByRole("link", { name: /keep me/i })).toBeInTheDocument();
        });
        expect(screen.queryByRole("button", { name: /builder chat/i })).not.toBeInTheDocument();
    });

    test("shows Builder sessions as links to their Builder URL when the user has Builder access", async () => {
        mockBuilderEnabled = true;
        mockAgentSessionRoutes = { Builder: "/builder" };
        mockSessions = [makeSession("builder-1", "Builder Chat", "2024-01-02T00:00:00Z", "Builder")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            expect(screen.getByRole("link", { name: /builder chat/i })).toHaveAttribute("href", "/builder/builder-1");
        });
    });

    test("shows a spinner while sessions are loading", async () => {
        mockLoading = true;
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));

        await waitFor(() => {
            expect(screen.queryByText(/no recent chats/i)).not.toBeInTheDocument();
        });
        expect(screen.queryAllByTestId("session-icon")).toHaveLength(0);
    });

    test("shows an error state when the sessions query fails", async () => {
        mockError = true;
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));
        expect(await screen.findByText(/could not load chats/i)).toBeInTheDocument();
    });

    test("shows empty state when there are no recent sessions", async () => {
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));
        expect(await screen.findByText(/no recent chats/i)).toBeInTheDocument();
    });

    test.each([
        ["null", null],
        ["empty string", ""],
        ["whitespace only", "   "],
    ])('renders "New Chat" when session.name is %s', async (_label, nameValue) => {
        mockSessions = [makeSession("s-blank", nameValue, "2024-01-01T00:00:00Z")];
        const user = userEvent.setup();
        await renderFlyout();

        await user.hover(screen.getByRole("button", { name: /recent chats/i }));
        await waitFor(() => {
            expect(screen.getByRole("link", { name: /new chat/i })).toBeInTheDocument();
        });
    });

    describe("chats shared with me", () => {
        const makeShared = (over: Partial<MockShared> = {}): MockShared => ({
            id: "sh-1",
            title: "Shared Chat",
            ownerEmail: "owner@example.com",
            accessLevel: "resource_viewer",
            sharedAt: "2024-01-05T00:00:00Z",
            shareUrl: "https://example.com/sh-1",
            ...over,
        });

        test("lists shared chats alongside the user's own sessions", async () => {
            mockSessions = [makeSession("s1", "My Session", "2024-01-01T00:00:00Z")];
            mockShared = [makeShared()];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            expect(await screen.findByRole("link", { name: /shared chat/i })).toBeInTheDocument();
            expect(screen.getByRole("link", { name: /my session/i })).toBeInTheDocument();
        });

        test("omits shared chats when chat sharing is disabled", async () => {
            mockChatSharing = false;
            mockSessions = [makeSession("s1", "My Session", "2024-01-01T00:00:00Z")];
            mockShared = [makeShared()];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            await waitFor(() => {
                expect(screen.getByRole("link", { name: /my session/i })).toBeInTheDocument();
            });
            expect(screen.queryByRole("link", { name: /shared chat/i })).not.toBeInTheDocument();
        });

        test("shows the unseen indicator for a share the recipient never opened", async () => {
            mockShared = [makeShared({ viewedAt: null })];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            expect(await screen.findByLabelText("Unseen updates")).toBeInTheDocument();
        });

        test("hides the unseen indicator once the share has been opened", async () => {
            mockShared = [makeShared({ sharedAt: "2024-01-05T00:00:00Z", viewedAt: "2024-01-06T00:00:00Z" })];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            await waitFor(() => {
                expect(screen.getByRole("link", { name: /shared chat/i })).toBeInTheDocument();
            });
            expect(screen.queryByLabelText("Unseen updates")).not.toBeInTheDocument();
        });

        test("a newly shared chat sorts above older owned sessions", async () => {
            mockSessions = [makeSession("s1", "Older Session", "2024-01-01T00:00:00Z")];
            mockShared = [makeShared({ title: "Newer Shared", sharedAt: "2024-02-01T00:00:00Z" })];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));
            await screen.findByRole("link", { name: /newer shared/i });

            const rows = screen.getAllByRole("listitem");
            expect(rows[0].textContent).toContain("Newer Shared");
        });

        test("caps the merged list at 8 rows", async () => {
            mockSessions = Array.from({ length: 6 }, (_, i) => makeSession(`s${i}`, `Session ${i}`, new Date(Date.UTC(2024, 0, 10 + i)).toISOString()));
            mockShared = Array.from({ length: 6 }, (_, i) => makeShared({ id: `sh-${i}`, title: `Shared ${i}`, sharedAt: new Date(Date.UTC(2024, 0, 1 + i)).toISOString() }));
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));
            await screen.findByRole("link", { name: /session 5/i });

            expect(screen.getAllByRole("listitem")).toHaveLength(8);
        });

        test("opening a viewer share marks it viewed and routes to the shared view", async () => {
            mockShared = [makeShared({ id: "sh-open" })];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));
            const link = await screen.findByRole("link", { name: /shared chat/i });
            expect(link).toHaveAttribute("href", "/shared-chat/sh-open");
            await user.click(link);

            expect(markShareViewed).toHaveBeenCalledWith("sh-open");
            expect(handleSwitchSession).not.toHaveBeenCalled();
            expect(await screen.findByText("/shared-chat/sh-open", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        });

        test("an editor share links to the shared view like any other share", async () => {
            mockShared = [makeShared({ id: "sh-edit", accessLevel: "resource_editor" })];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));
            await user.click(await screen.findByRole("link", { name: /shared chat/i }));

            expect(markShareViewed).toHaveBeenCalledWith("sh-edit");
            expect(handleSwitchSession).not.toHaveBeenCalled();
            expect(await screen.findByText("/shared-chat/sh-edit", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        });

        test("a shared chat alone is enough to avoid the empty state", async () => {
            mockShared = [makeShared()];
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            await waitFor(() => {
                expect(screen.getByRole("link", { name: /shared chat/i })).toBeInTheDocument();
            });
            expect(screen.queryByText(/no recent chats/i)).not.toBeInTheDocument();
        });

        test("waits for shared chats to load before showing the empty state", async () => {
            mockSharedLoading = true;
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            expect(await screen.findByText("Recent Chats", { selector: "span" })).toBeInTheDocument();
            expect(screen.queryByText(/no recent chats/i)).not.toBeInTheDocument();
        });

        test("shows the error state when shared chats fail to load and there are no own chats", async () => {
            mockSharedError = true;
            const user = userEvent.setup();
            await renderFlyout();

            await user.hover(screen.getByRole("button", { name: /recent chats/i }));

            expect(await screen.findByText(/could not load chats/i)).toBeInTheDocument();
        });
    });

    describe("the selected row", () => {
        const shared = { id: "sh-1", title: "Shared Chat", ownerEmail: "owner@example.com", accessLevel: "resource_viewer", sharedAt: "2024-01-05T00:00:00Z", shareUrl: "https://example.com/sh-1", viewedAt: "2024-01-06T00:00:00Z" };
        const selectedRows = () => screen.getAllByRole("listitem").flatMap(item => Array.from(item.querySelectorAll('[aria-current="page"]')));

        beforeEach(() => {
            mockSessions = [makeSession("s1", "Provider Chat", "2024-01-02T00:00:00Z"), makeSession("s2", "Other Chat", "2024-01-01T00:00:00Z")];
            mockShared = [shared];
            mockSessionId = "s1";
        });

        async function openFlyoutAt(path: string) {
            const user = userEvent.setup();
            await renderFlyoutAt(path);
            await user.hover(screen.getByRole("button", { name: /recent chats/i }));
            await screen.findByRole("link", { name: /shared chat/i });
        }

        test("on a shared chat only that shared row is selected, not the provider's chat", async () => {
            await openFlyoutAt("/shared-chat/sh-1");
            expect(selectedRows()).toEqual([screen.getByRole("link", { name: /shared chat/i })]);
        });

        test("on a page that shows no chat nothing is selected, even with a chat open in the provider", async () => {
            await openFlyoutAt("/projects/p1");
            expect(selectedRows()).toEqual([]);
        });

        test("on a chat URL only that chat is selected", async () => {
            await openFlyoutAt("/chat/s2");
            expect(selectedRows()).toEqual([screen.getByRole("link", { name: /other chat/i })]);
        });

        test("on the Builder the provider's Builder session is selected", async () => {
            mockAgentSessionRoutes = { Builder: "/builder" };
            mockSessions = [makeSession("b1", "Builder Chat", "2024-01-03T00:00:00Z", "Builder"), ...mockSessions];
            mockSessionId = "b1";
            await openFlyoutAt("/builder");
            expect(selectedRows()).toEqual([screen.getByRole("link", { name: /builder chat/i })]);
        });
    });
});
