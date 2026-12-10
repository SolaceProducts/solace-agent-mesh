// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect } from "react";
import { act, render, screen } from "@testing-library/react";
import { MemoryRouter, useNavigate } from "react-router-dom";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import { StoryProvider } from "@/testing/providers/StoryProvider";

import { chatEntryFromPath, isActiveSession, isActiveShare, resolveActiveChatEntry, useActiveChatEntry, useTrackShownChat } from "./activeChatEntry";

describe("chatEntryFromPath", () => {
    test.each([
        ["/chat/s1", { kind: "session", id: "s1" }],
        ["/chat/a%20b", { kind: "session", id: "a b" }],
        ["/chat/bad%E0", { kind: "session", id: "bad%E0" }],
        ["/agent-mode/chat/s2", { kind: "session", id: "s2" }],
        ["/shared-chat/share-1", { kind: "shared", id: "share-1" }],
        ["/chat", { kind: "providerSession" }],
        ["/chat/", { kind: "providerSession" }],
        ["/agent-mode/chat", { kind: "providerSession" }],
        ["/recent-chats", { kind: "recentChats" }],
        ["/agent-mode/recent-chats", { kind: "recentChats" }],
        ["/builder", { kind: "providerSession" }],
        ["/builder/b1", { kind: "session", id: "b1" }],
        ["/projects", null],
        ["/projects/p1", null],
    ])("%s", (pathname, expected) => {
        expect(chatEntryFromPath(pathname, true)).toEqual(expected);
    });

    test("the Builder routes show no chat for a user without Builder access", () => {
        expect(chatEntryFromPath("/builder", false)).toBeNull();
        expect(chatEntryFromPath("/builder/b1", false)).toBeNull();
    });
});

describe("resolveActiveChatEntry", () => {
    test("an own chat route selects that chat, not the provider's session", () => {
        expect(resolveActiveChatEntry({ kind: "session", id: "route-chat" }, "provider-chat", null)).toEqual({ kind: "session", id: "route-chat" });
    });

    test("a shared chat route selects only the shared chat", () => {
        expect(resolveActiveChatEntry({ kind: "shared", id: "share-1" }, "provider-chat", null)).toEqual({ kind: "shared", id: "share-1" });
    });

    test("a page that shows the provider's session, like a new chat or the Builder, selects that session", () => {
        expect(resolveActiveChatEntry({ kind: "providerSession" }, "provider-chat", { kind: "shared", id: "share-1" })).toEqual({ kind: "session", id: "provider-chat" });
    });

    test("a new chat with no session yet selects nothing", () => {
        expect(resolveActiveChatEntry({ kind: "providerSession" }, "", null)).toBeNull();
    });

    test("the Recent Chats page selects the chat that was shown just before it", () => {
        expect(resolveActiveChatEntry({ kind: "recentChats" }, "provider-chat", { kind: "shared", id: "share-1" })).toEqual({ kind: "shared", id: "share-1" });
    });

    test("the Recent Chats page selects nothing when no chat was shown just before it", () => {
        expect(resolveActiveChatEntry({ kind: "recentChats" }, "provider-chat", null)).toBeNull();
    });

    test("a page that shows no chat selects nothing, even with a chat open in the provider", () => {
        expect(resolveActiveChatEntry(null, "provider-chat", { kind: "session", id: "provider-chat" })).toBeNull();
    });
});

describe("isActiveSession and isActiveShare", () => {
    test("match only an entry of their own kind and id", () => {
        expect(isActiveSession({ kind: "session", id: "x" }, "x")).toBe(true);
        expect(isActiveSession({ kind: "shared", id: "x" }, "x")).toBe(false);
        expect(isActiveSession(null, "x")).toBe(false);
        expect(isActiveShare({ kind: "shared", id: "x" }, "x")).toBe(true);
        expect(isActiveShare({ kind: "session", id: "x" }, "x")).toBe(false);
        expect(isActiveShare({ kind: "shared", id: "x" }, "y")).toBe(false);
    });
});

let navigateTo: (path: string) => void = () => undefined;

function Probe() {
    const entry = useActiveChatEntry();
    const navigate = useNavigate();
    useEffect(() => {
        navigateTo = navigate;
    }, [navigate]);
    return <div data-testid="active-entry">{entry ? `${entry.kind}:${entry.id}` : "none"}</div>;
}

