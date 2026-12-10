// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback } from "react";
import { useNavigate } from "react-router-dom";

import { useChatContext } from "@/providers/contexts/ChatContext";
import { UI_MODE, useUIModeContext } from "@/providers/contexts/UIModeContext";

import { builderSessionPath, isBuilderRoutableSession, isChatRoutableSession } from "@/utils/chatRoutes";

import { useChatPaths } from "./useChatPaths";

interface RoutableSession {
    id: string;
    agentId?: string | null;
    isEphemeralTest?: boolean;
}

export function useChatSessionHref(): (session: RoutableSession) => string | undefined {
    const { agentSessionRoutes } = useChatContext();
    const { mode } = useUIModeContext();
    const paths = useChatPaths();
    const linksBuilderSessions = mode !== UI_MODE.agentMode;
    return useCallback(
        (session: RoutableSession) => {
            if (isChatRoutableSession(session, agentSessionRoutes)) return paths.session(session.id);
            if (linksBuilderSessions && isBuilderRoutableSession(session, agentSessionRoutes)) return builderSessionPath(session.id);
            return undefined;
        },
        [agentSessionRoutes, paths, linksBuilderSessions]
    );
}

export function useStartNewChat(): () => Promise<void> {
    const navigate = useNavigate();
    const { handleNewSession } = useChatContext();
    const paths = useChatPaths();
    return useCallback(async () => {
        navigate(paths.newChat);
        await handleNewSession();
    }, [navigate, paths, handleNewSession]);
}

export function useOpenChat(): (sessionId: string) => Promise<void> {
    const navigate = useNavigate();
    const paths = useChatPaths();
    return useCallback(
        async (sessionId: string) => {
            navigate(paths.session(sessionId));
        },
        [navigate, paths]
    );
}
