// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { queryClient } from "@/providers/query/QueryClient";

import { weatherProject } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { BuilderPageHeader } from "./BuilderPageHeader";
import type { BuilderPageState } from "./useBuilderPageState";

const SESSION_ID = "build-session-1";

const navigate = vi.hoisted(() => vi.fn());
vi.mock("react-router-dom", async importOriginal => ({
    ...(await importOriginal<typeof import("react-router-dom")>()),
    useNavigate: () => navigate,
}));

const stored = { name: "Weather assistant" as string | null, project: null as { id: string; name: string } | null };
const server = setupServer(
    http.get("*/api/v1/sessions/:sessionId", ({ params }) => HttpResponse.json({ id: params.sessionId, name: stored.name, project: stored.project, createdAt: "2024-01-01T00:00:00.000Z", updatedAt: "2024-01-02T00:00:00.000Z" })),
    http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json({ message: "not found" }, { status: 404 }))
);

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function renderHeader({ rootName = "New Build", sessionId = SESSION_ID, canvasViewToggle = null as { showingCanvas: boolean; onToggle: () => void } | null, handleNewSession = vi.fn(), chatSharing = false } = {}) {
    const state = { rootName } as unknown as BuilderPageState;
    renderWithProviders(<BuilderPageHeader state={state} canvasViewToggle={canvasViewToggle} />, {
        chatContextValues: { sessionId, handleNewSession },
        featureFlags: { chat_sharing: chatSharing },
        configContextValues: { identityServiceType: "noop", persistenceEnabled: true },
    });
    return { handleNewSession };
}

describe("BuilderPageHeader", () => {
    beforeEach(() => {
        queryClient.clear();
        navigate.mockReset();
        stored.name = "Weather assistant";
        stored.project = null;
    });

    test("titles the build with the session's name and marks it experimental", async () => {
        renderHeader();

        expect(await screen.findByText("Weather assistant")).toBeInTheDocument();
        expect(screen.getByText("EXPERIMENTAL")).toBeInTheDocument();
    });

    test.each([
        { storedName: "Weather assistant", want: "weather-agent" },
        { storedName: "New Chat", want: "weather-agent" },
    ])("once something is built, it names the build even for a session named $storedName", async ({ storedName, want }) => {
        stored.name = storedName;
        renderHeader({ rootName: "weather-agent" });

        expect(await screen.findByRole("button", { name: want })).toBeInTheDocument();
    });

    test("tags a build that belongs to a project with the project's name", async () => {
        stored.project = { id: weatherProject.id, name: weatherProject.name };
        renderHeader();

        expect(await screen.findByText(weatherProject.name)).toBeInTheDocument();
    });

    test("shows no project tag for a build outside any project", async () => {
        renderHeader();

        await screen.findByText("Weather assistant");
        expect(screen.queryByText(weatherProject.name)).not.toBeInTheDocument();
    });

    test("offers the session menu, and Rename edits the title in place", async () => {
        renderHeader();
        await screen.findByText("Weather assistant");

        await userEvent.click(screen.getByRole("button", { name: "Session actions" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Rename" }));

        expect(screen.getByRole("textbox", { name: "Session name" })).toHaveValue("Weather assistant");
    });

    test("before the build has a session it shows the default title, with no menu or share", () => {
        renderHeader({ sessionId: "", chatSharing: true });

        expect(screen.getByText("New Build")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Session actions" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Share" })).not.toBeInTheDocument();
    });

    test("offers Share for the build when chat sharing is on", async () => {
        renderHeader({ chatSharing: true });

        expect(await screen.findByRole("button", { name: "Share" })).toBeInTheDocument();
    });

    test("New Quick Build is the plus button that starts a new build", async () => {
        const { handleNewSession } = renderHeader();

        const button = screen.getByRole("button", { name: "New Quick Build" });
        await userEvent.click(button);

        expect(button).toHaveAttribute("data-testid", "newQuickBuild");
        expect(button.querySelector("svg")).toHaveClass("lucide-plus");
        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });

    test("New Quick Build opens the new-build URL as a new history entry before starting the build", async () => {
        const order: string[] = [];
        navigate.mockImplementation((path: string, options?: { replace?: boolean }) => order.push(`navigate ${path} replace=${!!options?.replace}`));
        const handleNewSession = vi.fn(async () => {
            order.push("new session");
        });
        renderHeader({ handleNewSession });

        await userEvent.click(screen.getByRole("button", { name: "New Quick Build" }));

        expect(order).toEqual(["navigate /builder replace=false", "new session"]);
    });

    test("New Quick Build on an empty build replaces the new-build history entry instead of adding a duplicate", async () => {
        renderHeader({ sessionId: "" });

        await userEvent.click(screen.getByRole("button", { name: "New Quick Build" }));

        expect(navigate).toHaveBeenCalledWith("/builder", { replace: true });
    });

    test("offers no chat/canvas toggle by default", () => {
        renderHeader();

        expect(screen.queryByRole("button", { name: /view diagram|back to chat/i })).not.toBeInTheDocument();
    });

    test("offers a View diagram button that toggles the canvas view when the split does not fit", async () => {
        const onToggle = vi.fn();
        renderHeader({ canvasViewToggle: { showingCanvas: false, onToggle } });

        await userEvent.click(screen.getByRole("button", { name: "View diagram" }));

        expect(onToggle).toHaveBeenCalledTimes(1);
    });

    test("offers Back to chat while the canvas is showing", () => {
        renderHeader({ canvasViewToggle: { showingCanvas: true, onToggle: vi.fn() } });

        expect(screen.getByRole("button", { name: "Back to chat" })).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "View diagram" })).not.toBeInTheDocument();
    });
});
