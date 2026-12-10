// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useSessionShareScope, useShareLink, useShareUsers } from "@/api/share";

export function useChatSharing(sessionId: string, isCollaborativeSession: boolean) {
    const ownedSessionId = isCollaborativeSession ? "" : sessionId;
    const shareLink = useShareLink(ownedSessionId).data ?? null;
    const shareUsersQuery = useShareUsers(shareLink?.id);
    const shareUsers = useMemo(() => shareUsersQuery.data?.users ?? [], [shareUsersQuery.data?.users]);
    const { data: shareScope } = useSessionShareScope(ownedSessionId);
    return { shareUsers, shareScope };
}
