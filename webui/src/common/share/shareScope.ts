// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Building2, type LucideIcon, Users } from "lucide-react";

import type { ShareGeneralAccess, ShareLink, ShareScope, ShareUsersResponse } from "@/types/share";

export interface SharedScopeDisplay {
    icon: LucideIcon;
    label: string;
}

const SHARED_SCOPE_DISPLAY: Record<Exclude<ShareScope, "private">, SharedScopeDisplay> = {
    organization: { icon: Building2, label: "Shared with your organization" },
    invited: { icon: Users, label: "Shared with specific people" },
};

export function shareScopeOf(generalAccess: ShareGeneralAccess, inviteeCount: number): ShareScope {
    if (generalAccess === "organization") return "organization";
    return inviteeCount > 0 ? "invited" : "private";
}

export function shareScopeOfLink(link: ShareLink | null | undefined, access: ShareUsersResponse | undefined): ShareScope | null {
    if (link === undefined) return null;
    if (link === null) return "private";
    const generalAccess = access?.generalAccess ?? link.generalAccess;
    if (generalAccess === "organization") return "organization";
    if (!access) return null;
    return shareScopeOf(generalAccess, access.users.length);
}

export function sharedScopeDisplay(scope: ShareScope | null | undefined): SharedScopeDisplay | null {
    if (scope === "organization" || scope === "invited") return SHARED_SCOPE_DISPLAY[scope];
    return null;
}
