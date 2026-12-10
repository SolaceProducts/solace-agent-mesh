// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { ShareButton } from "./ShareButton";

describe("ShareButton", () => {
    test.each([
        [undefined, "Share this chat"],
        [null, "Share this chat"],
        ["private", "Only you can see this chat. Share it"],
        ["organization", "Anyone in your organization can view. Manage sharing"],
        ["invited", "Shared with specific people. Manage sharing"],
    ] as const)("scope %s keeps the Share label and share icon, with hint %s", (shareScope, hint) => {
        render(<ShareButton sessionId="session-1" sessionTitle="Quarterly report" shareScope={shareScope} />);

        const button = screen.getByRole("button", { name: "Share" });
        expect(button).toHaveAttribute("title", hint);
        expect(button.querySelector("svg")).toHaveClass("lucide-share-2");
    });

    test("opens sharing when clicked", async () => {
        const onClick = vi.fn();
        render(<ShareButton sessionId="session-1" sessionTitle="Quarterly report" shareScope="invited" onClick={onClick} />);

        await userEvent.click(screen.getByRole("button", { name: "Share" }));

        expect(onClick).toHaveBeenCalledTimes(1);
    });
});
