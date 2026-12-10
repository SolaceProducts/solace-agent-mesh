// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, it } from "vitest";

import { volumeActionMessage, volumeFilesMessage, volumeLoadProblem } from "./volumeErrors";

const httpError = (status: number, message = "server said no") => Object.assign(new Error(message), { status });

describe("volumeLoadProblem", () => {
    it.each([
        [404, "not_set_up"],
        [403, "forbidden"],
        [500, "store_unavailable"],
        [503, "store_unavailable"],
        [400, "unknown"],
    ])("reads status %i as %s", (status, problem) => {
        expect(volumeLoadProblem(httpError(status))).toBe(problem);
    });

    it("reads an error without a status as unknown", () => {
        expect(volumeLoadProblem(new Error("network down"))).toBe("unknown");
    });
});

describe("volumeActionMessage", () => {
    it.each([
        [413, /quota/],
        [409, /using this volume/],
        [403, /permission/],
        [404, /no longer exists/],
        [503, /isn't responding/],
    ])("explains status %i in plain words", (status, message) => {
        expect(volumeActionMessage(httpError(status), "fallback")).toMatch(message);
    });

    it("passes the server message through for a bad request", () => {
        expect(volumeActionMessage(httpError(400, "name is required"), "fallback")).toBe("name is required");
    });

    it("uses the fallback for an error that is not an Error", () => {
        expect(volumeActionMessage("boom", "The volume could not be created.")).toBe("The volume could not be created.");
    });
});

describe("volumeFilesMessage", () => {
    it.each([
        [409, /needs a volume stored in the object store/],
        [413, /download limit/],
        [403, /permission/],
        [404, /no longer exists/],
        [502, /being upgraded/],
        [503, /being upgraded/],
    ])("explains status %i in plain words", (status, message) => {
        expect(volumeFilesMessage(httpError(status), "fallback")).toMatch(message);
    });

    it.each([
        [500, "The saved volume file is corrupt."],
        [500, "Unable to download the volume file."],
    ])("passes the server message through for a %i that is not an outage: %s", (status, message) => {
        expect(volumeFilesMessage(httpError(status, message), "fallback")).toBe(message);
    });

    it("passes the server message through for an invalid path", () => {
        expect(volumeFilesMessage(httpError(422, "path must be a valid volume-relative file path."), "fallback")).toBe("path must be a valid volume-relative file path.");
    });
});
