// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";

import { ShareButton } from "@/features/share/ShareButton";

const meta = {
    title: "Share/ShareButton",
    component: ShareButton,
    args: { sessionId: "session-1", sessionTitle: "Quarterly report", onClick: fn() },
} satisfies Meta<typeof ShareButton>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Private: Story = {
    args: { shareScope: "private" },
    play: async ({ canvasElement, args }) => {
        const button = within(canvasElement).getByRole("button", { name: "Share" });
        expect(button).toHaveAttribute("title", "Only you can see this chat. Share it");
        await userEvent.click(button);
        expect(args.onClick).toHaveBeenCalledTimes(1);
    },
};

export const SharedWithOrganization: Story = {
    args: { shareScope: "organization" },
    play: async ({ canvasElement }) => {
        expect(within(canvasElement).getByRole("button", { name: "Share" })).toHaveAttribute("title", "Anyone in your organization can view. Manage sharing");
    },
};

export const SharedWithSpecificPeople: Story = {
    args: { shareScope: "invited" },
    play: async ({ canvasElement }) => {
        expect(within(canvasElement).getByRole("button", { name: "Share" })).toHaveAttribute("title", "Shared with specific people. Manage sharing");
    },
};
