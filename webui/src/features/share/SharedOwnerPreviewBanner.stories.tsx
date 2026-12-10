// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, fn, screen, userEvent, waitFor, within } from "storybook/test";

import { SharedOwnerPreviewBanner } from "@/features/share/SharedOwnerPreviewBanner";

import { SHARE_ID, SHARE_NEXT_SNAPSHOT_TIME } from "@/testing/data";
import { withDefaults } from "@/testing/helpers";

import { formatFullSnapshotTime } from "./snapshotTime";

const updateSnapshotBodies = fn();

const meta: Meta<typeof SharedOwnerPreviewBanner> = {
    title: "Share/SharedOwnerPreviewBanner",
    component: SharedOwnerPreviewBanner,
    args: { shareId: SHARE_ID, snapshotTime: "2024-01-02T10:30:00.000Z", hasUnsharedMessages: true, generalAccess: "organization", onGoToChat: fn(), onNotify: fn() },
    beforeEach: () => updateSnapshotBodies.mockClear(),
};

export default meta;
type Story = StoryObj<typeof SharedOwnerPreviewBanner>;

export const SnapshotOutOfDate: Story = {
    parameters: {
        msw: {
            handlers: withDefaults(
                http.post("*/api/v1/share/:shareId/updateSnapshot", async ({ request }) => {
                    updateSnapshotBodies(await request.text());
                    return HttpResponse.json({ snapshotTime: SHARE_NEXT_SNAPSHOT_TIME });
                })
            ),
        },
    },
    play: async ({ canvasElement, args }) => {
        const banner = within(canvasElement).getByTestId("sharedOwnerPreviewBanner");
        expect(banner).toHaveTextContent("Preview — people in your organization you haven't invited see this snapshot from");
        expect(banner).toHaveTextContent("Newer messages aren't in it yet.");

        await userEvent.click(within(banner).getByRole("button", { name: "Update Snapshot" }));

        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("Snapshot updated", "success"));
        expect(updateSnapshotBodies).toHaveBeenCalledTimes(1);
        expect(updateSnapshotBodies).toHaveBeenCalledWith("");

        await userEvent.click(within(banner).getByRole("button", { name: "Go to Chat" }));
        expect(args.onGoToChat).toHaveBeenCalled();
    },
};

export const PreviewOfOneInvitee: Story = {
    args: { previewOfEmail: "alice@example.com" },
    parameters: {
        msw: {
            handlers: withDefaults(
                http.post("*/api/v1/share/:shareId/updateSnapshot", async ({ request }) => {
                    updateSnapshotBodies(await request.text());
                    return HttpResponse.json({ snapshotTime: SHARE_NEXT_SNAPSHOT_TIME });
                })
            ),
        },
    },
    play: async ({ canvasElement, args }) => {
        const banner = within(canvasElement).getByTestId("sharedOwnerPreviewBanner");
        expect(banner).toHaveTextContent("Preview — alice@example.com sees this snapshot from");

        await userEvent.click(within(banner).getByRole("button", { name: "Update Snapshot" }));

        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith("Snapshot updated", "success"));
        expect(updateSnapshotBodies).toHaveBeenCalledWith(JSON.stringify({ userEmail: "alice@example.com" }));
    },
};

export const WholeChatShared: Story = {
    args: { hasUnsharedMessages: false, generalAccess: "invited", onGoToChat: undefined },
    play: async ({ canvasElement }) => {
        const banner = within(canvasElement).getByTestId("sharedOwnerPreviewBanner");
        expect(banner).toHaveTextContent(/^Preview — this is the link's snapshot from .+\. It's up to date\. Only people you invite can open the link, and each sees their own snapshot\.$/);
        expect(within(banner).queryByRole("button", { name: "Update Snapshot" })).toBeNull();
        expect(within(banner).queryByRole("button", { name: "Go to Chat" })).toBeNull();
    },
};

export const ShareFails: Story = {
    parameters: {
        msw: { handlers: withDefaults(http.post("*/api/v1/share/:shareId/updateSnapshot", () => HttpResponse.json({ message: "boom" }, { status: 500 }))) },
    },
    play: async ({ canvasElement, args }) => {
        const banner = within(canvasElement).getByTestId("sharedOwnerPreviewBanner");

        await userEvent.click(within(banner).getByRole("button", { name: "Update Snapshot" }));

        expect(await within(banner).findByText("Couldn't update the snapshot. Try again.")).toBeInTheDocument();
        await waitFor(() => expect(args.onNotify).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't update the snapshot: /), "warning"));
    },
};

export const FullSnapshotTimeOnHover: Story = {
    play: async ({ canvasElement, args }) => {
        const banner = within(canvasElement).getByTestId("sharedOwnerPreviewBanner");

        await userEvent.hover(within(banner).getByTestId("shareSnapshotTime"));

        await waitFor(() => expect(screen.getByRole("tooltip")).toHaveTextContent(formatFullSnapshotTime(args.snapshotTime ?? "")));
    },
};
