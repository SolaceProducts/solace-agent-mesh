// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { BUILDER_AGENT_SESSION_ROUTES } from "@/providers/contexts/BuilderContext";

import { builderSessionPath, chatSessionPath, isBuilderRoutableSession, isChatRoutableSession } from "@/utils/chatRoutes";

interface RoutableSession {
    agentId?: string | null;
    isEphemeralTest?: boolean;
}

export function artifactChatPath(session: RoutableSession | undefined, sessionId: string): string | null {
    if (!session) return null;
    if (isBuilderRoutableSession(session, BUILDER_AGENT_SESSION_ROUTES)) return builderSessionPath(sessionId);
    if (isChatRoutableSession(session, BUILDER_AGENT_SESSION_ROUTES)) return chatSessionPath(sessionId);
    return null;
}
