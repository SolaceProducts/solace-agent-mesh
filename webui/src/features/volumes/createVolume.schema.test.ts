// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, it } from "vitest";

import { createVolumeRequest, createVolumeSchema } from "./createVolume.schema";

const base = { name: "reports", description: "", source: "link" as const };

describe("createVolumeSchema", () => {
    it.each(["/Users/me/reports", "C:\\reports", "D:/reports", "\\\\server\\share"])("accepts the full path %s", folderPath => {
        expect(createVolumeSchema.safeParse({ ...base, folderPath }).success).toBe(true);
    });

    it.each([
        { folderPath: "", message: "Enter the full path of the folder." },
        { folderPath: "reports", message: "Enter a full path that starts at the top of the drive, such as /Users/me/reports." },
        { folderPath: "./reports", message: "Enter a full path that starts at the top of the drive, such as /Users/me/reports." },
    ])("refuses the folder path '$folderPath'", ({ folderPath, message }) => {
        const result = createVolumeSchema.safeParse({ ...base, folderPath });
        expect(result.error?.issues.map(issue => ({ path: issue.path, message: issue.message }))).toEqual([{ path: ["folderPath"], message }]);
    });

    it("ignores the folder path of an empty volume", () => {
        expect(createVolumeSchema.safeParse({ ...base, source: "empty", folderPath: "relative" }).success).toBe(true);
    });
});

describe("createVolumeRequest", () => {
    it.each([
        { source: "empty" as const, want: { name: "reports", description: "notes" } },
        { source: "copy" as const, want: { name: "reports", description: "notes", copyFromPath: "/srv/reports" } },
        { source: "link" as const, want: { name: "reports", description: "notes", linkedPath: "/srv/reports" } },
    ])("sends only the path field of a $source volume", ({ source, want }) => {
        expect(createVolumeRequest({ name: "reports", description: "notes", source, folderPath: "/srv/reports" })).toStrictEqual(want);
    });
});
