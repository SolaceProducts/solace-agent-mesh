// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { createRef } from "react";
import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, fn, within } from "storybook/test";

import { LifecycleBadge } from "@/ui/lifecycleBadge";

import { NewSessionButton } from "@/common";

import { SessionHeader } from "./SessionHeader";

const session = { id: "session-1", name: "Quarterly report", createdAt: "", updatedAt: "", project: { id: "p1", name: "Finance" } };
const menu = { session, onRename: fn(), onRenameWithAI: fn(), onMove: fn(), onDelete: fn(), onGoToProject: fn() };

const SUBPIXEL_ROUNDING = 1;

const meta = {
    title: "Chat/SessionHeader",
    component: SessionHeader,
    args: { title: "Quarterly report", leadingAction: <NewSessionButton tooltip="New Chat" />, menu },
} satisfies Meta<typeof SessionHeader>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Chat: Story = {
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        expect(canvas.getByRole("button", { name: "New Chat" })).toBeInTheDocument();
        expect(canvas.getByRole("button", { name: "Session actions" })).toBeInTheDocument();
    },
};

export const InProject: Story = {
    args: { project: { id: "p1", name: "Finance" } },
    play: async ({ canvasElement }) => {
        expect(within(canvasElement).getByRole("link", { name: "Go to project Finance" })).toHaveAttribute("href", "/projects/p1");
    },
};

export const Scheduled: Story = {
    args: { title: "Nightly report", project: { id: "p1", name: "Finance" }, schedule: { id: "t1", name: "Nightly" } },
    parameters: { configContext: { schedulerEnabled: true }, featureContext: { scheduler: true } },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        expect(canvas.getByRole("link", { name: "Go to project Finance" })).toHaveAttribute("href", "/projects/p1");
        expect(canvas.getByRole("link", { name: "Go to schedule Nightly" })).toHaveAttribute("href", "/scheduled-tasks?taskId=t1");
    },
};

export const NarrowHeaderShrinksChipsFirst: Story = {
    args: { title: "Nightly report", project: { id: "p1", name: "Finance and Operations" }, schedule: { id: "t1", name: "Nightly revenue rollup" } },
    decorators: [
        Story => (
            <div className="w-120">
                <Story />
            </div>
        ),
    ],
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        const title = canvas.getByRole("button", { name: "Nightly report" });
        expect(title.scrollWidth - title.clientWidth).toBeLessThanOrEqual(SUBPIXEL_ROUNDING);
        for (const name of ["Finance and Operations", "Nightly revenue rollup"]) {
            const label = canvas.getByText(name);
            expect(label.scrollWidth).toBeGreaterThan(label.clientWidth);
        }
    },
};

export const Renaming: Story = {
    args: { rename: { value: "Quarterly report", inputRef: createRef<HTMLInputElement>(), onChange: fn(), onCommit: fn(), onCancel: fn() } },
    play: async ({ canvasElement }) => {
        expect(within(canvasElement).getByRole("textbox", { name: "Session name" })).toHaveValue("Quarterly report");
    },
};

export const RenamingFillsHeader: Story = {
    args: {
        title: "A long session title that keeps going so the rename box has plenty to show",
        project: { id: "p1", name: "Finance" },
        buttons: [<NewSessionButton key="extra" tooltip="Extra page button" />],
        rename: { value: "A long session title that keeps going so the rename box has plenty to show", inputRef: createRef<HTMLInputElement>(), onChange: fn(), onCommit: fn(), onCancel: fn() },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        const input = canvas.getByRole("textbox", { name: "Session name" });
        const menuButton = canvas.getByRole("button", { name: "Session actions" });
        const leading = canvas.getByRole("button", { name: "New Chat" });
        const inputBox = input.getBoundingClientRect();
        expect(inputBox.width).toBeGreaterThan(400);
        expect(inputBox.left).toBeGreaterThan(leading.getBoundingClientRect().right);
        expect(menuButton.getBoundingClientRect().right).toBeLessThanOrEqual(canvasElement.getBoundingClientRect().right);
        expect(canvas.getByText("Finance")).toBeVisible();
    },
};

export const Build: Story = {
    args: {
        title: "Weather assistant",
        project: { id: "p1", name: "Finance" },
        badges: <LifecycleBadge>EXPERIMENTAL</LifecycleBadge>,
        leadingAction: <NewSessionButton tooltip="New Quick Build" />,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        expect(canvas.getByRole("button", { name: "New Quick Build" })).toBeInTheDocument();
        expect(canvas.getByText("EXPERIMENTAL")).toBeInTheDocument();
        expect(canvas.getByRole("button", { name: "Session actions" })).toBeInTheDocument();
    },
};
