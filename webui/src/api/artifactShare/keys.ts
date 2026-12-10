// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ListArtifactSharesParams } from "@/types/artifactShare";

export const artifactShareKeys = {
    all: ["artifactShares"] as const,
    lists: () => [...artifactShareKeys.all, "list"] as const,
    list: (filters?: ListArtifactSharesParams) => [...artifactShareKeys.lists(), { filters }] as const,
    sharedWithMe: () => [...artifactShareKeys.all, "sharedWithMe"] as const,
    details: () => [...artifactShareKeys.all, "detail"] as const,
    detail: (shareId: string) => [...artifactShareKeys.details(), shareId] as const,
    content: (shareId: string, revision = "") => [...artifactShareKeys.all, "content", shareId, revision] as const,
    users: (shareId: string) => [...artifactShareKeys.all, "users", shareId] as const,
};
