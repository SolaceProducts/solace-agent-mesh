// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useRecentSessions } from "@/api/sessions";

import { useChatContext } from "@/providers/contexts";

import { MAX_RECENT_CHATS } from "@/features/navigation/constants";

import { useBuilderEnabled } from "@/hooks";

import { isSessionUserVisible } from "./recentChatsPageUtils";

export function useVisibleRecentSessions(maxItems: number = MAX_RECENT_CHATS, agentId?: string, options?: { enabled?: boolean }) {
    const { sessionListExcludeAgentIds } = useChatContext();
    const builderEnabled = useBuilderEnabled();
    const { data, isLoading, isFetching, isError, refetch } = useRecentSessions(maxItems, agentId, options);

    const sessions = useMemo(() => {
        const excludeSet = new Set(sessionListExcludeAgentIds ?? []);
        return (data ?? []).filter(s => isSessionUserVisible(s, builderEnabled) && (!s.agentId || !excludeSet.has(s.agentId)));
    }, [data, sessionListExcludeAgentIds, builderEnabled]);

    return useMemo(() => ({ data, sessions, isLoading, isFetching, isError, refetch }), [data, sessions, isLoading, isFetching, isError, refetch]);
}
