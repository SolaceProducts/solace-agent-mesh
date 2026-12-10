// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { ComponentProps, RefObject } from "react";
import type { PanelImperativeHandle } from "react-resizable-panels";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

const { sidePanelResizes, watchSidePanelResizes } = vi.hoisted(() => {
    const resizes = vi.fn();
    const watchResizes = (handle: PanelImperativeHandle): PanelImperativeHandle => ({
        ...handle,
        resize: size => {
            resizes(size);
            handle.resize(size);
        },
    });
    return { sidePanelResizes: resizes, watchSidePanelResizes: watchResizes };
});

vi.mock("@/ui", async importOriginal => {
    const actual = await importOriginal<typeof import("@/ui")>();
    function SidePanelWithWatchedResize({ panelRef, ...props }: Readonly<ComponentProps<typeof actual.ResizablePanel>>) {
        const target = panelRef as RefObject<PanelImperativeHandle | null> | undefined;
        const attachHandle = (handle: PanelImperativeHandle | null) => {
            if (!target) return;
            target.current = handle && props.id === "chat-side-panel" ? watchSidePanelResizes(handle) : handle;
        };
        return <actual.ResizablePanel {...props} panelRef={attachHandle} />;
    }
    return { ...actual, ResizablePanel: SidePanelWithWatchedResize };
});

import { mockSessions } from "@/testing/data";
import { MockEventSource } from "@/testing/helpers/mockEventSource";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ChatPage } from "./ChatPage";

const DESKTOP_WIDTH = 1280;
const MOBILE_WIDTH = 500;
const SESSION_NAME = "Quarterly report";
const SESSION = { ...mockSessions[0], name: SESSION_NAME };
const PANEL_WIDTH_PX = 640;

const server = setupServer(
    http.get("*/api/v1/budget/status", () => HttpResponse.json({ ownLevel: "ok", meshLimitReached: false })),
    http.get("*/api/v1/sessions/:sessionId/contextUsage", () => new HttpResponse(null, { status: 404 })),
    http.get("*/api/v1/sessions/:sessionId", () => HttpResponse.json(SESSION)),
    http.get("*/api/v1/share/link/:sessionId", () => new HttpResponse(null, { status: 404 }))
);

let widthListeners: Array<() => void> = [];
let uncaughtErrors: unknown[] = [];

function recordUncaughtError(event: ErrorEvent) {
    uncaughtErrors.push(event.error);
}

function stubViewport(width: number) {
    vi.stubGlobal("innerWidth", width);
    vi.stubGlobal("matchMedia", (query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: (_type: string, listener: () => void) => {
            if (query.includes("max-width")) widthListeners.push(listener);
        },
        removeEventListener: (_type: string, listener: () => void) => {
            widthListeners = widthListeners.filter(l => l !== listener);
        },
        dispatchEvent: () => false,
    }));
}

async function resizeViewport(width: number) {
    stubViewport(width);
    const listeners = [...widthListeners];
    await act(async () => {
        listeners.forEach(listener => listener());
    });
}

async function renderChatAt(width: number) {
    stubViewport(width);
    renderWithProviders(<ChatPage />, {
        userContextValues: { username: null },
        chatContextValues: { sessionId: SESSION.id, sessionName: SESSION_NAME, messages: [], isResponding: false, isSidePanelCollapsed: true },
        configContextValues: { persistenceEnabled: false },
    });
    expect(await screen.findByRole("button", { name: SESSION_NAME })).toBeInTheDocument();
}

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
beforeEach(() => {
    widthListeners = [];
    uncaughtErrors = [];
    sidePanelResizes.mockClear();
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (this: HTMLElement) {
        return this.hasAttribute("data-panel") ? PANEL_WIDTH_PX : 0;
    });
    MockEventSource.instances = [];
    vi.stubGlobal("EventSource", MockEventSource);
    localStorage.clear();
    window.addEventListener("error", recordUncaughtError);
});
afterEach(() => {
    window.removeEventListener("error", recordUncaughtError);
    server.resetHandlers();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
});
afterAll(() => server.close());

describe("ChatPage across the mobile breakpoint", () => {
    test.each([
        { name: "mobile to desktop", start: MOBILE_WIDTH, steps: [DESKTOP_WIDTH] },
        { name: "desktop to mobile and back", start: DESKTOP_WIDTH, steps: [MOBILE_WIDTH, DESKTOP_WIDTH] },
    ])("keeps the page and collapses the side panel when the window goes $name", async ({ start, steps }) => {
        await renderChatAt(start);

        for (const width of steps) {
            await resizeViewport(width);
        }

        expect(uncaughtErrors).toEqual([]);
        expect(screen.getByRole("button", { name: SESSION_NAME })).toBeInTheDocument();
        expect(screen.getByTestId("chatSidePanel")).toBeInTheDocument();
        expect(sidePanelResizes).toHaveBeenLastCalledWith("4%");
    });

    test("expands the side panel on request after the window widens from mobile", async () => {
        await renderChatAt(MOBILE_WIDTH);
        await resizeViewport(DESKTOP_WIDTH);
        sidePanelResizes.mockClear();

        await act(async () => {
            window.dispatchEvent(new Event("expand-side-panel"));
        });

        expect(uncaughtErrors).toEqual([]);
        expect(sidePanelResizes).toHaveBeenCalledWith("50%");
    });
});
