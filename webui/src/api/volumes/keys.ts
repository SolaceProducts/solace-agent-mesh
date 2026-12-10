// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const volumeKeys = {
    all: ["volumes"] as const,
    list: () => [...volumeKeys.all, "list"] as const,
    detail: (id: string) => [...volumeKeys.all, "detail", id] as const,
    files: (id: string) => [...volumeKeys.detail(id), "files"] as const,
    usage: () => [...volumeKeys.all, "usage"] as const,
    session: (sessionId: string) => [...volumeKeys.all, "session", sessionId] as const,
};
