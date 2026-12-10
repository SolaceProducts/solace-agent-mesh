// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { Link } from "react-router-dom";
import { expect, fn, userEvent, within } from "storybook/test";

import { Chip, type ChipProps } from "./chip";

const meta = {
    title: "UI/Chip",
    component: Chip,
    parameters: {
        layout: "padded",
        docs: {
            description: { component: "Read-only chips show a value; action chips do something when clicked. Both follow the light or dark theme." },
        },
    },
} satisfies Meta<typeof Chip>;

export default meta;
type Story = StoryObj<typeof meta>;

function AllStatesGrid({ onClick }: Readonly<{ onClick: ChipProps["onClick"] }>) {
    return (
        <div className="flex flex-col gap-4">
            <div className="flex items-center gap-4">
                <Chip>Read Only Chip</Chip>
                <Chip tooltip="Shows the full value">Read Only Chip with tooltip</Chip>
            </div>
            <div className="flex items-center gap-4">
                <Chip variant="action" asChild onClick={onClick}>
                    <Link to="/chips/action">Action Chip</Link>
                </Chip>
            </div>
        </div>
    );
}

const playAllStates: Story["play"] = async ({ canvasElement, args }) => {
    const canvas = within(canvasElement);

    expect(canvas.getByText("Read Only Chip")).toHaveAttribute("data-variant", "readOnly");

    const action = canvas.getByRole("link", { name: "Action Chip" });
    expect(action).toHaveAttribute("data-variant", "action");
    await userEvent.click(action);
    expect(args.onClick).toHaveBeenCalledTimes(1);
};

export const AllStates: Story = {
    args: { onClick: fn() },
    render: args => <AllStatesGrid onClick={args.onClick} />,
    play: playAllStates,
};

export const AllStatesDark: Story = {
    args: { onClick: fn() },
    globals: { theme: "dark" },
    render: args => <AllStatesGrid onClick={args.onClick} />,
    play: playAllStates,
};
