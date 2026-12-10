// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";
import { useNavigate } from "react-router-dom";

import { useAgentCards } from "@/api/agent-cards/hooks";

import { resolveActivityMonitor } from "@/utils/activityMonitor";

export interface ActivityMonitorChatGroup {
    id: string;
    name: string;
}

export const ASK_AI_GROUP: ActivityMonitorChatGroup = { id: "ask-ai", name: "Ask AI" };

export interface ActivityMonitorChatState {
    promptText: string;
    groupId: string;
    groupName: string;
    agentName: string;
}

export type StartActivityMonitorChat = (promptText: string, group?: ActivityMonitorChatGroup) => void;

export interface ActivityMonitorChat {
    startChat: StartActivityMonitorChat | undefined;
    agentCardsUnavailable: boolean;
}

export function useActivityMonitorChat(): ActivityMonitorChat {
    const navigate = useNavigate();
    const { data: agentCards, isError } = useAgentCards();
    const agentName = resolveActivityMonitor(agentCards)?.name;
    const startChat = useMemo<StartActivityMonitorChat | undefined>(() => {
        if (!agentName) return undefined;
        return (promptText, group = ASK_AI_GROUP) => {
            const state: ActivityMonitorChatState = { promptText, groupId: group.id, groupName: group.name, agentName };
            navigate("/chat", { state });
        };
    }, [agentName, navigate]);
    return { startChat, agentCardsUnavailable: isError };
}
