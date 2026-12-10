// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { artifactChatPath } from "./artifactChatPath";

describe("artifactChatPath", () => {
    test("opens an ordinary chat session in chat", () => {
        expect(artifactChatPath({ agentId: "OrchestratorAgent" }, "s1")).toBe("/chat/s1");
        expect(artifactChatPath({ agentId: null }, "s1")).toBe("/chat/s1");
    });

    test("opens a Builder session in the Builder", () => {
        expect(artifactChatPath({ agentId: "Builder" }, "s1")).toBe("/builder/s1");
    });

    test("offers no chat for a test session or an unknown session", () => {
        expect(artifactChatPath({ agentId: "Builder", isEphemeralTest: true }, "s1")).toBeNull();
        expect(artifactChatPath(undefined, "s1")).toBeNull();
    });
});
