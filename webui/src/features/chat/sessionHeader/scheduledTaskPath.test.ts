// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { scheduledTaskPath } from "./scheduledTaskPath";

describe("scheduledTaskPath", () => {
    test("builds the schedules page path with the task id encoded", () => {
        expect(scheduledTaskPath("t 1")).toBe("/scheduled-tasks?taskId=t%201");
    });
});
