// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createPortal } from "react-dom";
import { Route, Routes, useLocation } from "react-router-dom";
import { describe, expect, test, vi } from "vitest";

import { agentUIMode } from "@/providers/contexts/UIModeContext";

import { SessionActionMenu } from "@/features/chat/recentChats/SessionActionMenu";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ChatRowLink } from "./ChatRowLink";

function LocationProbe() {
    const location = useLocation();
    return <div data-testid="location-path">{location.pathname}</div>;
}

function renderRow(ui: React.ReactElement, options: Parameters<typeof renderWithProviders>[1] = {}) {
    return renderWithProviders(
        <>
            <Routes>
                <Route path="*" element={ui} />
            </Routes>
            <LocationProbe />
        </>,
        { initialPath: "/start", ...options }
    );
}

const session = { id: "s1", name: "Session One", createdAt: "", updatedAt: "" };

describe("ChatRowLink", () => {
    test("renders a real link with the chat URL and navigates in-tab on a plain click", async () => {
        const onFollow = vi.fn();
        const onActivate = vi.fn();
        renderRow(
            <ChatRowLink to="/chat/s1" onActivate={onActivate} onFollow={onFollow} className="flex">
                Session One
            </ChatRowLink>
        );

        const link = screen.getByRole("link", { name: "Session One" });
        expect(link).toHaveAttribute("href", "/chat/s1");

        await userEvent.click(link);

        expect(screen.getByTestId("location-path")).toHaveTextContent("/chat/s1");
        expect(onFollow).toHaveBeenCalledTimes(1);
        expect(onActivate).not.toHaveBeenCalled();
    });

    test.each([
        ["meta", { metaKey: true }],
        ["ctrl", { ctrlKey: true }],
        ["shift", { shiftKey: true }],
    ])("leaves a %s-click to the browser instead of navigating in-tab", (_label, modifiers) => {
        const onFollow = vi.fn();
        renderRow(
            <ChatRowLink to="/chat/s1" onActivate={vi.fn()} onFollow={onFollow}>
                Session One
            </ChatRowLink>
        );

        fireEvent.click(screen.getByRole("link", { name: "Session One" }), { button: 0, ...modifiers });

        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
        expect(onFollow).not.toHaveBeenCalled();
    });

    test("leaves a middle-click to the browser", () => {
        const onFollow = vi.fn();
        renderRow(
            <ChatRowLink to="/chat/s1" onActivate={vi.fn()} onFollow={onFollow}>
                Session One
            </ChatRowLink>
        );

        fireEvent.click(screen.getByRole("link", { name: "Session One" }), { button: 1 });

        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
        expect(onFollow).not.toHaveBeenCalled();
    });

    test("falls back to a button that runs onActivate when there is no URL", async () => {
        const onActivate = vi.fn();
        renderRow(
            <ChatRowLink onActivate={onActivate} className="flex">
                Builder Session
            </ChatRowLink>
        );

        expect(screen.queryByRole("link")).not.toBeInTheDocument();
        await userEvent.click(screen.getByRole("button", { name: "Builder Session" }));

        expect(onActivate).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
    });

    test("renders a real link in agent mode so the chat opens in a new tab with the pinned agent", async () => {
        const onActivate = vi.fn();
        const onFollow = vi.fn();
        const href = "/agent-mode/chat/s1?agent=pinned-agent";
        renderRow(
            <ChatRowLink to={href} onActivate={onActivate} onFollow={onFollow}>
                Session One
            </ChatRowLink>,
            { uiModeContextValues: agentUIMode("pinned-agent") }
        );

        const link = screen.getByRole("link", { name: "Session One" });
        expect(link).toHaveAttribute("href", href);
        await userEvent.click(link);

        expect(screen.getByTestId("location-path")).toHaveTextContent("/agent-mode/chat/s1");
        expect(onFollow).toHaveBeenCalledTimes(1);
        expect(onActivate).not.toHaveBeenCalled();
    });

    test("activates the fallback button with Enter", async () => {
        const onActivate = vi.fn();
        renderRow(<ChatRowLink onActivate={onActivate}>Builder Session</ChatRowLink>);

        screen.getByRole("button", { name: "Builder Session" }).focus();
        await userEvent.keyboard("{Enter}");

        expect(onActivate).toHaveBeenCalledTimes(1);
    });

    test("opening and using the row's action menu does not navigate", async () => {
        const onFollow = vi.fn();
        const onRename = vi.fn();
        renderRow(
            <ChatRowLink to="/chat/s1" onActivate={vi.fn()} onFollow={onFollow}>
                <span>Session One</span>
                <SessionActionMenu session={session} onRename={onRename} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} />
            </ChatRowLink>
        );

        const trigger = screen.getAllByRole("button").find(b => b.getAttribute("aria-haspopup") === "menu")!;
        await userEvent.click(trigger);
        await userEvent.click(await screen.findByRole("menuitem", { name: /^Rename$/ }));

        expect(onRename).toHaveBeenCalledWith(session);
        expect(onFollow).not.toHaveBeenCalled();
        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
    });

    test("a click inside a portal rendered by the row does not navigate", async () => {
        const onFollow = vi.fn();
        renderRow(
            <ChatRowLink to="/chat/s1" onActivate={vi.fn()} onFollow={onFollow}>
                Session One
                {createPortal(<span>Portalled content</span>, document.body)}
            </ChatRowLink>
        );

        await userEvent.click(screen.getByText("Portalled content"));

        expect(screen.getByTestId("location-path")).toHaveTextContent("/start");
        expect(onFollow).not.toHaveBeenCalled();
    });
});
