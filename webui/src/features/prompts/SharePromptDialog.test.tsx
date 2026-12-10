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

import { weatherPromptGroup } from "@/testing/data/prompts";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { SharePromptDialog } from "./SharePromptDialog";

const EDITOR_EMAIL = "editor@example.com";
const sharesResponse = {
    data: [{ id: "share-1", userEmail: EDITOR_EMAIL, accessLevel: "resource_editor", sharedByEmail: "user-id", createdAt: "2026-05-29T08:00:00Z", updatedAt: "2026-05-29T08:00:00Z" }],
    meta: { pagination: { pageNumber: 1, pageSize: 1, totalPages: 1, count: 1, nextPage: null } },
};
const SHARES_PATH = "*/api/v1/prompts/groups/:groupId/shares";
const SHARE_ITEM_PATH = "*/api/v1/prompts/groups/:groupId/shares/:email";

const requests = { create: vi.fn(), remove: vi.fn() };
const server = setupServer(
    http.get("*/api/v1/config", () => HttpResponse.json({})),
    http.get(SHARES_PATH, () => HttpResponse.json(sharesResponse)),
    http.post(SHARES_PATH, async ({ request }) => {
        requests.create(await request.json());
        return HttpResponse.json({ created: [], updated: [], totalProcessed: 1 }, { status: 201 });
    }),
    http.delete(SHARE_ITEM_PATH, ({ params }) => {
        requests.remove(params.email);
        return new HttpResponse(null, { status: 204 });
    })
);
const failWith = (method: "post" | "delete", path: string) => server.use(http[method](path, () => HttpResponse.json({ message: "boom" }, { status: 500 })));

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

function renderDialog() {
    const addNotification = vi.fn();
    renderWithProviders(<SharePromptDialog isOpen onClose={vi.fn()} promptGroup={weatherPromptGroup} />, { configContextValues: { identityServiceType: null }, chatContextValues: { addNotification } });
    return { addNotification };
}

describe("SharePromptDialog", () => {
    beforeEach(() => {
        queryClient.clear();
        vi.clearAllMocks();
    });

    test("shows the owner, each person's role, and no link to copy", async () => {
        renderDialog();
        const dialog = await screen.findByRole("dialog");

        expect(within(await within(dialog).findByTestId("owner-row")).getByTestId("role")).toHaveTextContent("Owner");
        expect(within(await within(dialog).findByTestId("share-row")).getByRole("combobox", { name: `Role for ${EDITOR_EMAIL}` })).toHaveTextContent("Editor");
        expect(within(dialog).queryByRole("button", { name: /copy link/i })).toBeNull();
    });

    test("adds people as viewers unless another role is picked", async () => {
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "new@example.com{Enter}");

        await waitFor(() => expect(requests.create).toHaveBeenCalledWith({ shares: [{ userEmail: "new@example.com", accessLevel: "resource_viewer" }] }));
        expect(addNotification).toHaveBeenCalledWith("1 person added as Viewer", "success");
    });

    test("reports a failure to add people and keeps them pending", async () => {
        failWith("post", SHARES_PATH);
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "new@example.com{Enter}");

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't add people/), "warning"));
        expect(within(dialog).getByRole("button", { name: "Remove new@example.com" })).toBeInTheDocument();
    });

    test("removes a person", async () => {
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: `Remove ${EDITOR_EMAIL}` }));

        await waitFor(() => expect(requests.remove).toHaveBeenCalledWith(EDITOR_EMAIL));
        expect(addNotification).toHaveBeenCalledWith(`${EDITOR_EMAIL} removed`, "success");
    });

    test.each([
        ["removes everyone", undefined, "2 people removed", "success"],
        ["reports the people it could not remove", "other@example.com", "Couldn't remove 1 person. Try again.", "warning"],
    ])("Remove All Users %s", async (_name, failingEmail, wantMessage, wantType) => {
        const twoShares = { ...sharesResponse, data: [...sharesResponse.data, { ...sharesResponse.data[0], id: "share-2", userEmail: "other@example.com", accessLevel: "resource_viewer" }] };
        server.use(
            http.get(SHARES_PATH, () => HttpResponse.json(twoShares)),
            http.delete(SHARE_ITEM_PATH, ({ params }) => {
                requests.remove(params.email);
                return params.email === failingEmail ? HttpResponse.json({ message: "boom" }, { status: 500 }) : new HttpResponse(null, { status: 204 });
            })
        );
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove All Users?" })).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(wantMessage, wantType));
        expect(requests.remove.mock.calls.map(call => call[0]).sort()).toEqual([EDITOR_EMAIL, "other@example.com"]);
    });

    test("reports a failure to remove a person", async () => {
        failWith("delete", SHARE_ITEM_PATH);
        const { addNotification } = renderDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: `Remove ${EDITOR_EMAIL}` }));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith(expect.stringMatching(`^Couldn't remove ${EDITOR_EMAIL}`), "warning"));
    });
});
