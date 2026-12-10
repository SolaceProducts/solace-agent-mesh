// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, userEvent, within } from "storybook/test";

import { SharedItemUnavailable } from "./SharedItemUnavailable";

const meta: Meta<typeof SharedItemUnavailable> = {
    title: "Common/SharedItemUnavailable",
    component: SharedItemUnavailable,
    args: { title: "Item not found", message: "The item either doesn’t exist or you don’t have permission to access it.", goBackLabel: "Go back", onGoBack: fn() },
};

export default meta;
type Story = StoryObj<typeof SharedItemUnavailable>;

export const Default: Story = {
    play: async ({ canvasElement, args }) => {
        const canvas = within(canvasElement);
        expect(canvas.getByRole("heading", { name: "Item not found" })).toBeInTheDocument();
        expect(canvas.getByText(args.message)).toBeInTheDocument();
        await userEvent.click(canvas.getByRole("button", { name: "Go back" }));
        expect(args.onGoBack).toHaveBeenCalled();
    },
};
