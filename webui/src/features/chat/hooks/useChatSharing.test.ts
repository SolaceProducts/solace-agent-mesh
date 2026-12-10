// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

const useShareLink = vi.fn();
const useShareUsers = vi.fn();
const useSessionShareScope = vi.fn();

describe("useChatSharing", () => {
    let useChatSharing: typeof import("./useChatSharing").useChatSharing;

    beforeEach(async () => {
        vi.resetModules();
        useShareLink.mockReset();
        useShareUsers.mockReset();
        useSessionShareScope.mockReset();
        vi.doMock("@/api/share", () => ({ useShareLink, useShareUsers, useSessionShareScope }));
        ({ useChatSharing } = await import("./useChatSharing"));
    });

    test("reads the owner's link, people and scope for a chat you own", () => {
        const users = [{ userEmail: "viewer@example.com" }];
        useShareLink.mockReturnValue({ data: { id: "share-1" } });
        useShareUsers.mockReturnValue({ data: { users } });
        useSessionShareScope.mockReturnValue({ data: "invited" });

        const { result } = renderHook(() => useChatSharing("session-1", false));

        expect(useShareLink).toHaveBeenCalledWith("session-1");
        expect(useShareUsers).toHaveBeenCalledWith("share-1");
        expect(useSessionShareScope).toHaveBeenCalledWith("session-1");
        expect(result.current).toEqual({ shareUsers: users, shareScope: "invited" });
    });

    test("reads no sharing for a collaborative chat someone else owns", () => {
        useShareLink.mockReturnValue({ data: undefined });
        useShareUsers.mockReturnValue({ data: undefined });
        useSessionShareScope.mockReturnValue({ data: null });

        const { result } = renderHook(() => useChatSharing("session-1", true));

        expect(useShareLink).toHaveBeenCalledWith("");
        expect(useShareUsers).toHaveBeenCalledWith(undefined);
        expect(useSessionShareScope).toHaveBeenCalledWith("");
        expect(result.current).toEqual({ shareUsers: [], shareScope: null });
    });
});
