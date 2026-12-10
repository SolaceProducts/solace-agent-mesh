// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";

import { RunAsSelect } from "./RunAsSelect";

const LONGEST_DISPLAY_NAME = "Service account for the overnight reconciliation jobs of the finance team ".repeat(4).slice(0, 255);

const LONGEST_NAME = "nightly_reconciliation_".repeat(12).slice(0, 255);

const meta = {
    title: "Common/RunAsSelect",
    component: RunAsSelect,
    parameters: { layout: "padded" },
    decorators: [
        Story => (
            <div className="w-80">
                <Story />
            </div>
        ),
    ],
} satisfies Meta<typeof RunAsSelect>;

export default meta;
type Story = StoryObj<typeof meta>;

export const LongDisplayName: Story = {
    args: {
        value: "default",
        onValueChange: () => {},
        ariaLabel: "Run As Service Account",
        accounts: [{ value: "default", displayName: "Default" }, { value: LONGEST_NAME, displayName: LONGEST_DISPLAY_NAME }, { value: "helpdesk" }],
    },
    play: async ({ canvasElement }) => {
        const trigger = within(canvasElement).getByRole("combobox", { name: "Run As Service Account" });
        await userEvent.click(trigger);
        const list = await screen.findByRole("listbox");
        await waitFor(() => expect(within(list).getByText(LONGEST_DISPLAY_NAME)).toBeVisible());
        await expect(list.getBoundingClientRect().width).toBeLessThanOrEqual(trigger.getBoundingClientRect().width);
        for (const longText of [LONGEST_NAME, LONGEST_DISPLAY_NAME]) {
            const shown = within(list).getByText(longText);
            await expect(shown.getBoundingClientRect().right).toBeLessThanOrEqual(list.getBoundingClientRect().right);
        }
    },
};
