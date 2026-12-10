// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter, Route, Routes, useLocation, useNavigate } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { EPHEMERAL_TEST_AGENT_NAME_PREFIX } from "@/utils/agentUtils";

import { Button } from "@/ui";

const handleSwitchSession = vi.fn();
const updateSessionName = vi.fn(() => Promise.resolve());
const markShareViewed = vi.fn();
const markSessionViewed = vi.fn();

let mockSessions: Array<{ id: string; name: string; updatedAt: string; agentId?: string }> = [];
let mockShared: Array<{ id: string; title: string; ownerEmail: string; accessLevel: string; sharedAt: string; shareUrl: string; viewedAt?: string | null }> = [];
let chatSharing = true;
let builderAccess = true;
let pinnedAgent: string | null = null;

function LocationProbe() {
    const loc = useLocation();
    return <div data-testid="location-path">{loc.pathname}</div>;
}

async function loadList() {
    vi.resetModules();

    vi.doMock("@/api/sessions", () => ({
        useRecentSessions: () => ({ data: mockSessions, isLoading: false }),
        useMarkSessionViewed: () => ({ mutate: markSessionViewed }),
        useRenameSessionWithAI: () => ({ mutate: vi.fn(), isPending: false }),
    }));

    vi.doMock("@/api/share", () => ({
        useSharedWithMe: () => ({ data: mockShared, isLoading: false }),
        useMarkShareViewed: () => ({ mutate: markShareViewed }),
    }));

    vi.doMock("@/providers/contexts/ChatContext", () => ({
        useChatContext: () => ({
            sessionId: "current-session",
            handleSwitchSession,
            agentSessionRoutes: { Builder: "/builder" },
            currentTaskId: null,
            updateSessionName,
            openSessionDeleteModal: vi.fn(),
            addNotification: vi.fn(),
        }),
    }));

    vi.doMock("@/providers/contexts/ConfigContext", () => ({
        useConfigContext: () => ({
            persistenceEnabled: true,
        }),
    }));

    vi.doMock("@/providers/contexts/UIModeContext", async () => {
        const actual = await vi.importActual<typeof import("@/providers/contexts/UIModeContext")>("@/providers/contexts/UIModeContext");
        return {
            ...actual,
            useUIModeContext: () => ({ ...(pinnedAgent ? actual.agentUIMode(pinnedAgent) : {}), allowedSessionActions: ["rename", "renameWithAI", "move", "share", "delete"] }),
        };
    });

    vi.doMock("@/hooks", async () => {
        const actual = await vi.importActual<typeof import("@/hooks")>("@/hooks");
        return {
            ...actual,
            useIsAutoTitleGenerationEnabled: () => false,
            useIsChatSharingEnabled: () => chatSharing,
            useIsSchedulerEnabled: () => false,
            useBuilderEnabled: () => builderAccess,
            useTitleAnimation: (name: string) => ({ text: name, isAnimating: false, isGenerating: false }),
        };
    });

    const mod = await import("@/features/chat/recentChats/RecentChatsList");
    return mod.RecentChatsList;
}

async function renderList(agentId?: string) {
    const RecentChatsList = await loadList();
    return render(
        <MemoryRouter initialEntries={["/start"]}>
            <Routes>
                <Route
                    path="/start"
                    element={
                        <>
                            <RecentChatsList agentId={agentId} />
                            <LocationProbe />
                        </>
                    }
                />
                <Route path="/chat/:sessionId?" element={<LocationProbe />} />
                <Route path="/agent-mode/chat/:sessionId?" element={<LocationProbe />} />
                <Route path="/shared-chat/:shareId" element={<LocationProbe />} />
                <Route path="/builder/:sessionId?" element={<LocationProbe />} />
            </Routes>
        </MemoryRouter>
    );
}

function makeSession(id: string, name: string, iso: string) {
    return { id, name, updatedAt: iso };
}

function makeShared(shareId: string, title: string, sharedAt: string, extra: Partial<{ accessLevel: string; viewedAt: string | null }> = {}) {
    return {
        id: shareId,
        title,
        ownerEmail: "owner@example.com",
        accessLevel: "resource_viewer",
        sharedAt,
        shareUrl: `https://example.com/shared/${shareId}`,
        ...extra,
    };
}

