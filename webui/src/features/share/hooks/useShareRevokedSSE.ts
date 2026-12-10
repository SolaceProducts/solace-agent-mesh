// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { shareKeys } from "@/api/share/keys";

import { useSSESubscription } from "@/providers/SSEProvider";

const SHARE_REVOKED_REASON = "revoked";

export function useShareRevokedSSE(shareId: string, revocationId?: string): void {
    const queryClient = useQueryClient();

    const onChatShared = useCallback(
        (event: MessageEvent) => {
            let payload: { shareId?: string; revocationId?: string; reason?: string };
            try {
                payload = JSON.parse(event.data);
            } catch {
                return;
            }
            if (payload?.reason !== SHARE_REVOKED_REASON || !shareId) return;
            const namesThisChat = payload.shareId === shareId || (!!revocationId && payload.revocationId === revocationId);
            if (!namesThisChat) return;
            queryClient.invalidateQueries({ queryKey: shareKeys.view(shareId), refetchType: "all" });
        },
        [queryClient, shareId, revocationId]
    );

    useSSESubscription({
        endpoint: shareId ? "/api/v1/sse/notifications" : "",
        eventType: "chat_shared",
        onMessage: onChatShared,
    });
}
