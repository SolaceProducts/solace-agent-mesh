// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { createRef } from "react";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { agentUIMode } from "@/providers/contexts";

import { Button } from "@/ui/button";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { SessionHeader, type SessionTitleRename } from "./SessionHeader";

const schedulerOn = { featureFlags: { scheduler: true }, configContextValues: { schedulerEnabled: true } };

const session = { id: "s1", name: "Quarterly report", createdAt: "", updatedAt: "" };

function renameState(): SessionTitleRename {
    return { value: "Quarterly report", inputRef: createRef<HTMLInputElement>(), onChange: vi.fn(), onCommit: vi.fn(), onCancel: vi.fn() };
}

describe("SessionHeader", () => {
    test("shows the title, the project tag and extra badges", () => {
        renderWithProviders(<SessionHeader title="Quarterly report" project={{ id: "p1", name: "Finance" }} badges={<span>EXPERIMENTAL</span>} />);

        expect(screen.getByRole("button", { name: "Quarterly report" })).toBeInTheDocument();
        expect(screen.getByRole("link", { name: "Go to project Finance" })).toHaveAttribute("href", "/projects/p1");
        expect(screen.getByText("EXPERIMENTAL")).toBeInTheDocument();
    });

    test("renders the title as a heading only when asked", () => {
        const { unmount } = renderWithProviders(<SessionHeader title="Quarterly report" />);
        expect(screen.queryByRole("heading")).not.toBeInTheDocument();
        unmount();

        renderWithProviders(<SessionHeader title="Quarterly report" titleAsHeading />);
        expect(screen.getByRole("heading", { level: 1, name: "Quarterly report" })).toBeInTheDocument();
    });

    test("a session a schedule created shows a chip that opens the schedule", () => {
        renderWithProviders(<SessionHeader title="Nightly report" schedule={{ id: "t1", name: "Nightly" }} />, schedulerOn);

        expect(screen.getByRole("link", { name: "Go to schedule Nightly" })).toHaveAttribute("href", "/scheduled-tasks?taskId=t1");
    });

    test("in agent mode the project and schedule chips are read-only", () => {
        renderWithProviders(<SessionHeader title="Nightly report" project={{ id: "p1", name: "Finance" }} schedule={{ id: "t1", name: "Nightly" }} />, { ...schedulerOn, uiModeContextValues: agentUIMode("weather-agent") });

        expect(screen.getByText("Finance")).toBeInTheDocument();
        expect(screen.getByText("Nightly")).toBeInTheDocument();
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("while the scheduler is turned off the schedule chip is read-only", () => {
        renderWithProviders(<SessionHeader title="Nightly report" schedule={{ id: "t1", name: "Nightly" }} />);

        expect(screen.getByText("Nightly")).toBeInTheDocument();
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("a project without an id shows a read-only project tag", () => {
        renderWithProviders(<SessionHeader title="Quarterly report" project={{ name: "Finance" }} />);

        expect(screen.getByText("Finance")).toBeInTheDocument();
        expect(screen.queryByRole("link")).not.toBeInTheDocument();
    });

    test("offers the session menu after the other buttons only when given one", () => {
        const { unmount } = renderWithProviders(<SessionHeader title="Quarterly report" buttons={[<Button key="extra">Extra</Button>]} />);
        expect(screen.queryByRole("button", { name: "Session actions" })).not.toBeInTheDocument();
        unmount();

        renderWithProviders(<SessionHeader title="Quarterly report" buttons={[<Button key="extra">Extra</Button>]} menu={{ session, onRename: vi.fn(), onRenameWithAI: vi.fn(), onMove: vi.fn(), onDelete: vi.fn() }} />);
        const names = screen.getAllByRole("button").map(b => b.getAttribute("aria-label") ?? b.textContent);
        expect(names.slice(-2)).toEqual(["Extra", "Session actions"]);
    });

    test.each([
        { key: "{Enter}", called: "onCommit" as const },
        { key: "{Escape}", called: "onCancel" as const },
    ])("while renaming, $key calls $called", async ({ key, called }) => {
        const rename = renameState();
        renderWithProviders(<SessionHeader title="Quarterly report" rename={rename} />);

        await userEvent.type(screen.getByRole("textbox", { name: "Session name" }), key);

        expect(rename[called]).toHaveBeenCalled();
    });

    test("while renaming, typing reports the new value", async () => {
        const rename = renameState();
        renderWithProviders(<SessionHeader title="Quarterly report" rename={rename} />);

        await userEvent.type(screen.getByRole("textbox", { name: "Session name" }), "!");

        expect(rename.onChange).toHaveBeenCalledWith("Quarterly report!");
    });
});
