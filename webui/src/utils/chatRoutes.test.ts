// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { agentModeChatPaths, BUILDER_PATHS, FULL_MODE_CHAT_PATHS, isBuilderPath, isBuilderRoutableSession, isPinnedAgentSession, routedBuilderSessionId } from "./chatRoutes";

const SESSION_ID = "00000000-0000-4000-8000-000000000001";

describe("chat paths", () => {
    test("the full UI uses /chat and /chat/:id", () => {
        expect(FULL_MODE_CHAT_PATHS.newChat).toBe("/chat");
        expect(FULL_MODE_CHAT_PATHS.session(SESSION_ID)).toBe(`/chat/${SESSION_ID}`);
    });

    test("agent mode keeps the pinned agent on both the new-chat and the session path", () => {
        const paths = agentModeChatPaths("Sales Agent");

        expect(paths.newChat).toBe("/agent-mode/chat?agent=Sales%20Agent");
        expect(paths.session(SESSION_ID)).toBe(`/agent-mode/chat/${SESSION_ID}?agent=Sales%20Agent`);
    });

    test("agent mode encodes characters in the agent name that would break the query", () => {
        expect(agentModeChatPaths("a&b=c#d").newChat).toBe("/agent-mode/chat?agent=a%26b%3Dc%23d");
    });

    test("agent mode encodes the session id", () => {
        expect(agentModeChatPaths("Foo").session("../x")).toBe("/agent-mode/chat/..%2Fx?agent=Foo");
    });

    test("agent mode without a pinned agent drops the query", () => {
        const paths = agentModeChatPaths(null);

        expect(paths.newChat).toBe("/agent-mode/chat");
        expect(paths.session(SESSION_ID)).toBe(`/agent-mode/chat/${SESSION_ID}`);
    });
});

describe("isPinnedAgentSession", () => {
    test.each([
        ["the pinned agent's session", "Foo", "Foo", true],
        ["another agent's session", "Foo", "Bar", false],
        ["a session with no agent", "Foo", null, false],
        ["an agent that differs only by case", "Foo", "foo", false],
        ["any session when no agent is pinned", null, "Bar", true],
    ])("%s", (_label, pinned, agentId, expected) => {
        expect(isPinnedAgentSession({ agentId }, pinned)).toBe(expected);
    });
});

describe("Builder paths", () => {
    const ROUTES = { Builder: "/builder" };

    test("the Builder uses /builder and /builder/:id, encoding the id", () => {
        expect(BUILDER_PATHS.newChat).toBe("/builder");
        expect(BUILDER_PATHS.session(SESSION_ID)).toBe(`/builder/${SESSION_ID}`);
        expect(BUILDER_PATHS.session("../x")).toBe("/builder/..%2Fx");
    });

    test.each([
        ["/builder", true],
        [`/builder/${SESSION_ID}`, true],
        ["/builderish", false],
        ["/chat", false],
    ])("isBuilderPath(%s) is %s", (pathname, expected) => {
        expect(isBuilderPath(pathname)).toBe(expected);
    });

    test.each([
        ["/builder", null],
        ["/builder/", null],
        [`/builder/${SESSION_ID}`, SESSION_ID],
        [`/builder/${SESSION_ID}/extra`, null],
        [`/chat/${SESSION_ID}`, null],
    ])("routedBuilderSessionId(%s) is %s", (pathname, expected) => {
        expect(routedBuilderSessionId(pathname)).toBe(expected);
    });

    test("a Builder session is Builder-routable, but an ephemeral test session or a regular chat is not", () => {
        expect(isBuilderRoutableSession({ agentId: "Builder" }, ROUTES)).toBe(true);
        expect(isBuilderRoutableSession({ agentId: "__test__tide" }, ROUTES)).toBe(false);
        expect(isBuilderRoutableSession({ agentId: "Builder", isEphemeralTest: true }, ROUTES)).toBe(false);
        expect(isBuilderRoutableSession({ agentId: "OrchestratorAgent" }, ROUTES)).toBe(false);
        expect(isBuilderRoutableSession({ agentId: "Builder" }, undefined)).toBe(false);
    });
});
