// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { artifactShareKeys } from "@/api/artifactShare/keys";

import { useSSESubscription } from "@/providers/SSEProvider";

const SHARE_REVOKED_REASON = "revoked";

export function useArtifactShareRevokedSSE(shareId: string, revocationId?: string): void {
    const queryClient = useQueryClient();

    const onArtifactShared = useCallback(
        (event: MessageEvent) => {
            let payload: { shareId?: string; revocationId?: string; reason?: string };
            try {
                payload = JSON.parse(event.data);
            } catch {
                return;
            }
            if (payload?.reason !== SHARE_REVOKED_REASON || !shareId) return;
            const namesThisArtifact = payload.shareId === shareId || (!!revocationId && payload.revocationId === revocationId);
            if (!namesThisArtifact) return;
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.detail(shareId), refetchType: "all" });
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.sharedWithMe() });
        },
        [queryClient, shareId, revocationId]
    );

    useSSESubscription({
        endpoint: shareId ? "/api/v1/sse/notifications" : "",
        eventType: "artifact_shared",
        onMessage: onArtifactShared,
    });
}
