// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { getGeneralAccessLabel, getOrganizationLabel, getShareFooterState } from "./generalAccess";

describe("getShareFooterState", () => {
    test.each([
        ["invited", 0, "private", "Only you can open this link", "Copy Link"],
        ["invited", 2, "invited", "Only people invited can open this link", "Copy Link"],
        ["organization", 0, "organization", "Anyone in your organization with the link can view", "Copy Link"],
        ["organization", 3, "organization", "Anyone in your organization with the link can view", "Copy Link"],
    ] as const)("%s with %i invitees is %s", (generalAccess, count, variant, status, copyLabel) => {
        expect(getShareFooterState(generalAccess, count)).toEqual({ variant, status, copyLabel });
    });
});

describe("organization label", () => {
    test("names the first allowed domain", () => {
        expect(getOrganizationLabel(["", "example.com"])).toBe("Anyone at example.com");
    });

    test("falls back to the organization wording without domains", () => {
        expect(getOrganizationLabel(null)).toBe("Anyone in your organization");
        expect(getGeneralAccessLabel("organization", [])).toBe("Anyone in your organization");
    });

    test("invited access ignores allowed domains", () => {
        expect(getGeneralAccessLabel("invited", ["example.com"])).toBe("Only people invited");
    });
});
