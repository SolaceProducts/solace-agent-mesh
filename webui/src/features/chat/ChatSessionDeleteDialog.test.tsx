// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ChatSessionDeleteDialog } from "./ChatSessionDeleteDialog";

const { mockGet } = vi.hoisted(() => ({ mockGet: vi.fn() }));

vi.mock("@/api/client", () => ({
    api: {
        webui: {
            get: (...args: unknown[]) => mockGet(...args),
        },
    },
}));

const SESSION_ID = "0199a000-0000-7000-8000-0000000000aa";
const SESSION_VOLUMES_URL = `/api/v1/volumes?sessionId=${SESSION_ID}&pageNumber=1&pageSize=100`;

const page = <T,>(data: T[]) => ({ data, meta: { pagination: { pageNumber: 1, pageSize: 100, totalPages: 1, count: data.length, nextPage: null } } });

const volume = (id: string, temporary: boolean) => ({
    id,
    name: `vol-${id}`,
    description: "",
    userId: "user-1",
    createdBy: "user-1",
    updatedBy: "user-1",
    creatorType: temporary ? "agent" : "human",
    creatorName: temporary ? "coder" : "user-1",
    createdAt: "2026-11-20T10:00:00.000Z",
    updatedAt: "2026-11-20T10:00:00.000Z",
    lastAccess: "2026-11-21T10:00:00.000Z",
    sizeBytes: 0,
    writeLock: null,
    kind: "managed",
    ...(temporary ? { ttl: "24h0m0s", expiresAt: "2026-11-22T10:00:00.000Z" } : {}),
});

afterEach(() => vi.clearAllMocks());

const render = ({ volumes = true, open = true, onConfirm = vi.fn() } = {}) => {
    renderWithProviders(<ChatSessionDeleteDialog open={open} sessionId={SESSION_ID} sessionName="Quarterly report" onCancel={vi.fn()} onConfirm={onConfirm} />, { featureFlags: { volumes } });
    return { onConfirm };
};

describe("ChatSessionDeleteDialog", () => {
    it("describes what deleting the chat does without promising permanent deletion", async () => {
        mockGet.mockResolvedValue(page([]));
        const { onConfirm } = render();

        expect(await screen.findByText("Quarterly report")).toBeInTheDocument();
        expect(screen.getByText(/and its artifacts from your chats and stops any task still running in it/)).toBeInTheDocument();
        expect(screen.queryByText(/permanently/)).not.toBeInTheDocument();
        expect(screen.queryByText(/temporary volume/)).not.toBeInTheDocument();
        expect(screen.queryByText(/attached to this chat/)).not.toBeInTheDocument();

        await userEvent.click(screen.getByRole("button", { name: "Delete" }));
        expect(onConfirm).toHaveBeenCalledOnce();
    });

    it("says the cleanup job deletes the chat's temporary volumes when they expire", async () => {
        mockGet.mockImplementation((url: string) => Promise.resolve(url === SESSION_VOLUMES_URL ? page([volume("a", true), volume("b", true), volume("c", false)]) : page([])));
        render();

        expect(await screen.findByText("This chat has 2 temporary volumes. They are not deleted now: the cleanup job deletes them when they expire.")).toBeInTheDocument();
        expect(screen.getByText("The volume attached to this chat is not deleted with the chat.")).toBeInTheDocument();
    });

    it("says the volumes attached to the chat are not deleted with it", async () => {
        mockGet.mockImplementation((url: string) => Promise.resolve(url === SESSION_VOLUMES_URL ? page([volume("a", false), volume("b", false)]) : page([])));
        render();

        expect(await screen.findByText("The 2 volumes attached to this chat are not deleted with the chat.")).toBeInTheDocument();
        expect(screen.queryByText(/temporary volume/)).not.toBeInTheDocument();
    });

    it("words the notice for a single temporary volume", async () => {
        mockGet.mockImplementation((url: string) => Promise.resolve(url === SESSION_VOLUMES_URL ? page([volume("a", true)]) : page([])));
        render();

        expect(await screen.findByText("This chat has a temporary volume. It is not deleted now: the cleanup job deletes it when it expires.")).toBeInTheDocument();
    });

    it("does not ask for the chat's volumes while the dialog is closed", () => {
        mockGet.mockResolvedValue(page([volume("a", true)]));
        render({ open: false });

        expect(mockGet).not.toHaveBeenCalledWith(SESSION_VOLUMES_URL);
    });

    it("does not ask for the chat's volumes when the volumes feature is off", async () => {
        mockGet.mockResolvedValue(page([volume("a", true)]));
        render({ volumes: false });

        expect(await screen.findByText("Quarterly report")).toBeInTheDocument();
        expect(mockGet).not.toHaveBeenCalledWith(SESSION_VOLUMES_URL);
        expect(screen.queryByText(/temporary volume/)).not.toBeInTheDocument();
    });
});
