// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useRef, useState } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import type { Session } from "@/types";

vi.mock("@/providers/contexts", () => ({
    useUIModeContext: () => ({ allowedSessionActions: ["goToProject", "goToSchedule", "rename", "renameWithAI", "move", "share", "delete"] }),
}));

import { SessionActionMenu } from "./SessionActionMenu";

const session = { id: "s-1", name: "Chat", createdAt: "", updatedAt: "", project: { id: "p-1", name: "Proj" } } as Session;

function renderMenu(overrides: Partial<Record<string, (s: Session) => void>> = {}) {
    const handlers = {
        onRename: vi.fn(),
        onRenameWithAI: vi.fn(),
        onMove: vi.fn(),
        onDelete: vi.fn(),
        onGoToProject: vi.fn(),
        onShare: vi.fn(),
        ...overrides,
    };
    render(<SessionActionMenu session={session} {...handlers} />);
    return handlers;
}

function RenameHarness({ hideMenuWhileEditing }: Readonly<{ hideMenuWhileEditing: boolean }>) {
    const [editing, setEditing] = useState(false);
    const inputRef = useRef<HTMLInputElement>(null);
    useEffect(() => {
        if (editing) {
            inputRef.current?.focus();
            inputRef.current?.select();
        }
    }, [editing]);
    return (
        <div>
            {editing && <input ref={inputRef} aria-label="Session name" defaultValue="Quarterly report" onBlur={() => setEditing(false)} />}
            {!(editing && hideMenuWhileEditing) && <SessionActionMenu session={session} onRename={() => setEditing(true)} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} />}
        </div>
    );
}

describe("SessionActionMenu", () => {
    test.each([
        { where: "the header, where the menu stays", hideMenuWhileEditing: false, withKeyboard: false },
        { where: "the header, where the menu stays", hideMenuWhileEditing: false, withKeyboard: true },
        { where: "the side panel, where the row's menu goes away", hideMenuWhileEditing: true, withKeyboard: false },
        { where: "the side panel, where the row's menu goes away", hideMenuWhileEditing: true, withKeyboard: true },
    ])("choosing Rename in $where (keyboard: $withKeyboard) leaves the whole title selected in the focused input", async ({ hideMenuWhileEditing, withKeyboard }) => {
        render(<RenameHarness hideMenuWhileEditing={hideMenuWhileEditing} />);

        if (withKeyboard) {
            screen.getByRole("button", { name: "Session actions" }).focus();
            await userEvent.keyboard("{Enter}");
            await waitFor(() => expect(screen.getByRole("menuitem", { name: /^rename$/i })).toHaveFocus());
            await userEvent.keyboard("{Enter}");
        } else {
            await userEvent.click(screen.getByRole("button", { name: "Session actions" }));
            await userEvent.click(await screen.findByRole("menuitem", { name: /^rename$/i }));
        }

        const input = await screen.findByRole<HTMLInputElement>("textbox", { name: "Session name" });
        await waitFor(() => expect(screen.queryByRole("menu")).not.toBeInTheDocument());
        await new Promise(resolve => setTimeout(resolve, 20));
        expect(input).toHaveFocus();
        expect([input.selectionStart, input.selectionEnd]).toEqual([0, "Quarterly report".length]);
    });

    test("clicking the trigger opens the menu with the allowed items and stops row propagation", async () => {
        const rowClick = vi.fn();
        const handlers = {
            onRename: vi.fn(),
            onRenameWithAI: vi.fn(),
            onMove: vi.fn(),
            onDelete: vi.fn(),
            onGoToProject: vi.fn(),
            onShare: vi.fn(),
        };
        render(
            <div onClick={rowClick}>
                <SessionActionMenu session={session} {...handlers} />
            </div>
        );
        await userEvent.click(screen.getByRole("button"));
        expect(rowClick).not.toHaveBeenCalled();
        expect(await screen.findByRole("menuitem", { name: /rename with ai/i })).toBeInTheDocument();
        for (const name of [/go to project/i, /^rename$/i, /move to project/i, /^share$/i, /^delete$/i]) {
            expect(screen.getByRole("menuitem", { name })).toBeInTheDocument();
        }
    });

    test("Go to Project opens the session's project without the click reaching the row", async () => {
        const onRowClick = vi.fn();
        const onGoToProject = vi.fn();
        render(
            <div onClick={onRowClick}>
                <SessionActionMenu session={session} onRename={vi.fn()} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} onGoToProject={onGoToProject} />
            </div>
        );
        await userEvent.click(screen.getByRole("button", { name: "Session actions" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Go to Project" }));

        expect(onGoToProject).toHaveBeenCalledWith(session);
        expect(onRowClick).not.toHaveBeenCalled();
    });

    test("without a project or a schedule there are no Go to items and no separator above Rename", async () => {
        const plain = { ...session, project: null } as Session;
        render(<SessionActionMenu session={plain} onRename={vi.fn()} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} onGoToProject={vi.fn()} onGoToSchedule={vi.fn()} />);
        await userEvent.click(screen.getByRole("button", { name: "Session actions" }));

        const menu = await screen.findByRole("menu");
        expect(screen.queryByRole("menuitem", { name: /go to/i })).not.toBeInTheDocument();
        expect(menu.firstElementChild).toHaveAccessibleName(/^rename$/i);
    });

    test("offers Go to Schedule only for a session a schedule created", async () => {
        const onGoToSchedule = vi.fn();
        const scheduled = { ...session, source: "scheduler", scheduledTaskId: "t-1", scheduledTaskName: "Nightly" } as Session;
        const { unmount } = render(<SessionActionMenu session={session} onRename={vi.fn()} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} onGoToSchedule={onGoToSchedule} />);
        await userEvent.click(screen.getByRole("button", { name: "Session actions" }));
        expect(screen.queryByRole("menuitem", { name: "Go to Schedule" })).not.toBeInTheDocument();
        unmount();

        render(<SessionActionMenu session={scheduled} onRename={vi.fn()} onRenameWithAI={vi.fn()} onMove={vi.fn()} onDelete={vi.fn()} onGoToSchedule={onGoToSchedule} />);
        await userEvent.click(screen.getByRole("button", { name: "Session actions" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Go to Schedule" }));

        expect(onGoToSchedule).toHaveBeenCalledWith(scheduled);
    });

    test("selecting an item invokes its handler with the session", async () => {
        const handlers = renderMenu();
        await userEvent.click(screen.getByRole("button"));
        await userEvent.click(await screen.findByRole("menuitem", { name: /^delete$/i }));
        expect(handlers.onDelete).toHaveBeenCalledWith(session);
    });

    test("Enter/Space on the trigger does not bubble to a clickable row", () => {
        const rowKeyDown = vi.fn();
        const handlers = {
            onRename: vi.fn(),
            onRenameWithAI: vi.fn(),
            onMove: vi.fn(),
            onDelete: vi.fn(),
            onGoToProject: vi.fn(),
            onShare: vi.fn(),
        };
        render(
            <div onKeyDown={rowKeyDown}>
                <SessionActionMenu session={session} {...handlers} />
            </div>
        );
        const trigger = screen.getByRole("button");
        fireEvent.keyDown(trigger, { key: "Enter" });
        fireEvent.keyDown(trigger, { key: " " });
        expect(rowKeyDown).not.toHaveBeenCalled();
        fireEvent.keyDown(trigger, { key: "a" });
        expect(rowKeyDown).toHaveBeenCalledTimes(1);
    });
});
