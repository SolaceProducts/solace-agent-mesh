// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, it } from "vitest";

import { fileName, folderTrail, listFolder } from "./volumeFileTree";

const file = (path: string, sizeBytes = 10) => ({ path, sizeBytes, updatedAt: null });

const files = [file("reports/2026/q1.pdf", 100), file("reports/2026/q2.pdf", 200), file("reports/summary.md", 5), file("notes.txt", 7), file("a.txt", 1)];

describe("listFolder", () => {
    it("shows top-level files and folders with each folder's file count and size", () => {
        const listing = listFolder(files, "");

        expect(listing.folders).toEqual([{ name: "reports", path: "reports", fileCount: 3, sizeBytes: 305 }]);
        expect(listing.files.map(f => f.name)).toEqual(["a.txt", "notes.txt"]);
    });

    it("shows only what is directly inside a nested folder", () => {
        const listing = listFolder(files, "reports");

        expect(listing.folders).toEqual([{ name: "2026", path: "reports/2026", fileCount: 2, sizeBytes: 300 }]);
        expect(listing.files.map(f => f.file.path)).toEqual(["reports/summary.md"]);
    });

    it("does not treat a folder whose name only starts the same as the open folder as inside it", () => {
        const listing = listFolder([file("reports-old/x.txt"), file("reports/y.txt")], "reports");

        expect(listing.files.map(f => f.file.path)).toEqual(["reports/y.txt"]);
    });

    it("is empty for a folder with no files", () => {
        expect(listFolder(files, "missing")).toEqual({ folders: [], files: [] });
    });
});

describe("folderTrail", () => {
    it("has no segments at the top of the volume", () => {
        expect(folderTrail("")).toEqual([]);
    });

    it("lists each parent folder with its full path", () => {
        expect(folderTrail("reports/2026")).toEqual([
            { name: "reports", path: "reports" },
            { name: "2026", path: "reports/2026" },
        ]);
    });
});

describe("fileName", () => {
    it.each([
        ["reports/2026/q1.pdf", "q1.pdf"],
        ["notes.txt", "notes.txt"],
    ])("names %s as %s", (path, name) => {
        expect(fileName(path)).toBe(name);
    });
});
