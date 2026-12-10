// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Building2, Users } from "lucide-react";
import { describe, expect, test } from "vitest";

import type { ShareLink, ShareUsersResponse } from "@/types/share";

import { sharedScopeDisplay, shareScopeOfLink } from "./shareScope";

describe("sharedScopeDisplay", () => {
    test.each([
        ["organization", { icon: Building2, label: "Shared with your organization" }],
        ["invited", { icon: Users, label: "Shared with specific people" }],
        ["private", null],
        [undefined, null],
        [null, null],
    ] as const)("%s", (scope, display) => {
        expect(sharedScopeDisplay(scope)).toEqual(display);
    });
});

describe("shareScopeOfLink", () => {
    const invitedLink = { id: "s1", sessionId: "session-1", generalAccess: "invited" } as ShareLink;
    const viewer = { userEmail: "viewer@example.com" } as ShareUsersResponse["users"][number];
    const access = (generalAccess: ShareUsersResponse["generalAccess"], users: ShareUsersResponse["users"]) => ({ id: "s1", ownerEmail: "owner@example.com", canManage: true, generalAccess, users }) as ShareUsersResponse;

    test.each([
        ["a link that has not loaded is unknown", undefined, undefined, null],
        ["no link is private", null, undefined, "private"],
        ["an invite-only link before its people load is unknown", invitedLink, undefined, null],
        ["an organization link before its people load is organization", { ...invitedLink, generalAccess: "organization" } as ShareLink, undefined, "organization"],
        ["an invite-only link with no one invited is private", invitedLink, access("invited", []), "private"],
        ["an invite-only link with a person is invited", invitedLink, access("invited", [viewer]), "invited"],
        ["the people list's general access wins over the cached link", invitedLink, access("organization", []), "organization"],
    ] as const)("%s", (_name, link, users, scope) => {
        expect(shareScopeOfLink(link, users)).toBe(scope);
    });
});
