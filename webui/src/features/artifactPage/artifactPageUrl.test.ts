// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { afterEach, describe, expect, test, vi } from "vitest";

import { artifactPageHref, artifactPagePath, openArtifactPage } from "./artifactPageUrl";

afterEach(() => {
    vi.unstubAllGlobals();
});

describe("artifactPageUrl", () => {
    test("encodes the session and a user-scoped filename into the hash route", () => {
        expect(artifactPagePath("sess 1", "user:inventory.json")).toBe("/artifact/sess%201/user%3Ainventory.json");
    });

    test("builds an absolute link on the current page", () => {
        expect(artifactPageHref("s1", "report.html")).toBe(`${window.location.origin}${window.location.pathname}#/artifact/s1/report.html`);
    });

    test("opens the page in a new tab without an opener", () => {
        const open = vi.fn(() => null);
        vi.stubGlobal("open", open);

        openArtifactPage("s1", "report.html");

        expect(open).toHaveBeenCalledWith(expect.stringContaining("#/artifact/s1/report.html"), "_blank", "noopener,noreferrer");
    });
});
