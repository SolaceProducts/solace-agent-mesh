// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { MemoriesPage } from "./MemoriesPage";

const mockNavigate = vi.fn();
vi.mock("react-router-dom", async orig => ({
    ...(await orig<typeof import("react-router-dom")>()),
    useNavigate: () => mockNavigate,
}));

const mockGet = vi.fn();
const mockPost = vi.fn();
const mockPut = vi.fn();
const mockPatch = vi.fn();
const mockDelete = vi.fn();
vi.mock("@/api/client", () => ({
    api: {
        webui: {
            get: (...args: unknown[]) => mockGet(...args),
            post: (...args: unknown[]) => mockPost(...args),
            put: (...args: unknown[]) => mockPut(...args),
            patch: (...args: unknown[]) => mockPatch(...args),
            delete: (...args: unknown[]) => mockDelete(...args),
        },
    },
}));

const page = <T,>(data: T[]) => ({ data, meta: { pagination: { pageNumber: 1, pageSize: data.length, totalPages: 1, count: data.length, nextPage: null } } });

const note = {
    id: "0199a000-0000-7000-8000-000000000001",
    scope: "user",
    kind: "preference",
    content: "Prefers answers as tables",
    origin: "user_turn",
    creatorType: "agent",
    reviewState: "none",
    version: 2,
    useCount: 3,
    inDigest: true,
    createdAt: "2026-10-20T10:00:00.000Z",
    updatedAt: "2026-10-21T10:00:00.000Z",
};
const taintedNote = { ...note, id: "0199a000-0000-7000-8000-000000000002", content: "Uses the Lisbon office", origin: "tool_result", inDigest: false };
const settings = { enabled: true, usedEntries: 2, usedChars: 47, maxEntries: 200, maxTotalChars: 20000, maxEntryChars: 500 };
const audit = [{ id: "a1", at: "2026-10-21T10:00:00.000Z", actorType: "agent", actorId: "support", action: "add", entryId: note.id, scope: "user" }];
const proposal = { ...note, id: "0199a000-0000-7000-8000-000000000003", scope: "agent", agentName: "support", kind: "procedure", content: "Usage data lives in billing_usage", reviewState: "pending", version: 1 };

beforeEach(() => {
    mockGet.mockImplementation((url: string) => {
        if (url === "/api/v1/memories") return Promise.resolve(page([note, taintedNote]));
        if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
        if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
        if (url === "/api/v1/memory-reviews") return Promise.resolve(page([proposal]));
        return Promise.resolve({});
    });
    mockPost.mockResolvedValue(note);
    mockPut.mockResolvedValue({ ...settings, enabled: false });
    mockPatch.mockResolvedValue(note);
    mockDelete.mockResolvedValue({ deleted: 2 });
});

afterEach(() => vi.clearAllMocks());

const render = (scopes: string[] = []) =>
    renderWithProviders(<MemoriesPage />, {
        featureFlags: { agent_memory: true },
        configContextValues: {},
        userContextValues: { hasScope: (s: string) => scopes.includes(s) },
    });

