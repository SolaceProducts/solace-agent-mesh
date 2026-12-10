// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ShareGeneralAccess, ShareScope } from "@/types/share";

import { shareScopeOf } from "./shareScope";

export const DEFAULT_GENERAL_ACCESS: ShareGeneralAccess = "invited";

export const INVITED_LABEL = "Only people invited";
export const ORGANIZATION_LABEL = "Anyone in your organization";

export const PRIVATE_LINK_COPIED_MESSAGE = "Private link copied. Only you can open it.";
export const LINK_ACTIONS_LABEL = "Link Actions";
export const COPY_LINK_LABEL = "Copy Link";

export type ShareFooterVariant = ShareScope;

export interface ShareFooterState {
    variant: ShareFooterVariant;
    status: string;
    copyLabel: string;
}

const FOOTER_STATES: Record<ShareFooterVariant, ShareFooterState> = {
    private: { variant: "private", status: "Only you can open this link", copyLabel: COPY_LINK_LABEL },
    invited: { variant: "invited", status: "Only people invited can open this link", copyLabel: COPY_LINK_LABEL },
    organization: { variant: "organization", status: "Anyone in your organization with the link can view", copyLabel: COPY_LINK_LABEL },
};

export function getShareFooterState(generalAccess: ShareGeneralAccess, inviteeCount: number): ShareFooterState {
    return FOOTER_STATES[shareScopeOf(generalAccess, inviteeCount)];
}

export function getOrganizationLabel(allowedDomains?: string[] | null): string {
    const domain = allowedDomains?.find(d => d.trim() !== "");
    return domain ? `Anyone at ${domain}` : ORGANIZATION_LABEL;
}

export function getGeneralAccessLabel(generalAccess: ShareGeneralAccess, allowedDomains?: string[] | null): string {
    return generalAccess === "organization" ? getOrganizationLabel(allowedDomains) : INVITED_LABEL;
}
