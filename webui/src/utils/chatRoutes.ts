// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { validate as isUuid } from "uuid";

import { isEphemeralTestSession, resolveAgentSessionRoute } from "./agentUtils";

export const NEW_CHAT_PATH = "/chat";

export const CHAT_NOT_FOUND_MESSAGE = "This chat doesn't exist or you don't have access to it.";

export const AGENT_CHAT_NOT_FOUND_MESSAGE = "This chat doesn't exist or doesn't use this agent.";

export const AGENT_MODE_CHAT_PATH = "/agent-mode/chat";

export const BUILDER_PATH = "/builder";

export const SHARED_CHAT_PATH = "/shared-chat";

export const RECENT_CHATS_PATH = "/recent-chats";

export const AGENT_MODE_RECENT_CHATS_PATH = "/agent-mode/recent-chats";

export const SHARED_CHAT_ROUTE_PATTERN = `${SHARED_CHAT_PATH}/:shareId`;

export function sessionRoutePattern(basePath: string): string {
    return `${basePath}/:sessionId`;
}

export function childRoutePath(pattern: string): string {
    return pattern.replace(/^\//, "");
}

export function optionalSessionChildRoutePath(basePath: string): string {
    return `${childRoutePath(sessionRoutePattern(basePath))}?`;
}

export type SessionRouteScope = "chat" | "builder";

export interface ChatPaths {
    newChat: string;
    session: (sessionId: string) => string;
}

export function isValidSessionId(sessionId: string): boolean {
    return isUuid(sessionId);
}

export function isChatRoutableSession(session: { agentId?: string | null; isEphemeralTest?: boolean }, agentSessionRoutes: Record<string, string> | undefined): boolean {
    const route = resolveAgentSessionRoute(session, agentSessionRoutes);
    return !route || route === NEW_CHAT_PATH;
}

export function isBuilderRoutableSession(session: { agentId?: string | null; isEphemeralTest?: boolean }, agentSessionRoutes: Record<string, string> | undefined): boolean {
    return !isEphemeralTestSession(session) && resolveAgentSessionRoute(session, agentSessionRoutes) === BUILDER_PATH;
}

export function builderSessionPath(sessionId: string): string {
    return `${BUILDER_PATH}/${encodeURIComponent(sessionId)}`;
}

export const BUILDER_PATHS: ChatPaths = { newChat: BUILDER_PATH, session: builderSessionPath };

export function isBuilderPath(pathname: string): boolean {
    return pathname === BUILDER_PATH || pathname.startsWith(`${BUILDER_PATH}/`);
}

export function routedBuilderSessionId(pathname: string): string | null {
    if (!pathname.startsWith(`${BUILDER_PATH}/`)) return null;
    const segment = pathname.slice(BUILDER_PATH.length + 1);
    return segment && !segment.includes("/") ? segment : null;
}

export function chatSessionPath(sessionId: string): string {
    return `${NEW_CHAT_PATH}/${encodeURIComponent(sessionId)}`;
}

export function sharedChatPath(shareId: string): string {
    return `${SHARED_CHAT_PATH}/${encodeURIComponent(shareId)}`;
}

export const FULL_MODE_CHAT_PATHS: ChatPaths = { newChat: NEW_CHAT_PATH, session: chatSessionPath };

export function agentModeQuery(agentName: string | null): string {
    return agentName ? `?agent=${encodeURIComponent(agentName)}` : "";
}

export function agentModeChatPaths(agentName: string | null): ChatPaths {
    const query = agentModeQuery(agentName);
    return {
        newChat: `${AGENT_MODE_CHAT_PATH}${query}`,
        session: sessionId => `${AGENT_MODE_CHAT_PATH}/${encodeURIComponent(sessionId)}${query}`,
    };
}

export function isPinnedAgentSession(session: { agentId?: string | null }, pinnedAgentName: string | null): boolean {
    return !pinnedAgentName || session.agentId === pinnedAgentName;
}