describe("MemoriesPage", () => {
    it("lists the notes, marks search-only ones and shows capacity", async () => {
        render();
        expect(await screen.findByText("Prefers answers as tables")).toBeInTheDocument();
        expect(screen.getByText("Uses the Lisbon office")).toBeInTheDocument();
        expect(screen.getByLabelText("Search only")).toBeInTheDocument();
        expect(screen.getAllByText("Saved during a conversation").length).toBeGreaterThan(0);
        expect(await screen.findByText(/2 of 200 notes/)).toBeInTheDocument();
        expect(screen.getByText("Memory is on")).toBeInTheDocument();
        expect(screen.queryByRole("tab", { name: "review" })).not.toBeInTheDocument();
    });

    it("adds a note the user writes", async () => {
        const user = userEvent.setup();
        render();
        await user.click(await screen.findByRole("button", { name: /add note/i }));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByLabelText("Note"), "Works in EMEA");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        await waitFor(() => expect(mockPost).toHaveBeenCalledWith("/api/v1/memories", { kind: "preference", content: "Works in EMEA" }));
    });

    it("refuses an empty note before calling the API", async () => {
        const user = userEvent.setup();
        render();
        await user.click(await screen.findByRole("button", { name: /add note/i }));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        expect(await within(dialog).findByText("Write the note.")).toBeInTheDocument();
        expect(mockPost).not.toHaveBeenCalled();
    });

    it("edits a note with the version it showed", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("Prefers answers as tables");
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        await user.click(await screen.findByRole("menuitem", { name: /edit/i }));
        const dialog = within(document.body).getByRole("dialog");
        const field = within(dialog).getByLabelText("Note");
        await user.clear(field);
        await user.type(field, "Prefers answers as short tables");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memories/${note.id}`, { version: 2, kind: "preference", content: "Prefers answers as short tables" }));
    });

    it("shows why the server refused a note", async () => {
        mockPost.mockRejectedValue(new Error("agentmemory: content carries a credential or personal identifier"));
        const user = userEvent.setup();
        render();
        await user.click(await screen.findByRole("button", { name: /add note/i }));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByLabelText("Note"), "My key is secret");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        expect(await within(dialog).findByText(/credential or personal identifier/)).toBeInTheDocument();
    });

    it("deletes a note from the row menu", async () => {
        const user = userEvent.setup();
        render();
        await screen.findByText("Prefers answers as tables");
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        await user.click(await screen.findByRole("menuitem", { name: /delete/i }));
        await waitFor(() => expect(mockDelete).toHaveBeenCalledWith(`/api/v1/memories/${note.id}`));
    });

    it("turns memory off and erases everything after confirmation", async () => {
        const user = userEvent.setup();
        render();
        await user.click(await screen.findByRole("switch", { name: "Agent memory" }));
        await waitFor(() => expect(mockPut).toHaveBeenCalledWith("/api/v1/memories/settings", { enabled: false }));
        await user.click(screen.getByRole("button", { name: /erase all/i }));
        const confirm = within(document.body).getByRole("dialog");
        await user.click(within(confirm).getByRole("button", { name: /erase all/i }));
        await waitFor(() => expect(mockDelete).toHaveBeenCalledWith("/api/v1/memories"));
    });

    it("lists memory activity without content", async () => {
        const user = userEvent.setup();
        render();
        await user.click(await screen.findByRole("tab", { name: "activity" }));
        expect(await screen.findByText("Saved a note")).toBeInTheDocument();
        expect(screen.getByText("support")).toBeInTheDocument();
    });

    it("lets a reviewer approve and reject proposed agent knowledge", async () => {
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        expect(await screen.findByText("Usage data lives in billing_usage")).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: /approve/i }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${proposal.id}`, { agentName: "support", version: 1, state: "approved" }));
        await user.click(screen.getByRole("button", { name: /reject/i }));
        await user.click(within(within(document.body).getByRole("dialog")).getByRole("button", { name: "Reject" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${proposal.id}`, { agentName: "support", version: 1, state: "rejected" }));
    });

    it("asks before it rejects a proposal and drops nothing when the reviewer cancels", async () => {
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByText(/Usage data lives in billing_usage/)).toBeInTheDocument();
        expect(within(dialog).getByText("Reject this proposal")).toBeInTheDocument();
        expect(within(dialog).getByText(/This proposal for support is dropped for good/)).toBeInTheDocument();
        expect(mockPatch).not.toHaveBeenCalled();
        await user.click(within(dialog).getByRole("button", { name: "Cancel" }));
        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());
        expect(mockPatch).not.toHaveBeenCalled();
    });

    it("names the proposal in each review button so a list of them can be told apart", async () => {
        render(["memory:*:read", "memory:*:update"]);
        const user = userEvent.setup();
        await user.click(await screen.findByRole("tab", { name: "review" }));
        expect(await screen.findByRole("button", { name: "Approve proposal for support: Usage data lives in billing_usage" })).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" })).toBeInTheDocument();
    });

    it("lists approved agent knowledge and lets a reviewer revoke it", async () => {
        const approved = { ...proposal, id: "0199a000-0000-7000-8000-000000000004", reviewState: "approved", version: 3, content: "Reports live in the finance share" };
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page([approved]));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        expect(await screen.findByText("Reports live in the finance share")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /approve/i })).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Revoke knowledge for support: Reports live in the finance share" }));
        expect(mockPatch).not.toHaveBeenCalled();
        await user.click(within(within(document.body).getByRole("dialog")).getByRole("button", { name: "Revoke" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${approved.id}`, { agentName: "support", version: 3, state: "rejected" }));
    });

    it("says so and offers a retry when the settings cannot be loaded", async () => {
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories/settings") return Promise.reject(new Error("memory store unavailable"));
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            return Promise.resolve(page([]));
        });
        const user = userEvent.setup();
        render();
        expect(await screen.findByText(/Failed to load your memory settings/, undefined, { timeout: 4000 })).toBeInTheDocument();
        expect(screen.queryByRole("switch", { name: "Agent memory" })).not.toBeInTheDocument();
        mockGet.mockImplementation((url: string) => (url === "/api/v1/memories/settings" ? Promise.resolve(settings) : Promise.resolve(page([note]))));
        await user.click(screen.getByRole("button", { name: /try again/i }));
        expect(await screen.findByRole("switch", { name: "Agent memory" })).toBeInTheDocument();
    });

    it("shows empty states", async () => {
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            return Promise.resolve(page([]));
        });
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        expect(await screen.findByText(/Nothing remembered yet/)).toBeInTheDocument();
        await user.click(screen.getByRole("tab", { name: "activity" }));
        expect(await screen.findByText("No changes yet.")).toBeInTheDocument();
        await user.click(screen.getByRole("tab", { name: "review" }));
        expect(await screen.findByText(/No agent knowledge is waiting/)).toBeInTheDocument();
    });

    it("redirects to /chat when the agent_memory flag is off", async () => {
        renderWithProviders(<MemoriesPage />, { featureFlags: { agent_memory: false }, configContextValues: {} });
        await waitFor(() => expect(mockNavigate).toHaveBeenCalledWith("/chat", { replace: true }));
    });
});

