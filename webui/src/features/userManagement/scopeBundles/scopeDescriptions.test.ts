// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { SCOPE_CATALOG } from "@/testing/data/scopeCatalog";

import { describeScope, type ScopeContext, scopeInputError, scopeSuggestions } from "./scopeDescriptions";

const UNLISTED_AGENT = "019eb6a2-b940-781a-8def-91234b461f80";
const ctx: ScopeContext = { catalog: SCOPE_CATALOG, agents: [{ id: "a1", name: "HR Assistant" }], workflows: [] };

describe("describeScope", () => {
    test("matches a catalog entry whichever of _ and * the role spells the resource with", () => {
        const viewAnalytics = SCOPE_CATALOG.find(e => e.scope === "analytics:_:read")!;
        expect(describeScope("analytics:*:read", ctx)).toEqual({ name: viewAnalytics.name, description: viewAnalytics.description, sensitive: false, elevated: false, warning: undefined });
        expect(describeScope("analytics:_:read_content", ctx).sensitive).toBe(true);
    });

    test("warns about a scope whose feature is turned off, without calling it unrecognized", () => {
        const catalog = SCOPE_CATALOG.map(e => (e.scope.startsWith("analytics:") ? { ...e, featureEnabled: false } : e));
        const info = describeScope("analytics:_:read", { ...ctx, catalog });
        expect(info.name).toBe("View analytics");
        expect(info.warning).toMatch(/feature that is turned off/);
        expect(describeScope("analytics:*:*", { ...ctx, catalog }).warning).toMatch(/feature that is turned off/);
    });

    test("a broad grant lists what it covers and names the sensitive and elevated scopes among them", () => {
        const budgets = describeScope("budget:*:*", ctx);
        expect(budgets.description).toBe("Grants 5 scopes: Assign budgets, Create budgets, Delete budgets, View budgets, and Update budgets. Includes elevated scopes: Assign budgets, Delete budgets, and Update budgets.");
        expect(budgets).toMatchObject({ sensitive: false, elevated: true });
        expect(budgets.warning).toBeUndefined();

        const agents = describeScope("agent:*:*", ctx);
        expect(agents.description).toMatch(/ Includes sensitive scopes: View agent traces\.$/);
        expect(agents).toMatchObject({ sensitive: true, elevated: false });
    });

    test.each(["*", "*:*:*"])("the universal grant %s says it grants super administrator access instead of listing every scope", scope => {
        expect(describeScope(scope, ctx)).toEqual({ description: "Grants super administrator access: every scope, including all sensitive and elevated scopes.", sensitive: true, elevated: true });
        expect(scopeInputError(scope === "*" ? "*:*:*" : "*", [scope])).toMatch(/already has/);
        expect(describeScope(scope, { ...ctx, catalog: undefined }).sensitive).toBe(true);
        expect(describeScope("*:*:read", ctx).description).toMatch(/^Grants \d+ scopes: /);
    });

    test("a partial glob lists the scopes it covers, except those the platform checks strictly", () => {
        expect(describeScope("act*:*:read", ctx).description).not.toMatch(/activity/);
        expect(describeScope("ag*:*:read_feedback", ctx).description).not.toMatch(/feedback/);

        expect(describeScope("agent:a1:read_*", ctx)).toEqual({
            name: "Grants 2 scopes",
            description: "Grants: View feedback on the agent HR Assistant and View traces of the agent HR Assistant.",
            sensitive: true,
            elevated: false,
        });
        expect(describeScope("agent:a*:invoke", ctx)).toEqual({ name: "Grants 1 scope", description: "Grants 1 scope: Invoke agents.", sensitive: false, elevated: false });
        expect(describeScope("agent:a*:*", ctx).description).toBe("Grants 1 scope: Invoke agents.");
        expect(describeScope("agent:a*:read_trace", ctx).unknown).toBe(true);
    });

    test("names a known agent, and shows an id it does not know as it is, without a warning", () => {
        expect(describeScope("agent:a1:invoke", ctx)).toEqual({ name: "Invoke the agent HR Assistant", description: "Invoke the agent HR Assistant", sensitive: false, elevated: false });
        expect(describeScope(`agent:${UNLISTED_AGENT}:invoke`, ctx)).toMatchObject({ name: `Invoke the agent ${UNLISTED_AGENT}`, warning: undefined });
    });

    test("all access to one agent lists what it grants and is sensitive when any of it is", () => {
        expect(describeScope("agent:a1:*", ctx)).toEqual({
            name: "All access to the agent HR Assistant",
            description: "Grants: Invoke the agent HR Assistant, View feedback on the agent HR Assistant, and View traces of the agent HR Assistant.",
            sensitive: true,
            elevated: false,
        });
    });

    test.each([
        ["tool:*:read", "Read the tool catalog"],
        ["tool:*:*", "Run every tool that requires a tool scope, and read the tool catalog."],
        ["tool:*:invoke", "Run every tool whose scope uses invoke"],
        ["tool:claims_*:invoke", "Run the tools whose scope matches tool:claims_*:invoke"],
        ["tool:jira:invoke", "Run the tools that require this scope"],
    ])("describes the tool scope %s by what it grants", (scope, name) => {
        expect(describeScope(scope, ctx)).toEqual({ name, description: name, sensitive: false, elevated: false });
    });

    test("calls an unrecognized scope or agent verb unknown, but not a tool scope", () => {
        expect(describeScope("conector:*:read", ctx)).toMatchObject({ description: "", unknown: true });
        expect(describeScope("conector:*:read", ctx).warning).toBeUndefined();
        expect(describeScope("tool:jira:invoke", ctx).unknown).toBeUndefined();
        expect(describeScope("agent:a1:cheese", ctx)).toMatchObject({ description: "", unknown: true });
        expect(describeScope("agent:a1:read_trace", ctx)).toMatchObject({ description: "View traces of the agent HR Assistant", warning: undefined });
    });
});

