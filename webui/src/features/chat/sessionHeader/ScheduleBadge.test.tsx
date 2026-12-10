// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes, useLocation } from "react-router-dom";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ScheduleBadge } from "./ScheduleBadge";

function CurrentSearch() {
    return <p>Schedules page {useLocation().search}</p>;
}

describe("ScheduleBadge", () => {
    test("without interaction it is a read-only chip with the schedule name", () => {
        renderWithProviders(<ScheduleBadge text="Nightly report" scheduledTaskId="t1" />);

        expect(screen.getByText("Nightly report").closest("[data-slot='chip']")).toHaveAttribute("data-variant", "readOnly");
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("a schedule without a name reads Unknown", () => {
        renderWithProviders(<ScheduleBadge scheduledTaskId="t1" />);

        expect(screen.getByText("Unknown")).toBeInTheDocument();
    });

    test("hovering anywhere on a read-only chip says it is a schedule", async () => {
        renderWithProviders(<ScheduleBadge text="Nightly report" scheduledTaskId="t1" />);

        await userEvent.hover(screen.getByText("Nightly report").closest("[data-slot='chip']")!);

        expect(await screen.findByRole("tooltip")).toHaveTextContent("Schedule: Nightly report");
    });

    test("an interactive chip opens the schedule", async () => {
        renderWithProviders(
            <Routes>
                <Route path="/" element={<ScheduleBadge text="Nightly report" scheduledTaskId="t1" interactive />} />
                <Route path="/scheduled-tasks" element={<CurrentSearch />} />
            </Routes>
        );

        const link = screen.getByRole("link", { name: "Go to schedule Nightly report" });
        expect(link).toHaveAttribute("data-variant", "action");

        await userEvent.click(link);

        expect(await screen.findByText("Schedules page ?taskId=t1")).toBeInTheDocument();
    });

    test("an interactive chip's tooltip names the schedule clicking opens", async () => {
        renderWithProviders(<ScheduleBadge text="Nightly report" scheduledTaskId="t1" interactive />);

        await userEvent.hover(screen.getByRole("link", { name: "Go to schedule Nightly report" }));

        expect(await screen.findByRole("tooltip")).toHaveTextContent("Go to Schedule: Nightly report");
    });
});
