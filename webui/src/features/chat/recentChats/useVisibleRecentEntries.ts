// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo } from "react";

import { useSharedWithMe } from "@/api/share";

import type { SharedWithMeItem } from "@/types/share";

import { MAX_RECENT_CHATS } from "@/features/navigation/constants";

import { useIsChatSharingEnabled } from "@/hooks";

import { mergeRecentEntries } from "./recentEntries";
import { useVisibleRecentSessions } from "./useVisibleRecentSessions";

const NO_SHARED_ITEMS: SharedWithMeItem[] = [];

export function useVisibleRecentEntries(maxItems: number = MAX_RECENT_CHATS, agentId?: string, options?: { enabled?: boolean }) {
    const recentSessions = useVisibleRecentSessions(maxItems, agentId, options);
    const chatSharingEnabled = useIsChatSharingEnabled();
    const includeShared = chatSharingEnabled && !agentId;
    const sharedQuery = useSharedWithMe({ enabled: (options?.enabled ?? true) && includeShared });
    const sharedItems = sharedQuery.data ?? NO_SHARED_ITEMS;
    const { sessions, refetch: refetchSessions } = recentSessions;
    const { refetch: refetchShared } = sharedQuery;

    const entries = useMemo(() => mergeRecentEntries(sessions, sharedItems, { maxItems, includeShared }), [sessions, sharedItems, maxItems, includeShared]);

    const refetch = useCallback(async () => {
        await Promise.all([refetchSessions(), includeShared ? refetchShared() : undefined]);
    }, [refetchSessions, refetchShared, includeShared]);

    const isLoading = recentSessions.isLoading || (includeShared && sharedQuery.isLoading);
    const isFetching = recentSessions.isFetching || (includeShared && sharedQuery.isFetching);
    const isError = recentSessions.isError || (includeShared && sharedQuery.isError);

    return useMemo(() => ({ data: recentSessions.data, sessions, entries, isLoading, isFetching, isError, refetch }), [recentSessions.data, sessions, entries, isLoading, isFetching, isError, refetch]);
}