describe("scopeInputError", () => {
    test.each([
        ["notify:send", /^Invalid format\. Enter a scope using the format: category:resource:verb$/],
        ["Notify:*:send", /^Invalid format\. Enter a scope using the format: category:resource:verb$/],
        ["analytics:*:read", /already has/],
        ["*", undefined],
        ["notify:*:send", undefined],
    ])("%s", (scope, expected) => {
        const error = scopeInputError(scope, ["analytics:_:read"]);
        if (expected) expect(error).toMatch(expected);
        else expect(error).toBeUndefined();
    });
});

describe("scopeSuggestions", () => {
    const scopes = (query: string, held: string[] = []) => scopeSuggestions(query, SCOPE_CATALOG, held).map(e => e.scope);

    test("matches the scope string whichever of _ and * is typed, leading with scopes that start with it", () => {
        expect(scopes("evaluation:*:r")).toEqual(["evaluation:_:read"]);
        expect(scopes("evaluation:_:r")).toEqual(["evaluation:_:read"]);
        const read = scopes(":read");
        expect(read.length).toBeGreaterThan(8);
        expect(read.every(scope => scope.includes(":read"))).toBe(true);
        expect(scopes("eval")[0]).toMatch(/^evaluation:/);
    });

    test("lists the addable scopes alphabetically, leaving out held scopes, feature-off scopes and names", () => {
        const all = scopes("  ", ["evaluation:*:read"]);
        expect(all).toEqual([...all].sort((a, b) => a.localeCompare(b)));
        expect(all).not.toContain("evaluation:_:read");
        expect(all).toContain("evaluation:_:create");
        expect(scopes("evaluation:*:read", ["evaluation:*:read"])).toEqual([]);
        const catalog = SCOPE_CATALOG.map(e => (e.scope.startsWith("analytics:") ? { ...e, featureEnabled: false } : e));
        expect(scopeSuggestions("analytics", catalog, [])).toEqual([]);
        expect(scopes("View evaluations")).toEqual([]);
    });
});
