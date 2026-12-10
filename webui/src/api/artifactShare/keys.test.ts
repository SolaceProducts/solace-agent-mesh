// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { artifactShareKeys } from "@/api/artifactShare/keys";

describe("artifactShareKeys", () => {
    test("all is the base key", () => {
        expect(artifactShareKeys.all).toEqual(["artifactShares"]);
    });

    test("list keys nest under lists() so one invalidation covers every filter", () => {
        const filters = { sessionId: "sess-1", filename: "report.html" };
        expect(artifactShareKeys.lists()).toEqual(["artifactShares", "list"]);
        expect(artifactShareKeys.list(filters)).toEqual(["artifactShares", "list", { filters }]);
        expect(artifactShareKeys.list()).toEqual(["artifactShares", "list", { filters: undefined }]);
    });

    test("detail, content and users are scoped by share id", () => {
        expect(artifactShareKeys.details()).toEqual(["artifactShares", "detail"]);
        expect(artifactShareKeys.detail("abc")).toEqual(["artifactShares", "detail", "abc"]);
        expect(artifactShareKeys.content("abc", "3.7")).toEqual(["artifactShares", "content", "abc", "3.7"]);
        expect(artifactShareKeys.users("abc")).toEqual(["artifactShares", "users", "abc"]);
    });

    test("sharedWithMe is its own key under all", () => {
        expect(artifactShareKeys.sharedWithMe()).toEqual([...artifactShareKeys.all, "sharedWithMe"]);
    });
});
