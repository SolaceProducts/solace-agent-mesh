// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { useStandaloneToasts } from "./useStandaloneToasts";

describe("useStandaloneToasts", () => {
    beforeEach(() => vi.useFakeTimers());
    afterEach(() => vi.useRealTimers());

    test("shows each message once and clears it after four seconds", () => {
        const { result } = renderHook(() => useStandaloneToasts());

        act(() => {
            result.current.notify("Snapshot updated", "success");
            result.current.notify("Snapshot updated", "success");
            result.current.notify("Couldn't stop sharing: locked", "warning");
        });

        expect(result.current.notifications.map(({ message, type }) => ({ message, type }))).toEqual([
            { message: "Snapshot updated", type: "success" },
            { message: "Couldn't stop sharing: locked", type: "warning" },
        ]);

        act(() => vi.advanceTimersByTime(4000));

        expect(result.current.notifications).toEqual([]);
    });

    test("a message without a type is shown as info", () => {
        const { result } = renderHook(() => useStandaloneToasts());

        act(() => result.current.notify("Link copied"));

        expect(result.current.notifications.map(n => n.type)).toEqual(["info"]);
    });
});
