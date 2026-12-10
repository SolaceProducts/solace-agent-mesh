// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { hasNoRunAsChoice, withStoredAccount } from "./runAsChoices";

describe("hasNoRunAsChoice", () => {
    test("is true only when the list has loaded empty and nothing but whitespace is stored", () => {
        expect(hasNoRunAsChoice([], "", true)).toBe(true);
        expect(hasNoRunAsChoice([], "  ", true)).toBe(true);
        expect(hasNoRunAsChoice([], "helpdesk", true)).toBe(false);
        expect(hasNoRunAsChoice([], "", false)).toBe(false);
        expect(hasNoRunAsChoice([{ value: "default" }], "", true)).toBe(false);
    });
});

describe("withStoredAccount", () => {
    const listed = [{ value: "default", displayName: "Default" }];

    test.each([
        ["an empty value", ""],
        ["a whitespace-only value", "  "],
        ["a value that is not a string", 42 as unknown as string],
        ["a value already in the list", "default"],
    ])("leaves the list unchanged for %s", (_case, stored) => {
        expect(withStoredAccount(listed, stored)).toBe(listed);
    });

    test("adds a stored account the list does not offer", () => {
        expect(withStoredAccount(listed, "helpdesk")).toEqual([...listed, { value: "helpdesk" }]);
    });
});
