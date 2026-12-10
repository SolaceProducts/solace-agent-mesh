// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import { Tag } from "lucide-react";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { EntityChip } from "./EntityChip";

describe("EntityChip", () => {
    test("without a destination it is a read-only chip that names its kind for screen readers", () => {
        renderWithProviders(<EntityChip icon={Tag} kind="Label" name="Urgent" />);

        expect(screen.getByText("Urgent").closest("[data-slot='chip']")).toHaveAttribute("data-variant", "readOnly");
        expect(screen.getByText("Label:")).toHaveClass("sr-only");
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("with a destination it is an action chip linking there", () => {
        renderWithProviders(<EntityChip icon={Tag} kind="Label" name="Urgent" to="/labels/l1" />);

        const link = screen.getByRole("link", { name: "Go to label Urgent" });
        expect(link).toHaveAttribute("href", "/labels/l1");
        expect(link).toHaveAttribute("data-variant", "action");
    });

    test("an unnamed entity reads as Unknown", () => {
        renderWithProviders(<EntityChip icon={Tag} kind="Label" name={null} to="/labels/l1" />);

        expect(screen.getByRole("link", { name: "Go to label Unknown" })).toBeInTheDocument();
    });
});
