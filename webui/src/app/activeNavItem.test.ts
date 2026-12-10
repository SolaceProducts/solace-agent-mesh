// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import type { NavItemContribution } from "@/types/nav";

import { activeNavItemId } from "./activeNavItem";

const contributions: readonly NavItemContribution[] = [{ parentId: "evaluations", item: { id: "contributed", label: "Contributed", route: "/evaluations/contributed", routeMatch: "/evaluations/contributed" } }];

describe("activeNavItemId", () => {
    test.each([
        ["/budgets", "budgets"],
        ["/models", "models"],
        ["/user-management", "user-management"],
        ["/agents/new", "agents"],
        ["/agent-mesh", "agentMesh"],
        ["/evaluations/lab", "eval-lab"],
        ["/evaluations", "eval-reports"],
        ["/feedback/history", "feedback"],
        ["/usage", "usage"],
        ["/volumes", "volumes"],
    ])("%s highlights %s", (path, id) => {
        expect(activeNavItemId(path)).toBe(id);
    });

    test.each(["/", "/chat", "/agent-mode/chat", "/recent-chats", "/unknown"])("%s highlights chat", path => {
        expect(activeNavItemId(path)).toBe("chat");
    });

    test.each([
        ["/evaluations/contributed", "contributed"],
        ["/evaluations/contributed/details", "contributed"],
        ["/evaluations", "eval-reports"],
        ["/chat", "chat"],
    ])("with a contributed item, %s highlights %s", (path, id) => {
        expect(activeNavItemId(path, contributions)).toBe(id);
    });
});
