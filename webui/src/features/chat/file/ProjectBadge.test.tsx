// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Route, Routes } from "react-router-dom";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ProjectBadge } from "./ProjectBadge";

describe("ProjectBadge", () => {
    test("without a project id it is a read-only chip with the project name", () => {
        renderWithProviders(<ProjectBadge text="Finance" />);

        expect(screen.getByText("Finance").closest("[data-slot='chip']")).toHaveAttribute("data-variant", "readOnly");
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("a project without a name reads Unknown", () => {
        renderWithProviders(<ProjectBadge />);

        expect(screen.getByText("Unknown")).toBeInTheDocument();
    });

    test("with a project id it is an action chip that opens the project", async () => {
        renderWithProviders(
            <Routes>
                <Route path="/" element={<ProjectBadge text="Finance" projectId="p1" />} />
                <Route path="/projects/:projectId" element={<p>Project page</p>} />
            </Routes>
        );

        const link = screen.getByRole("link", { name: "Go to project Finance" });
        expect(link).toHaveAttribute("href", "/projects/p1");
        expect(link).toHaveAttribute("data-variant", "action");

        await userEvent.click(link);

        expect(await screen.findByText("Project page")).toBeInTheDocument();
    });

    test("an action chip's tooltip names the project clicking opens", async () => {
        renderWithProviders(<ProjectBadge text="Finance and Operations" projectId="p1" />);

        await userEvent.hover(screen.getByRole("link", { name: "Go to project Finance and Operations" }));

        expect(await screen.findByRole("tooltip")).toHaveTextContent("Go to Project: Finance and Operations");
    });

    test("hovering anywhere on a read-only chip says it is a project", async () => {
        renderWithProviders(<ProjectBadge text="Finance" />);

        await userEvent.hover(screen.getByText("Finance").closest("[data-slot='chip']")!);

        expect(await screen.findByRole("tooltip")).toHaveTextContent("Project: Finance");
    });
});