describe("RecentChatsList — merged shared entries", () => {
    beforeEach(() => {
        handleSwitchSession.mockReset();
        updateSessionName.mockReset();
        markShareViewed.mockReset();
        markSessionViewed.mockReset();
        mockSessions = [];
        mockShared = [];
        chatSharing = true;
        builderAccess = true;
        pinnedAgent = null;
    });

    const sharedRowBars = (title: string | RegExp) => {
        const row = screen.getByRole("link", { name: title });
        return row.querySelectorAll('[aria-label="Unseen updates"]');
    };

    test("marks a never-opened shared entry as unseen", async () => {
        mockShared = [makeShared("share-1", "Unread Shared", new Date().toISOString(), { viewedAt: null })];
        await renderList();

        await screen.findByText("Unread Shared");
        expect(sharedRowBars(/unread shared/i)).toHaveLength(1);
    });

    test("shows no unseen bar once the shared entry has been opened", async () => {
        const sharedAt = new Date(Date.now() - 10_000).toISOString();
        mockShared = [makeShared("share-1", "Read Shared", sharedAt, { viewedAt: new Date().toISOString() })];
        await renderList();

        await screen.findByText("Read Shared");
        expect(sharedRowBars(/read shared/i)).toHaveLength(0);
    });

    test("Rename switches the row to an inline input and commits on Enter", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        await renderList();
        await screen.findByText("Session One");

        const trigger = screen.getAllByRole("button").find(b => b.getAttribute("aria-haspopup") === "menu")!;
        await userEvent.click(trigger);
        await userEvent.click(await screen.findByRole("menuitem", { name: /^Rename$/ }));

        const input = await screen.findByRole("textbox");
        await userEvent.clear(input);
        await userEvent.type(input, "Renamed Session");
        await userEvent.keyboard("{Enter}");

        expect(updateSessionName).toHaveBeenCalledWith("s1", "Renamed Session");
    });

    test("Escape exits the inline rename without persisting", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        await renderList();
        await screen.findByText("Session One");

        const trigger = screen.getAllByRole("button").find(b => b.getAttribute("aria-haspopup") === "menu")!;
        await userEvent.click(trigger);
        await userEvent.click(await screen.findByRole("menuitem", { name: /^Rename$/ }));

        const input = await screen.findByRole("textbox");
        await userEvent.clear(input);
        await userEvent.type(input, "Should Not Persist");
        await userEvent.keyboard("{Escape}");

        expect(updateSessionName).not.toHaveBeenCalled();
        expect(await screen.findByText("Session One")).toBeInTheDocument();
    });

    test("shows 'No recent chats' empty state when both lists are empty", async () => {
        await renderList();
        expect(await screen.findByText(/no recent chats/i)).toBeInTheDocument();
    });

    test("renders shared chat titles alongside recent sessions", async () => {
        mockSessions = [makeSession("s1", "Session One", "2024-01-01T00:00:00Z")];
        mockShared = [makeShared("share-1", "Shared Alpha", new Date().toISOString())];
        await renderList();

        expect(await screen.findByText("Shared Alpha")).toBeInTheDocument();
        expect(screen.getByText("Session One")).toBeInTheDocument();
    });

    test("renders an action menu for session rows but not shared entries", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        mockShared = [makeShared("share-1", "Shared Alpha", new Date().toISOString())];
        await renderList();

        await screen.findByText("Session One");
        const menuTriggers = screen.getAllByRole("button").filter(b => b.getAttribute("aria-haspopup") === "menu");
        expect(menuTriggers).toHaveLength(1);
    });

    test("sorts entries by timestamp (most recent first)", async () => {
        const now = Date.now();
        mockSessions = [makeSession("s-old", "Old Session", new Date(now - 10_000_000).toISOString()), makeSession("s-new", "New Session", new Date(now - 1_000).toISOString())];
        mockShared = [makeShared("share-mid", "Mid Shared", new Date(now - 5_000).toISOString())];

        await renderList();

        const rows = await screen.findAllByRole("link");
        const labels = rows.map(b => b.textContent?.trim()).filter(Boolean);
        const newIdx = labels.findIndex(l => l === "New Session");
        const midIdx = labels.findIndex(l => l === "Mid Shared");
        const oldIdx = labels.findIndex(l => l === "Old Session");
        expect(newIdx).toBeLessThan(midIdx);
        expect(midIdx).toBeLessThan(oldIdx);
    });

    test("hides Builder sessions when the user lacks Builder access", async () => {
        builderAccess = false;
        mockSessions = [makeSession("s1", "Regular Chat", "2024-01-01T00:00:00Z"), { ...makeSession("b1", "SAM Builder Introduction Greeting", "2024-01-02T00:00:00Z"), agentId: "Builder" }];
        await renderList();

        expect(await screen.findByText("Regular Chat")).toBeInTheDocument();
        expect(screen.queryByText("SAM Builder Introduction Greeting")).not.toBeInTheDocument();
    });

    test("shows Builder sessions when the user has Builder access", async () => {
        builderAccess = true;
        mockSessions = [{ ...makeSession("b1", "SAM Builder Introduction Greeting", "2024-01-02T00:00:00Z"), agentId: "Builder" }];
        await renderList();

        expect(await screen.findByText("SAM Builder Introduction Greeting")).toBeInTheDocument();
    });

    test("omits shared items when chatSharing flag is off", async () => {
        chatSharing = false;
        mockSessions = [makeSession("s1", "Session One", "2024-01-01T00:00:00Z")];
        mockShared = [makeShared("share-1", "Shared Alpha", new Date().toISOString())];

        await renderList();
        expect(await screen.findByText("Session One")).toBeInTheDocument();
        expect(screen.queryByText("Shared Alpha")).not.toBeInTheDocument();
    });

    test("shared viewer entry is a link to /shared-chat/:shareId", async () => {
        mockShared = [makeShared("share-42", "Viewer Chat", new Date().toISOString())];
        const user = userEvent.setup();
        await renderList();

        const link = await screen.findByRole("link", { name: /viewer chat/i });
        expect(link).toHaveAttribute("href", "/shared-chat/share-42");
        await user.click(link);
        expect(await screen.findByText("/shared-chat/share-42", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(markShareViewed).toHaveBeenCalledWith("share-42");
    });

    test("shared editor entry links to the shared view like any other share", async () => {
        mockShared = [makeShared("share-7", "Editor Chat", new Date().toISOString(), { accessLevel: "resource_editor" })];
        const user = userEvent.setup();
        await renderList();

        await user.click(await screen.findByRole("link", { name: /editor chat/i }));
        expect(await screen.findByText("/shared-chat/share-7", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(handleSwitchSession).not.toHaveBeenCalled();
    });

    test("own chat rows are links that open /chat/:id in the tab", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        const user = userEvent.setup();
        await renderList();

        const link = await screen.findByRole("link", { name: "Session One" });
        expect(link).toHaveAttribute("href", "/chat/s1");
        await user.click(link);
        expect(await screen.findByText("/chat/s1", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(handleSwitchSession).not.toHaveBeenCalled();
        expect(markSessionViewed).toHaveBeenCalledWith("s1");
    });

    test("in agent mode own chat rows link to the agent-mode chat URL that keeps the pinned agent", async () => {
        pinnedAgent = "Sales Agent";
        mockSessions = [{ ...makeSession("s1", "Session One", new Date().toISOString()), agentId: "Sales Agent" }];
        const user = userEvent.setup();
        await renderList("Sales Agent");

        const link = await screen.findByRole("link", { name: "Session One" });
        expect(link).toHaveAttribute("href", "/agent-mode/chat/s1?agent=Sales%20Agent");
        await user.click(link);
        expect(await screen.findByText("/agent-mode/chat/s1", { selector: "[data-testid='location-path']" })).toBeInTheDocument();
        expect(handleSwitchSession).not.toHaveBeenCalled();
        expect(markSessionViewed).toHaveBeenCalledWith("s1");
    });

    test("in agent mode a pinned agent's list leaves out shared chats", async () => {
        pinnedAgent = "Sales Agent";
        mockSessions = [{ ...makeSession("s1", "Session One", new Date().toISOString()), agentId: "Sales Agent" }];
        mockShared = [makeShared("sh1", "Shared Chat", new Date().toISOString())];
        await renderList("Sales Agent");

        await screen.findByRole("link", { name: "Session One" });
        expect(screen.queryByText("Shared Chat")).not.toBeInTheDocument();
    });

    test("opening a row's action menu does not navigate", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        const user = userEvent.setup();
        await renderList();
        await screen.findByText("Session One");

        await user.click(screen.getAllByRole("button").find(b => b.getAttribute("aria-haspopup") === "menu")!);

        expect(await screen.findByRole("menuitem", { name: /^Rename$/ })).toBeInTheDocument();
        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
    });

    test("a row being renamed is not a link", async () => {
        mockSessions = [makeSession("s1", "Session One", new Date().toISOString())];
        const user = userEvent.setup();
        await renderList();
        await screen.findByText("Session One");

        await user.click(screen.getAllByRole("button").find(b => b.getAttribute("aria-haspopup") === "menu")!);
        await user.click(await screen.findByRole("menuitem", { name: /^Rename$/ }));

        expect(await screen.findByRole("textbox")).toBeInTheDocument();
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("Builder session rows link to the Builder session's own URL", async () => {
        mockSessions = [{ ...makeSession("b1", "Builder Chat", "2024-01-02T00:00:00Z"), agentId: "Builder" }];
        const dispatched: CustomEvent[] = [];
        const listener = (e: Event) => dispatched.push(e as CustomEvent);
        window.addEventListener("agent-session-navigate", listener);
        const user = userEvent.setup();
        await renderList();

        const row = await screen.findByRole("link", { name: "Builder Chat" });
        expect(row).toHaveAttribute("href", "/builder/b1");
        await user.click(row);
        window.removeEventListener("agent-session-navigate", listener);

        expect(dispatched).toHaveLength(0);
        expect(screen.getByTestId("location-path")).toHaveTextContent("/builder/b1");
    });

    test("ephemeral test session rows stay buttons and hand off to the Builder", async () => {
        mockSessions = [{ ...makeSession("t1", "Test Run", "2024-01-02T00:00:00Z"), agentId: `${EPHEMERAL_TEST_AGENT_NAME_PREFIX}tide` }];
        const dispatched: CustomEvent[] = [];
        const listener = (e: Event) => dispatched.push(e as CustomEvent);
        window.addEventListener("agent-session-navigate", listener);
        const user = userEvent.setup();
        await renderList();

        expect(screen.queryByRole("link", { name: "Test Run" })).not.toBeInTheDocument();
        await user.click(await screen.findByRole("button", { name: "Test Run" }));
        window.removeEventListener("agent-session-navigate", listener);

        expect(dispatched).toHaveLength(1);
        expect(dispatched[0].detail).toMatchObject({ sessionId: "t1", route: "/builder" });
    });

    test("respects maxItems cap across combined list", async () => {
        mockSessions = Array.from({ length: 10 }, (_, i) => makeSession(`s${i}`, `Session ${i}`, new Date(Date.now() - i * 1000).toISOString()));
        mockShared = Array.from({ length: 10 }, (_, i) => makeShared(`sh${i}`, `Shared ${i}`, new Date(Date.now() - i * 500).toISOString()));
        const RecentChatsList = await loadList();
        render(
            <MemoryRouter>
                <RecentChatsList maxItems={5} />
            </MemoryRouter>
        );

        const rows = await screen.findAllByRole("link");
        expect(rows).toHaveLength(5);
    });
});

function BackButton() {
    const navigate = useNavigate();
    return <Button onClick={() => navigate(-1)}>Back</Button>;
}

function GoTo({ to }: Readonly<{ to: string }>) {
    const navigate = useNavigate();
    return <Button onClick={() => navigate(to)}>Go to {to}</Button>;
}

async function renderListAt(path: string, nextPath?: string) {
    vi.resetModules();
    vi.doUnmock("@/providers/contexts/ChatContext");
    vi.doUnmock("@/providers/contexts/ConfigContext");
    vi.doUnmock("@/providers/contexts/UIModeContext");
    vi.doUnmock("@/hooks");
    vi.doMock("@/api/sessions", () => ({
        useRecentSessions: () => ({ data: mockSessions, isLoading: false }),
        useMarkSessionViewed: () => ({ mutate: markSessionViewed }),
        useRenameSessionWithAI: () => ({ mutate: vi.fn(), isPending: false }),
    }));
    vi.doMock("@/api/share", () => ({
        useSharedWithMe: () => ({ data: mockShared, isLoading: false }),
        useMarkShareViewed: () => ({ mutate: markShareViewed }),
    }));
    const { RecentChatsList } = await import("@/features/chat/recentChats/RecentChatsList");
    const { useTrackShownChat } = await import("@/features/chat/recentChats/activeChatEntry");
    const { renderWithProviders } = await import("@/testing/helpers/renderWithProviders");
    function Tracker() {
        useTrackShownChat();
        return null;
    }
    return renderWithProviders(
        <>
            <Tracker />
            <RecentChatsList />
            <LocationProbe />
            <BackButton />
            {nextPath && <GoTo to={nextPath} />}
        </>,
        {
            initialPath: path,
            featureFlags: { builder: builderAccess, chat_sharing: chatSharing },
            configContextValues: { persistenceEnabled: true, identityServiceType: "local" },
            chatContextValues: { sessionId: "current-session", handleSwitchSession, agentSessionRoutes: { Builder: "/builder" }, updateSessionName },
        }
    );
}

describe("RecentChatsList — the selected row follows the route", () => {
    beforeEach(() => {
        mockSessions = [makeSession("current-session", "Provider Chat", new Date(Date.now() - 1_000).toISOString()), makeSession("s1", "Other Chat", new Date(Date.now() - 2_000).toISOString())];
        mockShared = [makeShared("share-1", "Shared Alpha", new Date(Date.now() - 3_000).toISOString(), { viewedAt: new Date().toISOString() })];
        chatSharing = true;
        builderAccess = true;
        pinnedAgent = null;
    });

    const selectedRows = () => screen.getAllByRole("link").filter(link => link.getAttribute("aria-current") === "page");

    test("on a shared chat URL only that shared row is selected, even with another chat open in the provider", async () => {
        await renderListAt("/shared-chat/share-1");

        await screen.findByText("Shared Alpha");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: /shared alpha/i })]);
    });

    test("on an agent-mode chat URL only that chat is selected", async () => {
        await renderListAt("/agent-mode/chat/s1");

        await screen.findByText("Other Chat");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: "Other Chat" })]);
    });

    test("on a chat URL only that chat is selected", async () => {
        await renderListAt("/chat/s1");

        await screen.findByText("Other Chat");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: "Other Chat" })]);
    });

    test("on the new chat URL the provider's chat stays selected", async () => {
        await renderListAt("/chat");

        await screen.findByText("Provider Chat");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: "Provider Chat" })]);
    });

    test("going Back from a shared chat to the Builder selects the Builder session again, as before", async () => {
        mockSessions = [{ ...makeSession("current-session", "Builder Chat", new Date(Date.now() - 1_000).toISOString()), agentId: "Builder" }, makeSession("s1", "Other Chat", new Date(Date.now() - 2_000).toISOString())];
        const user = userEvent.setup();
        await renderListAt("/builder", "/shared-chat/share-1");
        await screen.findByText("Builder Chat");
        await user.click(screen.getByRole("button", { name: "Go to /shared-chat/share-1" }));
        expect(screen.getByRole("link", { name: /shared alpha/i })).toHaveAttribute("aria-current", "page");

        await user.click(screen.getByRole("button", { name: "Back" }));

        expect(screen.getByTestId("location-path")).toHaveTextContent("/builder");
        expect(screen.getByRole("link", { name: "Builder Chat" })).toHaveAttribute("aria-current", "page");
        expect(screen.getByRole("link", { name: /shared alpha/i })).not.toHaveAttribute("aria-current");
    });

    test("opening a shared row moves the selection to it, and Back moves it back to the chat", async () => {
        const user = userEvent.setup();
        await renderListAt("/chat/current-session");
        await screen.findByText("Shared Alpha");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: "Provider Chat" })]);

        await user.click(screen.getByRole("link", { name: /shared alpha/i }));
        expect(screen.getByTestId("location-path")).toHaveTextContent("/shared-chat/share-1");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: /shared alpha/i })]);

        await user.click(screen.getByRole("button", { name: "Back" }));
        expect(screen.getByTestId("location-path")).toHaveTextContent("/chat/current-session");
        expect(selectedRows()).toEqual([screen.getByRole("link", { name: "Provider Chat" })]);
    });
});
