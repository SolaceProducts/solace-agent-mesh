// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { Chip } from "./chip";

describe("Chip", () => {
    test("a read-only chip shows its text and offers nothing to click or focus", () => {
        renderWithProviders(<Chip>Finance</Chip>);

        const chip = screen.getByText("Finance");
        expect(chip).toHaveAttribute("data-variant", "readOnly");
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
        expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });

    test("an action chip takes on its child's role and keeps the chip look", () => {
        renderWithProviders(
            <Chip variant="action" asChild>
                <a href="/projects/p1" aria-label="Go to project Finance">
                    Finance
                </a>
            </Chip>
        );

        const link = screen.getByRole("link", { name: "Go to project Finance" });
        expect(link).toHaveAttribute("href", "/projects/p1");
        expect(link).toHaveAttribute("data-slot", "chip");
        expect(link).toHaveAttribute("data-variant", "action");
    });

    test("an action chip runs its click handler", async () => {
        const onClick = vi.fn();
        renderWithProviders(
            <Chip variant="action" asChild onClick={onClick}>
                <a href="#finance">Finance</a>
            </Chip>
        );

        await userEvent.click(screen.getByRole("link", { name: "Finance" }));

        expect(onClick).toHaveBeenCalledTimes(1);
    });

    test("a tooltip shows when the pointer rests on the chip", async () => {
        renderWithProviders(<Chip tooltip="Finance and Operations">Finance</Chip>);

        await userEvent.hover(screen.getByText("Finance"));

        expect(await screen.findByRole("tooltip")).toHaveTextContent("Finance and Operations");
    });
});
