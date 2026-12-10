// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

describe("useSystemUserOptions", () => {
    let useSystemUserOptions: typeof import("@/features/entrypoints/hooks/useSystemUserOptions").useSystemUserOptions;
    let mockSystemUsers: { name: string; sub?: string; displayName?: string; isDefault?: boolean }[] | undefined | null;
    let mockIsError: boolean;
    let mockIsSuccess: boolean;
    const useRunAsAccounts = vi.fn();

    beforeEach(async () => {
        vi.resetModules();
        mockSystemUsers = [];
        mockIsError = false;
        mockIsSuccess = true;
        useRunAsAccounts.mockReset();
        useRunAsAccounts.mockImplementation(() => ({ data: mockSystemUsers, isError: mockIsError, isSuccess: mockIsSuccess }));
        vi.doMock("@/api/rbac", () => ({ useRunAsAccounts }));
        const mod = await import("@/features/entrypoints/hooks/useSystemUserOptions");
        useSystemUserOptions = mod.useSystemUserOptions;
    });

    test("returns no accounts while loading (undefined data)", () => {
        mockSystemUsers = undefined;
        const { result } = renderHook(() => useSystemUserOptions());
        expect(result.current.accounts).toEqual([]);
        expect(result.current.isError).toBe(false);
    });

    test("does not crash on a null data payload", () => {
        mockSystemUsers = null;
        const { result } = renderHook(() => useSystemUserOptions());
        expect(result.current.accounts).toEqual([]);
    });

    test("lists accounts by their stored name with the display name alongside, the default first and the rest alphabetically by stored name", () => {
        mockSystemUsers = [
            { name: "zeta", displayName: "Aardvark" },
            { name: "alpha", displayName: "Zulu" },
            { name: "default", displayName: "Primary", isDefault: true },
        ];
        const { result } = renderHook(() => useSystemUserOptions());
        expect(result.current.accounts).toEqual([
            { value: "default", displayName: "Primary" },
            { value: "alpha", displayName: "Zulu" },
            { value: "zeta", displayName: "Aardvark" },
        ]);
    });

    test("names the default account only when the listed accounts include it", () => {
        mockSystemUsers = [{ name: "alpha", displayName: "Alpha" }];
        const { result, rerender } = renderHook(() => useSystemUserOptions());
        expect(result.current.defaultAccountName).toBeNull();
        mockSystemUsers = [{ name: "default", displayName: "Default", isDefault: true }];
        rerender();
        expect(result.current.defaultAccountName).toBe("default");
    });

    test("reports the list as loaded only once the query has succeeded", () => {
        mockIsSuccess = false;
        const { result, rerender } = renderHook(() => useSystemUserOptions());
        expect(result.current.isLoaded).toBe(false);
        mockIsSuccess = true;
        rerender();
        expect(result.current.isLoaded).toBe(true);
    });

    test("passes enabled through to the query so a form with no Run As field never fetches the list", () => {
        renderHook(() => useSystemUserOptions({ enabled: false }));
        expect(useRunAsAccounts).toHaveBeenCalledWith({ enabled: false });
    });

    test("surfaces the fetch-error flag (an empty list is then 'error', not 'none')", () => {
        mockSystemUsers = [];
        mockIsError = true;
        const { result } = renderHook(() => useSystemUserOptions());
        expect(result.current.accounts).toEqual([]);
        expect(result.current.isError).toBe(true);
    });

    test("the account list stays referentially stable across re-renders", () => {
        mockSystemUsers = [{ name: "default", displayName: "Default", isDefault: true }];
        const { result, rerender } = renderHook(() => useSystemUserOptions());
        const first = result.current.accounts;
        rerender();
        expect(result.current.accounts).toBe(first);
    });
});
