// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps } from "react";
import { describe, expect, test } from "vitest";

import { SharedChatStamp } from "@/features/share/SharedChatFooter";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

type StampSession = ComponentProps<typeof SharedChatStamp>["session"];

function makeSession(overrides: Partial<StampSession> = {}): StampSession {
    return {
        id: "share-1",
        title: "Q3 planning",
        ownerEmail: "jordan@example.com",
        createdAt: "2024-01-02T10:30:00.000Z",
        accessType: "authenticated",
        generalAccess: "invited",
        tasks: [],
        artifacts: [],
        isOwner: false,
        sessionId: null,
        ...overrides,
    };
}

describe("SharedChatStamp", () => {
    test.each([
        ["a viewer sees the sharer's email", makeSession(), "Shared by jordan@example.com"],
        ["the owner sees themselves as the sharer", makeSession({ isOwner: true, sessionId: "sess-1" }), "Shared by you"],
        ["an unknown sharer is named Unknown", makeSession({ ownerEmail: "" }), "Shared by Unknown"],
        ["a snapshot share still names the sharer", makeSession({ snapshotTime: "2024-01-02T10:30:00.000Z" }), "Shared by jordan@example.com"],
    ])("the user icon's tooltip says who shared the chat: %s", async (_name, session, want) => {
        renderWithProviders(<SharedChatStamp session={session} />);

        await userEvent.hover(screen.getByRole("img", { name: want }));

        expect(await screen.findByRole("tooltip")).toHaveTextContent(want);
    });

    test.each([
        ["Viewer", makeSession(), "You are a viewer of this chat"],
        ["Owner", makeSession({ isOwner: true, sessionId: "sess-1" }), "You own this chat"],
    ])("the %s label's tooltip explains the role", async (role, session, want) => {
        renderWithProviders(<SharedChatStamp session={session} />);

        await userEvent.hover(screen.getByText(role));

        expect(screen.getByText(role)).toHaveTextContent(`${role} (${want})`);

        expect(await screen.findByRole("tooltip")).toHaveTextContent(want);
    });

    test("keyboard focus reaches the icon, then the role label, and each opens its tooltip", async () => {
        renderWithProviders(<SharedChatStamp session={makeSession()} />);

        await userEvent.tab();
        expect(screen.getByRole("button", { name: "Shared by jordan@example.com" })).toHaveFocus();
        expect(await screen.findByRole("tooltip")).toHaveTextContent("Shared by jordan@example.com");

        await userEvent.tab();
        expect(screen.getByRole("button", { name: /^Viewer.*You are a viewer of this chat/ })).toHaveFocus();
        expect(await screen.findByRole("tooltip")).toHaveTextContent("You are a viewer of this chat");
    });
});
