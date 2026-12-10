// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

const { sessionDetail } = vi.hoisted(() => ({ sessionDetail: { data: undefined as Record<string, unknown> | undefined } }));

vi.mock("@/api/sessions", () => ({
    useSessionDetail: () => sessionDetail,
}));

import { useSessionSchedule } from "./useSessionSchedule";

describe("useSessionSchedule", () => {
    beforeEach(() => {
        sessionDetail.data = undefined;
    });

    test("a session a schedule created yields that schedule", () => {
        sessionDetail.data = { id: "s1", scheduledTaskId: "t1", scheduledTaskName: "Nightly" };

        const { result } = renderHook(() => useSessionSchedule("s1"));

        expect(result.current).toEqual({ schedule: { id: "t1", name: "Nightly" }, scheduledTaskId: "t1", scheduledTaskName: "Nightly" });
    });

    test("an unnamed schedule keeps its id with no name", () => {
        sessionDetail.data = { id: "s1", scheduledTaskId: "t1" };

        const { result } = renderHook(() => useSessionSchedule("s1"));

        expect(result.current.schedule).toEqual({ id: "t1", name: null });
    });

    test("a session without a schedule, or no session at all, yields none", () => {
        sessionDetail.data = { id: "s1" };
        expect(renderHook(() => useSessionSchedule("s1")).result.current).toEqual({ schedule: null, scheduledTaskId: null, scheduledTaskName: null });

        sessionDetail.data = undefined;
        expect(renderHook(() => useSessionSchedule(undefined)).result.current.schedule).toBeNull();
    });
});
