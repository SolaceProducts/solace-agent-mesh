// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { AUTH_TYPES, createAuthValidationSchema, VALIDATION_LIMITS } from "./AuthenticationFields";

const JWT_LENGTH = 2000;
const LONGEST_ACCEPTED_LENGTH = 8192;

const CREDENTIALS = [
    { label: "bearer token", authType: AUTH_TYPES.BEARER, field: "authBearerToken", tooLongMessage: "Bearer token too long" },
    { label: "API key", authType: AUTH_TYPES.APIKEY, field: "authApikeyValue", tooLongMessage: "API Key too long" },
];

const issuesFor = (authType: string, field: string, isEditMode: boolean, value: string): string[] => {
    const schema = createAuthValidationSchema(authType, "auth", isEditMode)[field];
    const result = schema.safeParse(value);
    return result.success ? [] : result.error.issues.map((issue: { message: string }) => issue.message);
};

describe("maximum credential length", () => {
    test("is 8192 characters", () => {
        expect(VALIDATION_LIMITS.TOKEN_MAX).toBe(LONGEST_ACCEPTED_LENGTH);
    });
});

describe.each(CREDENTIALS)("$label length limit", ({ authType, field, tooLongMessage }) => {
    test.each([false, true])("accepts a token as long as an identity-provider JWT (edit mode: %s)", isEditMode => {
        expect(issuesFor(authType, field, isEditMode, "a".repeat(JWT_LENGTH))).toEqual([]);
    });

    test.each([false, true])("accepts a token of exactly the maximum length (edit mode: %s)", isEditMode => {
        expect(issuesFor(authType, field, isEditMode, "a".repeat(LONGEST_ACCEPTED_LENGTH))).toEqual([]);
    });

    test("refuses a token one character over the maximum on create", () => {
        expect(issuesFor(authType, field, false, "a".repeat(LONGEST_ACCEPTED_LENGTH + 1))).toContain(tooLongMessage);
    });

    test("refuses a token one character over the maximum on edit, naming the range", () => {
        const [message] = issuesFor(authType, field, true, "a".repeat(LONGEST_ACCEPTED_LENGTH + 1));
        expect(message).toContain("8-8192 characters");
    });
});
