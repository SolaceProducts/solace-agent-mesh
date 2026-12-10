// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { NewSessionButton } from "./NewSessionButton";

describe("NewSessionButton", () => {
    test("shows the plus icon the navigation's New Chat uses and calls onClick", async () => {
        const onClick = vi.fn();
        render(<NewSessionButton tooltip="New Quick Build" onClick={onClick} />);

        const button = screen.getByRole("button", { name: "New Quick Build" });
        await userEvent.click(button);

        expect(button.querySelector("svg")).toHaveClass("lucide-plus");
        expect(onClick).toHaveBeenCalledTimes(1);
    });
});
