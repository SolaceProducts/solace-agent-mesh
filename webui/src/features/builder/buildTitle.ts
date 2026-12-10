// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

const DEFAULT_BUILD_NAME = "New Build";
const DEFAULT_SESSION_NAME = "New Chat";

export function buildTitle(sessionName: string | null | undefined, rootName: string | null | undefined): string {
    if (rootName && rootName !== DEFAULT_BUILD_NAME) return rootName;
    const trimmed = sessionName?.trim();
    if (trimmed && trimmed !== DEFAULT_SESSION_NAME) return trimmed;
    return DEFAULT_BUILD_NAME;
}
