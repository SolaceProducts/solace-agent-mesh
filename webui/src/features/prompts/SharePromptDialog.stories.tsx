// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, fn, screen, userEvent, waitFor, within } from "storybook/test";

import type { PromptShareAccessLevel } from "@/types/promptSharing";

import { weatherPromptGroup } from "@/testing/data/prompts";
import { paginatedResponse, withDefaults } from "@/testing/helpers";
import { withoutIdentityService } from "@/testing/helpers/parameters";

import { SharePromptDialog } from "./SharePromptDialog";

const OWNER_EMAIL = weatherPromptGroup.userId;
const VIEWER_EMAIL = "viewer@example.com";
const EDITOR_EMAIL = "editor@example.com";

type ShareSeed = { userEmail: string; accessLevel: PromptShareAccessLevel };

const toShare = ({ userEmail, accessLevel }: ShareSeed) => ({
    id: `share-${userEmail}`,
    userEmail,
    accessLevel,
    sharedByEmail: OWNER_EMAIL,
    createdAt: "2026-05-29T08:00:00Z",
    updatedAt: "2026-05-29T08:00:00Z",
});

function createPromptShareBackend(initial: ShareSeed[], { failUpdate = false } = {}) {
    let shares = [...initial];
    const requests = { create: fn(), update: fn() };
    const handlers = withDefaults(
        http.get("*/api/v1/prompts/groups/:groupId/shares", () => HttpResponse.json(paginatedResponse(shares.map(toShare)))),
        http.post("*/api/v1/prompts/groups/:groupId/shares", async ({ request }) => {
            const body = (await request.json()) as { shares: ShareSeed[] };
            requests.create(body);
            shares = [...shares, ...body.shares];
            return HttpResponse.json({ created: body.shares.map(toShare), updated: [], totalProcessed: body.shares.length }, { status: 201 });
        }),
        http.patch("*/api/v1/prompts/groups/:groupId/shares/:email", async ({ request, params }) => {
            const { accessLevel } = (await request.json()) as { accessLevel: PromptShareAccessLevel };
            const email = decodeURIComponent(String(params.email));
            requests.update(email, accessLevel);
            if (failUpdate) return HttpResponse.json({ message: "boom" }, { status: 500 });
            shares = shares.map(s => (s.userEmail === email ? { ...s, accessLevel } : s));
            return HttpResponse.json(toShare({ userEmail: email, accessLevel }));
        })
    );
    const reset = () => {
        shares = [...initial];
        Object.values(requests).forEach(r => r.mockClear());
    };
    return { handlers, requests, reset };
}

const seededShares: ShareSeed[] = [
    { userEmail: VIEWER_EMAIL, accessLevel: "resource_viewer" },
    { userEmail: EDITOR_EMAIL, accessLevel: "resource_editor" },
];
const backend = createPromptShareBackend(seededShares);
const failingUpdateBackend = createPromptShareBackend(seededShares, { failUpdate: true });

const meta = {
    title: "Prompts/SharePromptDialog",
    component: SharePromptDialog,
    parameters: {
        docs: { description: { component: "Shares a prompt template through the common share dialog: add people as viewers or editors, change a person's role, and remove them." } },
        msw: { handlers: backend.handlers },
        ...withoutIdentityService,
    },
    beforeEach: () => backend.reset(),
    args: { isOpen: true, onClose: fn(), promptGroup: weatherPromptGroup },
} satisfies Meta<typeof SharePromptDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

const findDialog = () => screen.findByRole("dialog");
const pickRole = async (combobox: HTMLElement, role: string) => {
    await userEvent.click(combobox);
    await userEvent.click(await screen.findByRole("option", { name: new RegExp(`^${role}`) }));
};

export const OwnerEditorAndViewer: Story = {
    play: async () => {
        const dialog = await findDialog();
        expect(within(await within(dialog).findByTestId("owner-row")).getByTestId("role")).toHaveTextContent("Owner");
        expect(await within(dialog).findByRole("combobox", { name: `Role for ${VIEWER_EMAIL}` })).toHaveTextContent("Viewer");
        expect(within(dialog).getByRole("combobox", { name: `Role for ${EDITOR_EMAIL}` })).toHaveTextContent("Editor");
        expect(within(dialog).getByRole("combobox", { name: "Role for people you add" })).toHaveTextContent("Viewer");
        expect(within(dialog).queryByRole("button", { name: /copy link/i })).toBeNull();
    },
};

export const AddAsEditor: Story = {
    play: async () => {
        const dialog = await findDialog();
        await within(dialog).findAllByTestId("share-row");

        await pickRole(within(dialog).getByRole("combobox", { name: "Role for people you add" }), "Editor");
        await userEvent.type(within(dialog).getByLabelText("User Emails"), "new@example.com{Enter}");

        await waitFor(() => expect(backend.requests.create).toHaveBeenCalledWith({ shares: [{ userEmail: "new@example.com", accessLevel: "resource_editor" }] }));
        expect(await within(dialog).findByRole("combobox", { name: "Role for new@example.com" })).toHaveTextContent("Editor");
    },
};

export const ChangeRole: Story = {
    play: async () => {
        const dialog = await findDialog();

        await pickRole(await within(dialog).findByRole("combobox", { name: `Role for ${VIEWER_EMAIL}` }), "Editor");

        await waitFor(() => expect(backend.requests.update).toHaveBeenCalledWith(VIEWER_EMAIL, "resource_editor"));
        await waitFor(() => expect(within(dialog).getByRole("combobox", { name: `Role for ${VIEWER_EMAIL}` })).toHaveTextContent("Editor"));
    },
};

export const ChangeRoleFails: Story = {
    parameters: { msw: { handlers: failingUpdateBackend.handlers } },
    beforeEach: () => failingUpdateBackend.reset(),
    play: async () => {
        const dialog = await findDialog();

        await pickRole(await within(dialog).findByRole("combobox", { name: `Role for ${EDITOR_EMAIL}` }), "Viewer");

        await waitFor(() => expect(failingUpdateBackend.requests.update).toHaveBeenCalledWith(EDITOR_EMAIL, "resource_viewer"));
        await waitFor(() => expect(within(dialog).getByRole("combobox", { name: `Role for ${EDITOR_EMAIL}` })).toHaveTextContent("Editor"));
    },
};
