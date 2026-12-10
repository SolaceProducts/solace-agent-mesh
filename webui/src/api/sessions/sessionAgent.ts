// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { QueryClient } from "@tanstack/react-query";

import type { Session } from "@/types";

import { sessionKeys } from "./keys";

type SessionAgentRecord = Pick<Session, "id" | "agentId">;

export function cacheSessionAgent(queryClient: QueryClient, sessionId: string, agentId: string | null | undefined): void {
    queryClient.setQueryDefaults(sessionKeys.agents(), { gcTime: Infinity });
    queryClient.setQueryData<SessionAgentRecord>(sessionKeys.agent(sessionId), { id: sessionId, agentId: agentId ?? null });
}

export function cacheAgentOfFetchedSession(queryClient: QueryClient, session: SessionAgentRecord | null | undefined): void {
    if (session) cacheSessionAgent(queryClient, session.id, session.agentId);
}

export function forgetSessionAgent(queryClient: QueryClient, sessionId: string): void {
    queryClient.removeQueries({ queryKey: sessionKeys.agent(sessionId), exact: true });
}

export function recordSessionLookup(queryClient: QueryClient, sessionId: string, session: SessionAgentRecord | null): void {
    if (session) cacheSessionAgent(queryClient, session.id, session.agentId);
    else forgetSessionAgent(queryClient, sessionId);
}

export function cachedSessionAgent(queryClient: QueryClient, sessionId: string): string | null | undefined {
    const record = queryClient.getQueryData<SessionAgentRecord>(sessionKeys.agent(sessionId));
    return record ? (record.agentId ?? null) : undefined;
}
