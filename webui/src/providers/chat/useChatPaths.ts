// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { UI_MODE, useUIModeContext } from "@/providers/contexts/UIModeContext";

import { agentModeChatPaths, type ChatPaths, FULL_MODE_CHAT_PATHS } from "@/utils/chatRoutes";

export function useChatPaths(): ChatPaths {
    const { mode, pinnedAgentName } = useUIModeContext();
    return useMemo(() => (mode === UI_MODE.agentMode ? agentModeChatPaths(pinnedAgentName) : FULL_MODE_CHAT_PATHS), [mode, pinnedAgentName]);
}

export function useChatRoute(): string {
    return useChatPaths().newChat;
}
