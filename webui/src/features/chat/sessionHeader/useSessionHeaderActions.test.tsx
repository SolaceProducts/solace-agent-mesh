// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import type { Session } from "@/types";

import { useSessionHeaderActions } from "./useSessionHeaderActions";

vi.mock("../hooks/useSessionActions", () => ({
    useSessionActions: () => ({
        editingSessionId: "s1",
        editingSessionName: "Draft name",
        setEditingSessionName: vi.fn(),
        inputRef: { current: null },
        beginRename: vi.fn(),
        commitRename: vi.fn(),
        cancelRename: vi.fn(),
        renameWithAI: vi.fn(),
        regeneratingTitleForSession: "s1",
        move: vi.fn(),
        remove: vi.fn(),
        goToProject: vi.fn(),
        share: (session: Session) => globalThis.dispatchEvent(new CustomEvent("probe-share", { detail: session })),
    }),
}));

const session: Session = { id: "s1", name: "Quarterly report", createdAt: "", updatedAt: "" };

describe("useSessionHeaderActions", () => {
    test("without a session there is nothing to rename and no menu", () => {
        const { result } = renderHook(() => useSessionHeaderActions(null));

        expect(result.current.rename).toBeNull();
        expect(result.current.menu).toBeNull();
    });

    test("renames and labels the menu for the session being edited", () => {
        const { result } = renderHook(() => useSessionHeaderActions(session));

        expect(result.current.rename?.value).toBe("Draft name");
        expect(result.current.menu?.session).toBe(session);
        expect(result.current.menu?.isRegeneratingTitle).toBe(true);
    });

    test("is not renaming another session's title", () => {
        const { result } = renderHook(() => useSessionHeaderActions({ ...session, id: "s2" }));

        expect(result.current.rename).toBeNull();
        expect(result.current.menu?.isRegeneratingTitle).toBe(false);
    });

    test("share shares this session", () => {
        const shared = vi.fn();
        const listener = (e: Event) => shared((e as CustomEvent).detail);
        globalThis.addEventListener("probe-share", listener);
        const { result } = renderHook(() => useSessionHeaderActions(session));

        act(() => result.current.share());

        globalThis.removeEventListener("probe-share", listener);
        expect(shared).toHaveBeenCalledWith(session);
    });
});
