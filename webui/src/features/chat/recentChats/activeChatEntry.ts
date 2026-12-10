// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useSyncExternalStore } from "react";
import { matchPath, useLocation } from "react-router-dom";

import { useChatContext } from "@/providers/contexts";

import { AGENT_MODE_CHAT_PATH, AGENT_MODE_RECENT_CHATS_PATH, BUILDER_PATH, NEW_CHAT_PATH, RECENT_CHATS_PATH, sessionRoutePattern, SHARED_CHAT_ROUTE_PATTERN } from "@/utils/chatRoutes";

import { useBuilderEnabled, useCacheUserId } from "@/hooks";

export type ActiveChatEntry = { kind: "session"; id: string } | { kind: "shared"; id: string } | null;

export type RouteChatEntry = ActiveChatEntry | { kind: "providerSession" } | { kind: "recentChats" };

const CHAT_PATHS = [NEW_CHAT_PATH, AGENT_MODE_CHAT_PATH];
const SESSION_ROUTE_PATTERNS = CHAT_PATHS.map(sessionRoutePattern);
const BUILDER_SESSION_ROUTE_PATTERN = sessionRoutePattern(BUILDER_PATH);
const RECENT_CHATS_ROUTE_PATTERNS = [RECENT_CHATS_PATH, AGENT_MODE_RECENT_CHATS_PATH];

function decodeParam(value: string): string {
    try {
        return decodeURIComponent(value);
    } catch {
        return value;
    }
}

function matchParam(patterns: string[], pathname: string, param: string): string | undefined {
    for (const pattern of patterns) {
        const value = matchPath(pattern, pathname)?.params[param];
        if (value) return decodeParam(value);
    }
    return undefined;
}

export function chatEntryFromPath(pathname: string, builderEnabled: boolean): RouteChatEntry {
    const sessionId = matchParam(SESSION_ROUTE_PATTERNS, pathname, "sessionId");
    if (sessionId) return { kind: "session", id: sessionId };
    const builderSessionId = builderEnabled ? matchParam([BUILDER_SESSION_ROUTE_PATTERN], pathname, "sessionId") : undefined;
    if (builderSessionId) return { kind: "session", id: builderSessionId };
    const shareId = matchParam([SHARED_CHAT_ROUTE_PATTERN], pathname, "shareId");
    if (shareId) return { kind: "shared", id: shareId };
    if (CHAT_PATHS.some(pattern => matchPath(pattern, pathname))) return { kind: "providerSession" };
    if (builderEnabled && matchPath(BUILDER_PATH, pathname)) return { kind: "providerSession" };
    if (RECENT_CHATS_ROUTE_PATTERNS.some(pattern => matchPath(pattern, pathname))) return { kind: "recentChats" };
    return null;
}

function shownChatEntry(routeEntry: RouteChatEntry, sessionId: string): ActiveChatEntry {
    if (routeEntry?.kind === "session" || routeEntry?.kind === "shared") return routeEntry;
    if (routeEntry?.kind === "providerSession" && sessionId) return { kind: "session", id: sessionId };
    return null;
}

export function resolveActiveChatEntry(routeEntry: RouteChatEntry, sessionId: string, lastShownChat: ActiveChatEntry): ActiveChatEntry {
    if (routeEntry?.kind === "recentChats") return lastShownChat;
    return shownChatEntry(routeEntry, sessionId);
}

export function isActiveSession(entry: ActiveChatEntry, sessionId: string): boolean {
    return entry?.kind === "session" && entry.id === sessionId;
}

export function isActiveShare(entry: ActiveChatEntry, shareId: string): boolean {
    return entry?.kind === "shared" && entry.id === shareId;
}

let lastShownChat: ActiveChatEntry = null;
const listeners = new Set<() => void>();

function setLastShownChat(next: ActiveChatEntry) {
    if (next?.kind === lastShownChat?.kind && next?.id === lastShownChat?.id) return;
    lastShownChat = next;
    listeners.forEach(listener => listener());
}

function subscribe(listener: () => void) {
    listeners.add(listener);
    return () => {
        listeners.delete(listener);
    };
}

function getLastShownChat() {
    return lastShownChat;
}

export function useTrackShownChat(): void {
    const { pathname } = useLocation();
    const { sessionId } = useChatContext();
    const builderEnabled = useBuilderEnabled();
    const userId = useCacheUserId();
    useEffect(() => () => setLastShownChat(null), [userId]);
    useEffect(() => {
        const routeEntry = chatEntryFromPath(pathname, builderEnabled);
        if (routeEntry?.kind === "recentChats") return;
        setLastShownChat(shownChatEntry(routeEntry, sessionId));
    }, [pathname, sessionId, builderEnabled, userId]);
}

export function useActiveChatEntry(): ActiveChatEntry {
    const { pathname } = useLocation();
    const { sessionId } = useChatContext();
    const builderEnabled = useBuilderEnabled();
    const lastShown = useSyncExternalStore(subscribe, getLastShownChat);
    return resolveActiveChatEntry(chatEntryFromPath(pathname, builderEnabled), sessionId, lastShown);
}
