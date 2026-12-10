// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import { StoryProvider } from "@/testing/providers/StoryProvider";

import { useVisibleRecentEntries } from "./useVisibleRecentEntries";

const queries = vi.hoisted(() => ({
    sessionsError: false,
    sharedError: false,
    sharingEnabled: true,
    refetchSessions: vi.fn(async () => undefined),
    refetchShared: vi.fn(async () => undefined),
}));

vi.mock("@/api/sessions", () => ({
    useRecentSessions: () => ({ data: [], isLoading: false, isFetching: false, isError: queries.sessionsError, refetch: queries.refetchSessions }),
}));

vi.mock("@/api/share", () => ({
    useSharedWithMe: () => ({ data: [], isLoading: false, isFetching: false, isError: queries.sharedError, refetch: queries.refetchShared }),
}));

vi.mock("@/hooks", async () => {
    const actual = await vi.importActual<typeof import("@/hooks")>("@/hooks");
    return { ...actual, useBuilderEnabled: () => true, useIsChatSharingEnabled: () => queries.sharingEnabled };
});

const wrapper = ({ children }: { children: React.ReactNode }) => <StoryProvider>{children}</StoryProvider>;

function setUp({ sessionsError = false, sharedError = false, sharingEnabled = true } = {}) {
    queries.sessionsError = sessionsError;
    queries.sharedError = sharedError;
    queries.sharingEnabled = sharingEnabled;
    queries.refetchSessions.mockClear();
    queries.refetchShared.mockClear();
    return renderHook(() => useVisibleRecentEntries(16), { wrapper }).result;
}

describe("useVisibleRecentEntries", () => {
    test("reports an error when the shared chats fail to load", () => {
        expect(setUp({ sharedError: true }).current.isError).toBe(true);
    });

    test("ignores a shared chats error while sharing is off", () => {
        expect(setUp({ sharedError: true, sharingEnabled: false }).current.isError).toBe(false);
    });

    test("retrying reloads both the sessions and the shared chats", async () => {
        const result = setUp({ sessionsError: true });

        await act(() => result.current.refetch());

        expect(queries.refetchSessions).toHaveBeenCalledTimes(1);
        expect(queries.refetchShared).toHaveBeenCalledTimes(1);
    });

    test("retrying reloads only the sessions while sharing is off", async () => {
        const result = setUp({ sessionsError: true, sharingEnabled: false });

        await act(() => result.current.refetch());

        expect(queries.refetchSessions).toHaveBeenCalledTimes(1);
        expect(queries.refetchShared).not.toHaveBeenCalled();
    });
});