describe("MemoriesPage review tab", () => {
    const renderAs = (scopes: string[]) =>
        renderWithProviders(<MemoriesPage />, {
            featureFlags: { agent_memory: true },
            configContextValues: {},
            userContextValues: { hasScope: (s: string) => scopes.includes(s) },
        });

    it.each([
        ["only read", ["memory:*:read"]],
        ["only update", ["memory:*:update"]],
    ])("does not offer the review tab to a user with %s", async (_name, scopes) => {
        renderAs(scopes);
        await screen.findByRole("tab", { name: "activity" });
        expect(screen.queryByRole("tab", { name: "review" })).not.toBeInTheDocument();
    });

    it("offers the review tab to a user with both scopes", async () => {
        renderAs(["memory:*:read", "memory:*:update"]);
        expect(await screen.findByRole("tab", { name: "review" })).toBeInTheDocument();
    });
});

describe("MemoriesPage failures", () => {
    const addNotification = vi.fn();
    const renderWithNotifications = (scopes: string[] = []) =>
        renderWithProviders(<MemoriesPage />, {
            featureFlags: { agent_memory: true },
            configContextValues: {},
            userContextValues: { hasScope: (s: string) => scopes.includes(s) },
            chatContextValues: { addNotification },
        });

    beforeEach(() => addNotification.mockReset());

    it("keeps the erase dialog open and says why when erasing fails", async () => {
        mockDelete.mockRejectedValue(new Error("memory store unavailable"));
        const user = userEvent.setup();
        renderWithNotifications();
        await user.click(await screen.findByRole("button", { name: /erase all/i }));
        const dialog = within(document.body).getByRole("dialog");
        await user.click(within(dialog).getByRole("button", { name: /erase all/i }));
        expect(await within(dialog).findByText(/memory store unavailable/)).toBeInTheDocument();
        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
    });

    it("closes the erase dialog only after the erase succeeded", async () => {
        let finish: (value: unknown) => void = () => {};
        mockDelete.mockReturnValue(new Promise(resolve => (finish = resolve)));
        const user = userEvent.setup();
        renderWithNotifications();
        await user.click(await screen.findByRole("button", { name: /erase all/i }));
        await user.click(within(within(document.body).getByRole("dialog")).getByRole("button", { name: /erase all/i }));
        await waitFor(() => expect(mockDelete).toHaveBeenCalledWith("/api/v1/memories"));
        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
        finish({ deleted: 2 });
        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());
    });

    it("tells the user when a note could not be deleted", async () => {
        mockDelete.mockRejectedValue(new Error("memory store unavailable"));
        const user = userEvent.setup();
        renderWithNotifications();
        await screen.findByText("Prefers answers as tables");
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        await user.click(await screen.findByRole("menuitem", { name: /delete/i }));
        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("memory store unavailable", "warning"));
    });

    it("tells a reviewer when a decision could not be saved", async () => {
        mockPatch.mockRejectedValue(new Error("the proposal changed since you read it"));
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: /approve/i }));
        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("the proposal changed since you read it", "warning"));
    });

    it("still tells the user a decision failed after they left the page before the answer came", async () => {
        let fail: (reason: Error) => void = () => {};
        mockPatch.mockReturnValue(new Promise((_, reject) => (fail = reject)));
        const user = userEvent.setup();
        const view = renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Approve proposal for support: Usage data lives in billing_usage" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalled());
        view.unmount();
        fail(new Error("the proposal changed since you read it"));
        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("the proposal changed since you read it", "warning"));
    });

    it("closes a confirmation whose proposal left the list instead of keeping it for a stale note", async () => {
        const second = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", content: "Refunds go through the billing desk" };
        const third = { ...proposal, id: "0199a000-0000-7000-8000-000000000009", content: "A different proposal" };
        let current = [proposal, second];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page(current));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
        current = [third];
        fireEvent.click(screen.getByRole("button", { name: "Approve proposal for support: Refunds go through the billing desk", hidden: true }));
        expect(await screen.findByText("A different proposal")).toBeInTheDocument();
        expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("closes a reject confirmation with a notice when another reviewer decided the proposal, and never sends the newer version", async () => {
        const other = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", content: "Refunds go through the billing desk" };
        let current = [proposal, other];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page(current));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        expect(within(document.body).getByText("Reject this proposal")).toBeInTheDocument();
        current = [{ ...proposal, reviewState: "approved", version: 2 }, other];
        fireEvent.click(screen.getByRole("button", { name: "Approve proposal for support: Refunds go through the billing desk", hidden: true }));
        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());
        expect(addNotification).toHaveBeenCalledWith("That proposal was decided by someone else; the list is refreshed.", "warning");
        expect(mockPatch.mock.calls.map(([url]) => url)).toEqual([`/api/v1/memory-reviews/${other.id}`]);
    });

    it("sends the version the reviewer was looking at when the confirmation opened", async () => {
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        await user.click(within(within(document.body).getByRole("dialog")).getByRole("button", { name: "Reject" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${proposal.id}`, { agentName: "support", version: 1, state: "rejected" }));
    });

    it("rejects the proposal of the row the reviewer clicked, not the first one", async () => {
        const second = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", content: "Refunds go through the billing desk" };
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page([proposal, second]));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Refunds go through the billing desk" }));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByText(/Refunds go through the billing desk/)).toBeInTheDocument();
        await user.click(within(dialog).getByRole("button", { name: "Reject" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${second.id}`, { agentName: "support", version: 1, state: "rejected" }));
        expect(mockPatch).toHaveBeenCalledTimes(1);
    });

    it("revokes the approved note of the row the reviewer clicked, not the first one", async () => {
        const first = { ...proposal, reviewState: "approved", version: 3 };
        const second = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", reviewState: "approved", version: 4, content: "Refunds go through the billing desk" };
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page([first, second]));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        render(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Revoke knowledge for support: Refunds go through the billing desk" }));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByText(/Refunds go through the billing desk/)).toBeInTheDocument();
        await user.click(within(dialog).getByRole("button", { name: "Revoke" }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalledWith(`/api/v1/memory-reviews/${second.id}`, { agentName: "support", version: 4, state: "rejected" }));
        expect(mockPatch).toHaveBeenCalledTimes(1);
    });

    it("does not reopen a closed confirmation when a later refresh brings the note back at the version it was opened with", async () => {
        const other = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", content: "Refunds go through the billing desk" };
        let current = [proposal, other];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page(current));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        current = [{ ...proposal, reviewState: "approved", version: 2 }, other];
        fireEvent.click(screen.getByRole("button", { name: "Approve proposal for support: Refunds go through the billing desk", hidden: true }));
        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());

        const reviewReads = () => mockGet.mock.calls.filter(([url]) => url === "/api/v1/memory-reviews").length;
        const readsBefore = reviewReads();
        current = [proposal, other];
        fireEvent.click(screen.getByRole("button", { name: "Approve proposal for support: Refunds go through the billing desk", hidden: true }));
        await waitFor(() => expect(reviewReads()).toBeGreaterThan(readsBefore));
        await act(async () => {
            await new Promise(resolve => setTimeout(resolve, 100));
        });

        expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument();
    });

    it("keeps a reject confirmation open when a background refresh of the list fails", async () => {
        const other = { ...proposal, id: "0199a000-0000-7000-8000-000000000008", content: "Refunds go through the billing desk" };
        let failing = false;
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return failing ? Promise.reject(new Error("memory store unavailable")) : Promise.resolve(page([proposal, other]));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Reject proposal for support: Usage data lives in billing_usage" }));
        failing = true;
        fireEvent.click(screen.getByRole("button", { name: "Approve proposal for support: Refunds go through the billing desk", hidden: true }));
        await waitFor(() => expect(mockPatch).toHaveBeenCalled());
        await waitFor(() => expect(mockGet.mock.calls.filter(([url]) => url === "/api/v1/memory-reviews").length).toBeGreaterThan(1));
        await waitFor(() => expect(mockGet.mock.calls.filter(([url]) => url === "/api/v1/memory-reviews").length).toBeGreaterThanOrEqual(5), { timeout: 12000 });
        await act(async () => {
            await new Promise(resolve => setTimeout(resolve, 100));
        });
        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
        expect(addNotification).not.toHaveBeenCalledWith("That proposal was decided by someone else; the list is refreshed.", "warning");
    }, 20000);

    it("says in the revoke confirmation that the note cannot be approved again and names the agent", async () => {
        const approved = { ...proposal, id: "0199a000-0000-7000-8000-000000000004", reviewState: "approved", version: 3, content: "Reports live in the finance share" };
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(audit));
            if (url === "/api/v1/memory-reviews") return Promise.resolve(page([approved]));
            return Promise.resolve({});
        });
        const user = userEvent.setup();
        renderWithNotifications(["memory:*:read", "memory:*:update"]);
        await user.click(await screen.findByRole("tab", { name: "review" }));
        await user.click(await screen.findByRole("button", { name: "Revoke knowledge for support: Reports live in the finance share" }));
        const dialog = within(document.body).getByRole("dialog");
        expect(within(dialog).getByText("Revoke approved knowledge")).toBeInTheDocument();
        expect(within(dialog).getByText(/conversations with support stop seeing this note.*cannot be approved again/)).toBeInTheDocument();
    });

    it("tells the user when the on/off switch could not be saved and reloads the real setting", async () => {
        mockPut.mockRejectedValue(new Error("memory store unavailable"));
        const user = userEvent.setup();
        renderWithNotifications();
        await user.click(await screen.findByRole("switch", { name: "Agent memory" }));
        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("memory store unavailable", "warning"));
        await waitFor(() => expect(mockGet.mock.calls.filter(([url]) => url === "/api/v1/memories/settings").length).toBeGreaterThan(1));
    });

    it("keeps the erase dialog open when Escape is pressed while the erase is pending and still shows the failure", async () => {
        let fail: (reason: Error) => void = () => {};
        mockDelete.mockReturnValue(new Promise((_, reject) => (fail = reject)));
        const user = userEvent.setup();
        renderWithNotifications();
        await user.click(await screen.findByRole("button", { name: /erase all/i }));
        await user.click(within(within(document.body).getByRole("dialog")).getByRole("button", { name: /erase all/i }));
        await waitFor(() => expect(mockDelete).toHaveBeenCalledWith("/api/v1/memories"));
        await user.keyboard("{Escape}");
        expect(within(document.body).getByRole("dialog")).toBeInTheDocument();
        fail(new Error("memory store unavailable"));
        expect(await within(within(document.body).getByRole("dialog")).findByText(/memory store unavailable/)).toBeInTheDocument();
    });

    it("closes the edit and says so when the note changed in place underneath it, and never resends over the change", async () => {
        let current = [note];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page(current));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            return Promise.resolve(page([]));
        });
        mockPatch.mockImplementationOnce(() => {
            current = [{ ...note, version: 5, content: "Changed by someone else" }];
            return Promise.reject(new Error("the note changed since it was read"));
        });
        const user = userEvent.setup();
        renderWithNotifications();
        await screen.findByText("Prefers answers as tables");
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        await user.click(await screen.findByRole("menuitem", { name: /edit/i }));
        const dialog = within(document.body).getByRole("dialog");
        const field = within(dialog).getByLabelText("Note");
        await user.clear(field);
        await user.type(field, "Prefers answers as short tables");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));

        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());
        expect(addNotification).toHaveBeenCalledWith("That note changed while you were editing it. Open it again to see the new version.", "warning");
        expect(mockPatch).toHaveBeenCalledTimes(1);
        expect(mockPatch.mock.calls.map(([, body]) => body.version)).toEqual([2]);
        expect(await screen.findByText("Changed by someone else")).toBeInTheDocument();
    });

    it("closes the edit and says so when the note was replaced while it was open", async () => {
        let current = [note];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page(current));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            return Promise.resolve(page([]));
        });
        mockPatch.mockImplementationOnce(() => {
            current = [{ ...note, id: "0199a000-0000-7000-8000-0000000000aa", version: 1 }];
            return Promise.reject(new Error("memory entry not found"));
        });
        const user = userEvent.setup();
        renderWithNotifications();
        await screen.findByText("Prefers answers as tables");
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        await user.click(await screen.findByRole("menuitem", { name: /edit/i }));
        const dialog = within(document.body).getByRole("dialog");
        await user.type(within(dialog).getByLabelText("Note"), " today");
        await user.click(within(dialog).getByRole("button", { name: "Save" }));
        await waitFor(() => expect(within(document.body).queryByRole("dialog")).not.toBeInTheDocument());
        expect(addNotification).toHaveBeenCalledWith("That note changed while you were editing it. Open it again to see the new version.", "warning");
        expect(mockPost).not.toHaveBeenCalled();
    });

    it("does not offer to add or edit notes while memory is off, and says why", async () => {
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories") return Promise.resolve(page([note]));
            if (url === "/api/v1/memories/settings") return Promise.resolve({ ...settings, enabled: false });
            return Promise.resolve(page([]));
        });
        const user = userEvent.setup();
        renderWithNotifications();
        expect(await screen.findByText("Turn memory on to add or edit notes.")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: /add note/i })).toBeDisabled();
        await user.click(screen.getAllByRole("button", { name: /note actions/i })[0]);
        expect(await screen.findByRole("menuitem", { name: /edit/i })).toHaveAttribute("aria-disabled", "true");
        expect(screen.getByRole("menuitem", { name: /delete/i })).not.toHaveAttribute("aria-disabled", "true");
    });

    it("labels who did what in the activity trail without calling another person you", async () => {
        const events = [
            { id: "e1", at: "2026-10-21T10:00:00.000Z", actorType: "human", actorId: "alice@example.com", action: "add", entryId: note.id, scope: "user" },
            { id: "e2", at: "2026-10-21T11:00:00.000Z", actorType: "human", actorId: "bob@example.com", action: "approve", entryId: proposal.id, scope: "agent" },
            { id: "e3", at: "2026-10-21T12:00:00.000Z", actorType: "human", actorId: "bob@example.com", action: "revoke", entryId: proposal.id, scope: "agent" },
            { id: "e4", at: "2026-10-21T13:00:00.000Z", actorType: "human", actorId: "olga@example.com", action: "delete", entryId: note.id, scope: "project" },
        ];
        mockGet.mockImplementation((url: string) => {
            if (url === "/api/v1/memories/audit") return Promise.resolve(page(events));
            if (url === "/api/v1/memories/settings") return Promise.resolve(settings);
            return Promise.resolve(page([note]));
        });
        const user = userEvent.setup();
        renderWithNotifications();
        await user.click(await screen.findByRole("tab", { name: "activity" }));
        expect(await screen.findByText("Approved agent knowledge")).toBeInTheDocument();
        expect(screen.getByText("Revoked agent knowledge")).toBeInTheDocument();
        expect(screen.getAllByText("A reviewer")).toHaveLength(2);
        expect(screen.getByText("The project owner")).toBeInTheDocument();
        expect(screen.getAllByText("You")).toHaveLength(1);
        expect(screen.queryByText(/bob@example.com|olga@example.com/)).not.toBeInTheDocument();
    });
});
