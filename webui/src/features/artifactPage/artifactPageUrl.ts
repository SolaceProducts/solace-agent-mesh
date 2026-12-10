// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const artifactPagePath = (sessionId: string, filename: string) => `/artifact/${encodeURIComponent(sessionId)}/${encodeURIComponent(filename)}`;

export const artifactPageHref = (sessionId: string, filename: string) => `${globalThis.location.origin}${globalThis.location.pathname}#${artifactPagePath(sessionId, filename)}`;

export const openArtifactPage = (sessionId: string, filename: string) => {
    globalThis.open(artifactPageHref(sessionId, filename), "_blank", "noopener,noreferrer");
};
