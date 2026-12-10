// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { formatFullSnapshotTime, formatSnapshotTime } from "./snapshotTime";

describe("formatSnapshotTime", () => {
    const now = new Date(2026, 11, 3, 12, 0);

    test.each([
        ["leaves out the year in the current year", new Date(2026, 11, 3, 21, 5).toISOString(), /^Dec 3, 9:05\s?PM$/],
        ["shows the year for an earlier year", new Date(2025, 0, 9, 8, 0).toISOString(), /^Jan 9, 2025, 8:00\s?AM$/],
        ["returns text that is not a date unchanged", "not-a-date", /^not-a-date$/],
    ])("%s", (_name, iso, want) => {
        expect(formatSnapshotTime(iso, now)).toMatch(want);
    });
});

describe("formatFullSnapshotTime", () => {
    test.each([
        ["names the weekday, the full date and the time", new Date(2026, 11, 7, 19, 47).toISOString(), /^Monday, December 7, 2026 at 7:47\s?PM$/],
        ["returns text that is not a date unchanged", "not-a-date", /^not-a-date$/],
    ])("%s", (_name, iso, want) => {
        expect(formatFullSnapshotTime(iso)).toMatch(want);
    });
});
