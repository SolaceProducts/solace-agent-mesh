// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { SharedLinkUserInfo, ShareGeneralAccess, ShareLink, ShareUsersResponse } from "@/types/share";

export const SHARE_SESSION_ID = "test-session-123";
export const SHARE_ID = "share-123";
export const SHARE_OWNER_EMAIL = "owner@example.com";

export const buildShareLink = (overrides: Partial<ShareLink> = {}): ShareLink => ({
    id: SHARE_ID,
    sessionId: SHARE_SESSION_ID,
    title: "My Chat Session",
    isPublic: false,
    requireAuthentication: true,
    allowedDomains: [],
    accessType: "authenticated",
    generalAccess: "invited",
    createdAt: "2024-01-01T00:00:00.000Z",
    snapshotTime: "2024-01-02T00:00:00.000Z",
    shareUrl: `https://example.com/#/share/${SHARE_ID}`,
    hasUnsharedMessages: false,
    ...overrides,
});

export const SHARE_NEXT_SNAPSHOT_TIME = "2024-02-01T00:00:00.000Z";

export const buildShareUser = (userEmail: string, overrides: Partial<SharedLinkUserInfo> = {}): SharedLinkUserInfo => ({
    id: `invitee-${userEmail}`,
    userEmail,
    accessLevel: "resource_viewer",
    addedAt: "2024-01-02T00:00:00.000Z",
    ...overrides,
});

export const buildShareUsersResponse = (users: SharedLinkUserInfo[], generalAccess: ShareGeneralAccess = "invited", canManage = true): ShareUsersResponse => ({
    id: SHARE_ID,
    ownerEmail: SHARE_OWNER_EMAIL,
    users,
    generalAccess,
    canManage,
});
