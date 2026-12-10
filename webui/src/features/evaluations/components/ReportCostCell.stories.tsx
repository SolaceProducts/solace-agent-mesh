// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { expect, screen, userEvent, within } from "storybook/test";

import type { EvalRunCost } from "@/types/eval";

import { ReportCostCell } from "./ReportCostCell";

const cost = (overrides: Partial<EvalRunCost> = {}): EvalRunCost => ({ total: "0.0991650000", trials: 4, pricedTrials: 4, ...overrides });

const meta = {
    title: "Evaluations/ReportCostCell",
    component: ReportCostCell,
    parameters: {
        layout: "padded",
        docs: {
            description: {
                component: "A report's estimated cost in the Reports page and an experiment's Report History: the amount, with a warning icon when only some trials are priced, or a dash whose tooltip says why there is no amount.",
            },
        },
    },
    args: { cost: cost(), active: false, completedAt: new Date().toISOString() },
} satisfies Meta<typeof ReportCostCell>;

export default meta;
type Story = StoryObj<typeof meta>;

export const AllPriced: Story = {
    args: { cost: cost({ total: "0.1355650000", trials: 8, pricedTrials: 8 }) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await expect(canvas.getByTestId("reportCost")).toHaveTextContent("$0.136");
        await expect(canvas.queryByTestId("reportCostPartial")).not.toBeInTheDocument();
        await userEvent.hover(canvas.getByTestId("reportCost"));
        await expect(await screen.findByRole("tooltip")).toHaveTextContent("$0.135565");
    },
};

export const PartlyPriced: Story = {
    args: { cost: cost({ trials: 8, pricedTrials: 4 }) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await expect(canvas.getByTestId("reportCost")).toHaveTextContent("$0.099");
        await expect(canvas.getByTestId("reportCostPartial")).toHaveTextContent("Partial");
        await userEvent.hover(canvas.getByTestId("reportCostPartial"));
        await expect(await screen.findByRole("tooltip")).toHaveTextContent("Not every run could be priced, usually because a model has no price set, so this total covers only the priced runs. 4 of 8 runs priced.");
    },
};

export const StillRunning: Story = {
    args: { cost: cost({ trials: 2, pricedTrials: 2 }), active: true, completedAt: undefined },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await userEvent.hover(canvas.getByTestId("reportCost"));
        await expect(await screen.findByRole("tooltip")).toHaveTextContent(/so far\./);
    },
};

export const NonePriced: Story = {
    args: { cost: cost({ total: null, pricedTrials: 0 }) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await expect(canvas.getByTestId("reportCost")).toHaveTextContent("No price available");
        await expect(canvas.getByTestId("reportCost")).toHaveClass("decoration-dotted");
        await userEvent.hover(canvas.getByTestId("reportCost"));
        await expect(await screen.findByRole("tooltip")).toHaveTextContent(/No run could be priced\. A model the agent or workflow called has no price set/);
    },
};

export const CostNotTracked: Story = {
    args: { cost: undefined },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await userEvent.hover(canvas.getByTestId("reportCost"));
        await expect(await screen.findByRole("tooltip")).toHaveTextContent(/Cost not available\. This deployment may not track spend/);
    },
};
