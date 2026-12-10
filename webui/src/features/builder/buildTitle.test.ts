// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { buildTitle } from "./buildTitle";

describe("buildTitle", () => {
    test.each([
        { name: "what is being built names the build", sessionName: "Weather assistant", rootName: "weather-agent", want: "weather-agent" },
        { name: "an unnamed session is titled by what is being built", sessionName: "New Chat", rootName: "weather-agent", want: "weather-agent" },
        { name: "before anything is built, the session's name is used", sessionName: "Weather assistant", rootName: "New Build", want: "Weather assistant" },
        { name: "surrounding spaces are dropped from the session's name", sessionName: "  Weather assistant  ", rootName: null, want: "Weather assistant" },
        { name: "an unnamed session keeps the default", sessionName: "New Chat", rootName: "New Build", want: "New Build" },
        { name: "a blank session name keeps the default", sessionName: "   ", rootName: undefined, want: "New Build" },
        { name: "no session and nothing built", sessionName: undefined, rootName: undefined, want: "New Build" },
    ])("$name", ({ sessionName, rootName, want }) => {
        expect(buildTitle(sessionName, rootName)).toBe(want);
    });
});
