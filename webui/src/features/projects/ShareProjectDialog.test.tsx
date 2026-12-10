// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { queryClient } from "@/providers/query/QueryClient";

import { mockProject } from "@/testing/data/projects";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ShareProjectDialog } from "./ShareProjectDialog";

const clipboard = vi.hoisted(() => ({ copyToClipboard: vi.fn(async (_text: string) => true) }));
vi.mock("@/utils/clipboard", () => clipboard);

const VIEWER_EMAIL = "viewer1@example.com";
const sharesResponse = {
    projectId: mockProject.id,
    ownerEmail: "owner@example.com",
    shares: [{ id: "share-1", projectId: mockProject.id, userEmail: VIEWER_EMAIL, accessLevel: "resource_viewer", sharedByEmail: "owner@example.com", createdAt: "2024-01-01T00:00:00Z", updatedAt: "2024-01-01T00:00:00Z" }],
};

const server = setupServer(
    http.get("*/api/v1/config", () => HttpResponse.json({})),
    http.get("*/api/v1/projects/:projectId/shares", () => HttpResponse.json(sharesResponse))
);
const failWith = (method: "post" | "delete") => server.use(http[method]("*/api/v1/projects/:projectId/shares", () => HttpResponse.json({ message: "boom" }, { status: 500 })));

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function renderDialog(onClose = vi.fn()) {
    const addNotification = vi.fn();
    renderWithProviders(<ShareProjectDialog isOpen onClose={onClose} project={mockProject} />, { configContextValues: { identityServiceType: null }, chatContextValues: { addNotification } });
    return { addNotification, onClose };
}

describe("ShareProjectDialog", () => {
    beforeEach(() => {
        queryClient.clear();
        vi.clearAllMocks();
    });

    test("copies the project link", async () => {
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(within(dialog).getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(clipboard.copyToClipboard).toHaveBeenCalledWith(`${window.location.origin}${window.location.pathname}${window.location.search}#/projects/${mockProject.id}`));
        expect(addNotification).toHaveBeenCalledWith("Link copied", "success");
    });

    test("reports a link that could not be copied", async () => {
        clipboard.copyToClipboard.mockResolvedValueOnce(false);
        const { addNotification } = renderDialog();

        await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("Couldn't copy the link to the clipboard", "warning"));
    });

    test("reports a failure to add people and keeps them pending", async () => {
        failWith("post");
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "new@example.com{Enter}");

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't add people/), "warning"));
        expect(within(dialog).getByRole("button", { name: "Remove new@example.com" })).toBeInTheDocument();
    });

    test("reports a failure to remove a person", async () => {
        failWith("delete");
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: `Remove ${VIEWER_EMAIL}` }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(expect.stringMatching(`^Couldn't remove ${VIEWER_EMAIL}`), "warning"));
    });

    test.each([
        ["removes everyone", false, "1 person removed", "success"],
        ["reports a failure to remove everyone", true, "Couldn't remove everyone: boom", "warning"],
    ])("Remove All Users %s", async (_name, fails, wantMessage, wantType) => {
        const removed = vi.fn();
        server.use(
            http.delete("*/api/v1/projects/:projectId/shares", async ({ request }) => {
                removed(await request.json());
                return fails ? HttpResponse.json({ message: "boom" }, { status: 500 }) : HttpResponse.json({ projectId: mockProject.id, deletedCount: 1 });
            })
        );
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        expect(within(within(dialog).getByTestId("peopleColumnHeaders")).getByText("Role")).toBeInTheDocument();
        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove All Users?" })).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(wantMessage, wantType));
        expect(removed).toHaveBeenCalledWith({ userEmails: [VIEWER_EMAIL] });
    });

    test("closes from the close button", async () => {
        const { onClose } = renderDialog();

        await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "Close" }));

        expect(onClose).toHaveBeenCalled();
    });
});
