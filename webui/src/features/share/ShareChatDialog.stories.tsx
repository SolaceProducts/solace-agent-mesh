// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, screen, userEvent, waitFor, within } from "storybook/test";

import { PRIVATE_LINK_COPIED_MESSAGE } from "@/common/share/generalAccess";

import { ShareChatDialog } from "@/features/share/ShareChatDialog";

import { buildShareLink, buildShareUser, SHARE_OWNER_EMAIL, SHARE_SESSION_ID } from "@/testing/data";
import { withDefaults } from "@/testing/helpers";
import { stubClipboard } from "@/testing/helpers/storyClipboard";

import { createShareStoryBackend } from "./shareStoryBackend";

const baseArgs = {
    sessionId: SHARE_SESSION_ID,
    sessionTitle: "My Chat Session",
    open: true,
    onOpenChange: fn(),
    onNotify: fn(),
};

const meta: Meta<typeof ShareChatDialog> = {
    title: "Share/ShareChatDialog",
    component: ShareChatDialog,
    tags: ["autodocs"],
    args: baseArgs,
    parameters: {
        configContext: { identityServiceType: null },
    },
};

export default meta;
type Story = StoryObj<typeof ShareChatDialog>;

const findDialog = () => screen.findByRole("dialog");
const linkStatus = async () => within(await findDialog()).findByTestId("shareLinkStatus");

const privateBackend = createShareStoryBackend(() => ({ link: null, users: [], canManage: true }));

export const PrivateLinkCopied: Story = {
    parameters: { msw: { handlers: withDefaults(...privateBackend.handlers) } },
    beforeEach: () => privateBackend.reset(),
    play: async ({ args }) => {
        const clipboard = stubClipboard();
        const dialog = await findDialog();
        await within(dialog).findByText(`${SHARE_OWNER_EMAIL}`);
        expect(await linkStatus()).toHaveTextContent("Only you can open this link");
        expect(within(dialog).queryByTestId("shareSnapshotTime")).toBeNull();
        expect(privateBackend.requests.create).not.toHaveBeenCalled();

        await userEvent.click(within(dialog).getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith(PRIVATE_LINK_COPIED_MESSAGE, "info"));
        expect(privateBackend.requests.create).toHaveBeenCalledWith({ generalAccess: "invited" });
        expect(clipboard.write.mock.calls.length + clipboard.writeText.mock.calls.length).toBeGreaterThan(0);
        expect(await within(dialog).findByTestId("shareSnapshotTime")).toBeInTheDocument();
    },
};

const invitedBackend = createShareStoryBackend(() => ({ link: buildShareLink(), users: [buildShareUser("viewer@example.com")], canManage: true }));

export const InvitedPeople: Story = {
    parameters: { msw: { handlers: withDefaults(...invitedBackend.handlers) } },
    beforeEach: () => invitedBackend.reset(),
    play: async ({ args }) => {
        stubClipboard();
        const dialog = await findDialog();
        const row = await within(dialog).findByTestId("share-row");
        expect(row).toHaveTextContent("viewer@example.com");
        expect(within(row).getByTestId("role")).toHaveTextContent("Viewer");
        expect(within(within(dialog).getByTestId("owner-row")).getByTestId("role")).toHaveTextContent("Owner");
        expect(within(row).queryByRole("combobox")).toBeNull();
        expect(await linkStatus()).toHaveTextContent("Only people invited can open this link");
        expect(within(dialog).getByTestId("generalAccessIconInvited")).toBeInTheDocument();

        await userEvent.click(within(dialog).getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("Link copied", "success"));
        expect(invitedBackend.requests.create).not.toHaveBeenCalled();
    },
};

const organizationBackend = createShareStoryBackend(() => ({ link: buildShareLink({ generalAccess: "organization" }), users: [], canManage: true }));

export const SharedWithOrganization: Story = {
    parameters: { msw: { handlers: withDefaults(...organizationBackend.handlers) } },
    beforeEach: () => organizationBackend.reset(),
    play: async () => {
        const dialog = await findDialog();
        await waitFor(async () => expect(await linkStatus()).toHaveTextContent("Anyone in your organization with the link sees the chat as of"));
        expect(within(dialog).getByRole("button", { name: "Copy Link" })).toBeInTheDocument();
        expect(within(dialog).getByTestId("generalAccessIconOrganization")).toBeInTheDocument();
        expect(within(dialog).getByRole("combobox", { name: "General access" })).toHaveTextContent("Anyone in your organization");
    },
};

const narrowBackend = createShareStoryBackend(() => ({ link: buildShareLink({ generalAccess: "organization" }), users: [], canManage: true }));

