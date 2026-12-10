// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, fn, screen, userEvent, waitFor, within } from "storybook/test";

import type { ProjectSharesResponse } from "@/types/projects";

import { mockEmptyProject, mockProject } from "@/testing/data/projects";
import { withDefaults } from "@/testing/helpers";
import { withIdentityService, withoutIdentityService } from "@/testing/helpers/parameters";
import { stubClipboard } from "@/testing/helpers/storyClipboard";

import { ShareProjectDialog } from "./ShareProjectDialog";

const OWNER_EMAIL = "owner@example.com";
const VIEWER_EMAIL = "viewer1@example.com";

const share = (userEmail: string) => ({
    id: `share-${userEmail}`,
    projectId: mockProject.id,
    userEmail,
    accessLevel: "resource_viewer" as const,
    sharedByEmail: OWNER_EMAIL,
    createdAt: "2024-01-01T00:00:00Z",
    updatedAt: "2024-01-01T00:00:00Z",
});

function createProjectShareBackend(initialEmails: string[]) {
    let emails = [...initialEmails];
    const requests = { create: fn(), remove: fn() };
    const handlers = withDefaults(
        http.get("*/api/v1/projects/:projectId/shares", () => HttpResponse.json({ projectId: mockProject.id, ownerEmail: OWNER_EMAIL, shares: emails.map(share) } satisfies ProjectSharesResponse)),
        http.post("*/api/v1/projects/:projectId/shares", async ({ request }) => {
            const body = (await request.json()) as { shares: { userEmail: string }[] };
            requests.create(body);
            emails = [...emails, ...body.shares.map(s => s.userEmail)];
            return HttpResponse.json({ projectId: mockProject.id, created: body.shares.map(s => share(s.userEmail)), updated: [], totalProcessed: body.shares.length }, { status: 201 });
        }),
        http.delete("*/api/v1/projects/:projectId/shares", async ({ request }) => {
            const body = (await request.json()) as { userEmails: string[] };
            requests.remove(body);
            emails = emails.filter(e => !body.userEmails.includes(e));
            return HttpResponse.json({ projectId: mockProject.id, deletedCount: body.userEmails.length, deletedEmails: body.userEmails });
        }),
        http.get("*/api/v1/people/search", () => HttpResponse.json({ data: [{ id: "person-1", workEmail: "alice@example.com", displayName: "Alice" }] }))
    );
    const reset = () => {
        emails = [...initialEmails];
        Object.values(requests).forEach(r => r.mockClear());
    };
    return { handlers, requests, reset };
}

const sharedBackend = createProjectShareBackend([VIEWER_EMAIL]);
const emptyBackend = createProjectShareBackend([]);

const meta = {
    title: "Projects/ShareProjectDialog",
    component: ShareProjectDialog,
    parameters: {
        docs: { description: { component: "Shares a project through the common share dialog: add people by email, remove them, and copy the project link." } },
        msw: { handlers: sharedBackend.handlers },
    },
    beforeEach: () => sharedBackend.reset(),
    args: { isOpen: true, onClose: fn(), project: mockProject },
} satisfies Meta<typeof ShareProjectDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

const findDialog = () => screen.findByRole("dialog");

export const WithExistingShares: Story = {
    play: async () => {
        const dialog = await findDialog();
        expect(within(dialog).getByRole("heading", { name: /^Share\s*“\s*Test Project\s*”$/ })).toBeInTheDocument();
        const owner = await within(dialog).findByTestId("owner-row");
        expect(owner).toHaveTextContent(OWNER_EMAIL);
        expect(within(owner).getByTestId("role")).toHaveTextContent("Owner");
        const row = await within(dialog).findByTestId("share-row");
        expect(row).toHaveTextContent(VIEWER_EMAIL);
        expect(within(row).getByTestId("role")).toHaveTextContent("Viewer");
        expect(within(dialog).getByTestId("shareFooterStatus")).toHaveTextContent("Only people with access can open this link");
        expect(within(dialog).queryByRole("combobox", { name: "General access" })).toBeNull();
    },
};

export const EmptyState: Story = {
    args: { project: mockEmptyProject },
    parameters: { msw: { handlers: emptyBackend.handlers } },
    beforeEach: () => emptyBackend.reset(),
    play: async () => {
        const dialog = await findDialog();
        expect(await within(dialog).findByTestId("owner-row")).toHaveTextContent(OWNER_EMAIL);
        expect(within(dialog).queryAllByTestId("share-row")).toHaveLength(0);
    },
};

export const AddPeople: Story = {
    parameters: withoutIdentityService,
    play: async () => {
        const dialog = await findDialog();
        await within(dialog).findByTestId("share-row");
        const input = within(dialog).getByLabelText("User Emails");

        await userEvent.type(input, "new@example.com,second@example.com{Enter}");

        await waitFor(() =>
            expect(sharedBackend.requests.create).toHaveBeenCalledWith({
                shares: [
                    { userEmail: "new@example.com", accessLevel: "resource_viewer" },
                    { userEmail: "second@example.com", accessLevel: "resource_viewer" },
                ],
            })
        );
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(3));
    },
};

export const SearchPeople: Story = {
    parameters: { ...withIdentityService("okta") },
    play: async () => {
        const dialog = await findDialog();
        await userEvent.type(within(dialog).getByLabelText("User Emails"), "ali");
        await userEvent.click(await screen.findByRole("button", { name: "alice@example.com" }));
        expect(within(dialog).getByRole("button", { name: "Remove alice@example.com" })).toBeInTheDocument();
    },
};

export const RemovePerson: Story = {
    play: async () => {
        const dialog = await findDialog();
        await userEvent.click(await within(dialog).findByRole("button", { name: `Remove ${VIEWER_EMAIL}` }));

        await waitFor(() => expect(sharedBackend.requests.remove).toHaveBeenCalledWith({ userEmails: [VIEWER_EMAIL] }));
        await waitFor(() => expect(within(dialog).queryAllByTestId("share-row")).toHaveLength(0));
    },
};

export const CopyLink: Story = {
    play: async () => {
        const clipboard = stubClipboard();
        const dialog = await findDialog();

        await userEvent.click(within(dialog).getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(clipboard.writeText).toHaveBeenCalledWith(expect.stringMatching(/#\/projects\/project-1$/)));
        expect(within(dialog).getByRole("button", { name: "Copy Link" })).toHaveTextContent("Copied");
    },
};
