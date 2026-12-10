// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ShareGeneralAccess } from "./share";

export type ArtifactShareAccessLevel = "resource_viewer";

export interface ArtifactShareOwner {
    name: string;
    email: string;
}

export interface ArtifactShare {
    id: string;
    filename: string;
    title: string;
    mimeType: string;
    version: number | null;
    followLatest: boolean;
    allowedDomains: string[];
    generalAccess: ShareGeneralAccess;
    revocationId: string;
    shareUrl: string;
    isOwner: boolean;
    sessionId?: string;
    owner: ArtifactShareOwner;
    revision: string;
    createdAt: string;
    updatedAt: string;
}

export interface ArtifactShareUser {
    userEmail: string;
    accessLevel: ArtifactShareAccessLevel;
    addedAt: string;
}

export interface CreateArtifactShareRequest {
    sessionId: string;
    filename: string;
    version?: number;
    title?: string;
    allowedDomains?: string[];
    generalAccess?: ShareGeneralAccess;
}

export interface UpdateArtifactShareRequest {
    title?: string;
    allowedDomains?: string[];
    followLatest?: boolean;
    generalAccess?: ShareGeneralAccess;
}

export interface ListArtifactSharesParams {
    sessionId?: string;
    filename?: string;
    pageNumber?: number;
    pageSize?: number;
}

export interface ArtifactShareContent {
    content: string;
    mimeType: string;
    size: number;
    previewSkipped: boolean;
}

export interface ArtifactSharedWithMe {
    id: string;
    filename: string;
    title: string;
    owner: ArtifactShareOwner;
    sharedAt: string;
    shareUrl: string;
}