export const NarrowToInvited: Story = {
    parameters: { msw: { handlers: withDefaults(...narrowBackend.handlers) } },
    beforeEach: () => narrowBackend.reset(),
    play: async () => {
        const dialog = await findDialog();
        await waitFor(async () => expect(await linkStatus()).toHaveTextContent("Anyone in your organization with the link sees the chat as of"));
        await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "General access" })).toBeEnabled());

        await userEvent.click(within(dialog).getByRole("combobox", { name: "General access" }));
        await userEvent.click(await screen.findByRole("option", { name: "Only people invited" }));

        await waitFor(() => expect(narrowBackend.requests.patch).toHaveBeenCalledWith({ generalAccess: "invited" }));
        await waitFor(async () => expect(await linkStatus()).toHaveTextContent("Only you can open this link"));
    },
};

const domainBackend = createShareStoryBackend(() => ({ link: buildShareLink({ generalAccess: "organization", allowedDomains: ["example.com"] }), users: [], canManage: true }));

export const OrganizationWithAllowedDomain: Story = {
    parameters: { msw: { handlers: withDefaults(...domainBackend.handlers) } },
    beforeEach: () => domainBackend.reset(),
    play: async () => {
        const dialog = await findDialog();
        await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "General access" })).toHaveTextContent("Anyone at example.com"));
    },
};

const changeBackend = createShareStoryBackend(() => ({ link: buildShareLink(), users: [buildShareUser("viewer@example.com")], canManage: true }));

export const ChangeGeneralAccess: Story = {
    parameters: { msw: { handlers: withDefaults(...changeBackend.handlers) } },
    beforeEach: () => changeBackend.reset(),
    play: async ({ args }) => {
        const dialog = await findDialog();
        await within(dialog).findByTestId("share-row");

        await waitFor(() => expect(within(dialog).getByRole("combobox", { name: "General access" })).toBeEnabled());
        await userEvent.click(within(dialog).getByRole("combobox", { name: "General access" }));
        await userEvent.click(await screen.findByRole("option", { name: "Anyone in your organization" }));

        await waitFor(() => expect(changeBackend.requests.patch).toHaveBeenCalledWith({ generalAccess: "organization" }));
        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("Anyone in your organization with the link can view now", "success"));
        await waitFor(async () => expect(await linkStatus()).toHaveTextContent("Anyone in your organization with the link sees the chat as of"));
        expect(within(dialog).getByTestId("generalAccessIconOrganization")).toBeInTheDocument();
    },
};

const perPersonBackend = createShareStoryBackend(() => ({
    link: buildShareLink(),
    users: [buildShareUser("alice@example.com", { hasUnsharedMessages: true }), buildShareUser("bob@example.com", { hasUnsharedMessages: false })],
    canManage: true,
}));

export const PerPersonSnapshots: Story = {
    parameters: { msw: { handlers: withDefaults(...perPersonBackend.handlers) } },
    beforeEach: () => perPersonBackend.reset(),
    play: async ({ args }) => {
        const dialog = await findDialog();
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));
        expect(within(dialog).getByText("Snapshot From")).toBeInTheDocument();
        expect(within(within(dialog).getByRole("region", { name: "Sharing Link" })).queryByTestId("shareSnapshotTime")).toBeNull();
        expect(within(dialog).queryByRole("button", { name: "Update Snapshot for bob@example.com" })).toBeNull();

        await userEvent.click(within(dialog).getByRole("button", { name: "Update Snapshot for alice@example.com" }));

        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("Snapshot updated for alice@example.com", "success"));
        expect(perPersonBackend.requests.updateSnapshot).toHaveBeenCalledWith({ userEmail: "alice@example.com" });
        await waitFor(() => expect(within(dialog).queryByRole("button", { name: "Update Snapshot for alice@example.com" })).toBeNull());
    },
};

const removePersonBackend = createShareStoryBackend(() => ({ link: buildShareLink(), users: [buildShareUser("alice@example.com")], canManage: true }));

export const RemovePersonFromMenu: Story = {
    parameters: { msw: { handlers: withDefaults(...removePersonBackend.handlers) } },
    beforeEach: () => removePersonBackend.reset(),
    play: async ({ args }) => {
        const dialog = await findDialog();
        await within(dialog).findByTestId("share-row");

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for alice@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove alice@example.com?" });
        expect(confirm).toHaveTextContent("alice@example.com currently sees a snapshot of this chat.");
        await userEvent.click(within(confirm).getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(removePersonBackend.requests.removeUsers).toHaveBeenCalledWith({ userEmails: ["alice@example.com"] }));
        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("alice@example.com removed", "success"));
        await waitFor(() => expect(within(dialog).queryAllByTestId("share-row")).toHaveLength(0));
    },
};
