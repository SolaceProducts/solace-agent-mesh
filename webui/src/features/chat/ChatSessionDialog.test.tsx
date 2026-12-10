// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useLocation } from "react-router-dom";
import { describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ChatSessionDialog } from "./ChatSessionDialog";

function LocationProbe() {
    return <div data-testid="location-path">{useLocation().pathname}</div>;
}

describe("ChatSessionDialog", () => {
    test("New Chat pushes /chat and starts a new session", async () => {
        const handleNewSession = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(
            <>
                <ChatSessionDialog />
                <LocationProbe />
            </>,
            { initialPath: "/chat/s1", chatContextValues: { handleNewSession }, configContextValues: { persistenceEnabled: true } }
        );

        await userEvent.click(screen.getByTestId("startNewChat"));

        expect(handleNewSession).toHaveBeenCalledTimes(1);
        expect(screen.getByTestId("location-path")).toHaveTextContent(/^\/chat$/);
    });

    test("New Chat is a plus button", () => {
        renderWithProviders(<ChatSessionDialog />, { configContextValues: { persistenceEnabled: true } });

        const button = screen.getByRole("button", { name: "New Chat" });
        expect(button.querySelector("svg")).toHaveClass("lucide-plus");
    });
});
