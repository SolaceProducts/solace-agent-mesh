// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const memoryKeys = {
    all: ["memories"] as const,
    list: () => [...memoryKeys.all, "list"] as const,
    settings: () => [...memoryKeys.all, "settings"] as const,
    audit: () => [...memoryKeys.all, "audit"] as const,
    reviews: () => [...memoryKeys.all, "reviews"] as const,
};