function TrackedProbe() {
    useTrackShownChat();
    return <Probe />;
}

describe("useActiveChatEntry", () => {
    const shown = () => screen.getByTestId("active-entry").textContent;

    test("follows the route, and keeps a visited shared chat selected on other pages until an own chat opens", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/chat/own-1", chatContextValues: { sessionId: "own-1" } });
        expect(shown()).toBe("session:own-1");

        act(() => navigateTo("/shared-chat/share-1"));
        expect(shown()).toBe("shared:share-1");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("shared:share-1");

        act(() => navigateTo("/chat/own-1"));
        expect(shown()).toBe("session:own-1");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("session:own-1");
    });

    test("starting a new chat after a shared chat stops keeping the shared chat selected on other pages", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/shared-chat/share-2", chatContextValues: { sessionId: "own-3" } });
        expect(shown()).toBe("shared:share-2");

        act(() => navigateTo("/chat"));
        expect(shown()).toBe("session:own-3");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("session:own-3");
    });

    test("returning to the Builder session after a shared chat selects the Builder session, and Recent Chats then follows it", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/builder", featureFlags: { builder: true }, chatContextValues: { sessionId: "builder-1" } });
        expect(shown()).toBe("session:builder-1");

        act(() => navigateTo("/shared-chat/share-3"));
        expect(shown()).toBe("shared:share-3");

        act(() => navigateTo("/builder"));
        expect(shown()).toBe("session:builder-1");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("session:builder-1");
    });

    test("leaving a chat for a page that shows no chat, like its project, clears the selection, and Recent Chats then selects nothing", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/chat/project-chat", chatContextValues: { sessionId: "project-chat" } });
        expect(shown()).toBe("session:project-chat");

        act(() => navigateTo("/projects/p1"));
        expect(shown()).toBe("none");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("none");
    });

    test("a Builder session URL selects that session, even before the provider switches to it, and Recent Chats then keeps it", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/builder/b2", featureFlags: { builder: true }, chatContextValues: { sessionId: "own-1" } });
        expect(shown()).toBe("session:b2");

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("session:b2");
    });

    test("the Builder page selects nothing for a user without Builder access, who sees the access-denied page", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/builder", featureFlags: { builder: false }, chatContextValues: { sessionId: "own-6" } });
        expect(shown()).toBe("none");
    });

    test("the last shown chat is forgotten once the app shell unmounts, so a later Recent Chats visit selects nothing", () => {
        const { unmount } = renderWithProviders(<TrackedProbe />, { initialPath: "/chat/own-7", chatContextValues: { sessionId: "own-7" } });
        expect(shown()).toBe("session:own-7");
        unmount();

        renderWithProviders(<Probe />, { initialPath: "/recent-chats", chatContextValues: { sessionId: "own-7" } });
        expect(shown()).toBe("none");
    });

    describe("when the signed-in user changes while the app stays open", () => {
        const signedInAs = (username: string) => (
            <MemoryRouter initialEntries={["/chat/own-8"]}>
                <StoryProvider authContextValues={{ userInfo: { username } }} chatContextValues={{ sessionId: "own-8" }}>
                    <TrackedProbe />
                </StoryProvider>
            </MemoryRouter>
        );

        test("on a chat page the shown chat stays selected and is still remembered for Recent Chats", () => {
            const { rerender } = render(signedInAs("alice"));
            rerender(signedInAs("bob"));
            expect(shown()).toBe("session:own-8");

            act(() => navigateTo("/recent-chats"));
            expect(shown()).toBe("session:own-8");
        });

        test("on Recent Chats the previous user's chat is no longer selected", () => {
            const { rerender } = render(signedInAs("alice"));
            act(() => navigateTo("/recent-chats"));
            expect(shown()).toBe("session:own-8");

            rerender(signedInAs("bob"));
            expect(shown()).toBe("none");
        });
    });

    test("Recent Chats keeps the selection while switching its tabs after arriving from a chat", () => {
        renderWithProviders(<TrackedProbe />, { initialPath: "/chat/own-5", chatContextValues: { sessionId: "own-5" } });

        act(() => navigateTo("/recent-chats"));
        expect(shown()).toBe("session:own-5");

        act(() => navigateTo("/recent-chats?tab=scheduler"));
        expect(shown()).toBe("session:own-5");
    });
});
