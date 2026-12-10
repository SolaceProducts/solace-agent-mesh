// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { RECENT_CHATS_PATH } from "@/utils/chatRoutes";

import { useActiveChatEntry } from "./activeChatEntry";
import { recentChatsPath, recentChatsTabFor } from "./recentChatsPageUtils";
import { useVisibleRecentSessions } from "./useVisibleRecentSessions";

export function useRecentChatsViewAllPath(options?: { enabled?: boolean }): string {
    const activeEntry = useActiveChatEntry();
    const { sessions } = useVisibleRecentSessions(undefined, undefined, options);
    return recentChatsPath(RECENT_CHATS_PATH, recentChatsTabFor(activeEntry, sessions));
}
