// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type MutableRefObject, useCallback, useEffect, useRef } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { type NavigateFunction, NavigationType, useLocation, useNavigate, useNavigationType, useParams } from "react-router-dom";

import { cachedSessionAgent } from "@/api/sessions";

import { useChatPaths } from "@/providers/chat/useChatPaths";
import { type RoutedSessionOutcome, UI_MODE, useChatContext, useUIModeContext } from "@/providers/contexts";
import { BUILDER_AGENT_NAME } from "@/providers/contexts/BuilderContext";

import { AGENT_CHAT_NOT_FOUND_MESSAGE, BUILDER_PATHS, builderSessionPath, CHAT_NOT_FOUND_MESSAGE, type ChatPaths, isValidSessionId, type SessionRouteScope } from "@/utils/chatRoutes";

import { useBuilderEnabled } from "@/hooks";

const NEW_CHAT_PENDING = "";

interface SyncState {
    seen: { route: string | undefined; session: string; scope: string } | null;
    pending: string | null;
    unopenedRoute: string | null;
    activeRoute: string | undefined;
    staleOpens: Set<string>;
    openAttempts: number;
    latest: SyncDeps | null;
    foreignSession: string | null;
}

interface SyncDeps {
    routeSessionId: string | undefined;
    sessionId: string;
    navigationType: NavigationType;
    locationState: unknown;
    navigate: NavigateFunction;
    paths: ChatPaths;
    openSessionFromRoute: (sessionId: string) => Promise<RoutedSessionOutcome>;
    verifySessionForRoute: (sessionId: string) => Promise<boolean>;
    notFoundMessage: string;
    handleNewSession: () => Promise<void>;
    addNotification: (message: string, type?: "success" | "info" | "warning") => void;
    openSessionMayBeForeignOnEntry: boolean;
    isOpenSessionInScope: (sessionId: string) => boolean | undefined;
    redirectFor: (sessionId: string) => string | null;
}

function hasNavigationState(state: unknown): boolean {
    return typeof state === "object" && state !== null && Object.keys(state).length > 0;
}

function startNewChat(sync: SyncState, deps: SyncDeps) {
    sync.pending = NEW_CHAT_PENDING;
    void deps.handleNewSession();
}

function fallbackSession(sync: SyncState, routeSessionId: string): string | null {
    const openSession = sync.seen?.session;
    return openSession && openSession !== routeSessionId && openSession !== sync.foreignSession ? openSession : null;
}

function isShowingForeignSession(sync: SyncState): boolean {
    return !!sync.foreignSession && sync.seen?.session === sync.foreignSession;
}

function rejectRoute(sync: SyncState, deps: SyncDeps, routeSessionId: string) {
    const redirect = deps.redirectFor(routeSessionId);
    if (redirect) {
        sync.pending = null;
        deps.navigate(redirect, { replace: true });
        return;
    }
    deps.addNotification(deps.notFoundMessage, "warning");
    const openSession = fallbackSession(sync, routeSessionId);
    if (openSession) {
        sync.pending = null;
        deps.navigate(deps.paths.session(openSession), { replace: true });
        return;
    }
    startNewChat(sync, deps);
    deps.navigate(deps.paths.newChat, { replace: true });
}

function followSupersededOpen(sync: SyncState, routeSessionId: string) {
    if (sync.pending !== routeSessionId) return;
    sync.pending = null;
    const latest = sync.latest;
    if (latest?.routeSessionId !== routeSessionId || latest.sessionId === routeSessionId) return;
    if (isShowingForeignSession(sync)) {
        startNewChat(sync, latest);
        latest.navigate(latest.paths.newChat, { replace: true });
        return;
    }
    followSession(sync, latest);
}

function openRoutedSession(sync: SyncState, deps: SyncDeps, routeSessionId: string) {
    if (sync.pending !== null && sync.pending !== NEW_CHAT_PENDING) sync.staleOpens.add(sync.pending);
    if (!isValidSessionId(routeSessionId)) {
        rejectRoute(sync, deps, routeSessionId);
        return;
    }
    sync.pending = routeSessionId;
    const attempt = ++sync.openAttempts;
    void deps.openSessionFromRoute(routeSessionId).then(outcome => {
        if (outcome !== "opened") sync.staleOpens.delete(routeSessionId);
        if (sync.activeRoute !== routeSessionId) return;
        if (outcome === "rejected") rejectRoute(sync, deps, routeSessionId);
        else if (outcome === "failed") abandonFailedRoute(sync, deps, routeSessionId);
        else if (outcome === "superseded" && attempt === sync.openAttempts) followSupersededOpen(sync, routeSessionId);
    });
}

function abandonFailedRoute(sync: SyncState, deps: SyncDeps, routeSessionId: string) {
    if (sync.pending === routeSessionId) sync.pending = null;
    const openSession = fallbackSession(sync, routeSessionId);
    if (openSession) {
        deps.navigate(deps.paths.session(openSession), { replace: true });
    } else if (isShowingForeignSession(sync)) {
        startNewChat(sync, deps);
        deps.navigate(deps.paths.newChat, { replace: true });
    } else {
        sync.unopenedRoute = routeSessionId;
    }
}

function abandonPendingOpen(sync: SyncState): boolean {
    if (sync.pending === null || sync.pending === NEW_CHAT_PENDING) return false;
    sync.staleOpens.add(sync.pending);
    sync.pending = null;
    return true;
}

function closeOpenSessionUnlessInScope(sync: SyncState, routeSessionId: string, deps: SyncDeps) {
    abandonPendingOpen(sync);
    if (deps.isOpenSessionInScope(routeSessionId) === false) {
        rejectRoute(sync, deps, routeSessionId);
        return;
    }
    const attempt = ++sync.openAttempts;
    void deps.verifySessionForRoute(routeSessionId).then(openable => {
        const latest = sync.latest;
        if (openable && sync.foreignSession === routeSessionId) sync.foreignSession = null;
        if (openable || attempt !== sync.openAttempts || !latest) return;
        if (sync.activeRoute !== routeSessionId || latest.sessionId !== routeSessionId) return;
        rejectRoute(sync, latest, routeSessionId);
    });
}

function followRoute(sync: SyncState, deps: SyncDeps, scopeChanged: boolean) {
    const { routeSessionId, sessionId } = deps;
    if (routeSessionId) {
        if (routeSessionId !== sessionId) openRoutedSession(sync, deps, routeSessionId);
        else if (scopeChanged) closeOpenSessionUnlessInScope(sync, routeSessionId, deps);
        else abandonPendingOpen(sync);
        return;
    }
    const abandonedOpen = abandonPendingOpen(sync);
    if (sync.pending === NEW_CHAT_PENDING) return;
    if (scopeChanged) {
        startNewChat(sync, deps);
        return;
    }
    if (deps.navigationType === NavigationType.Pop) {
        if (sessionId || abandonedOpen) startNewChat(sync, deps);
        return;
    }
    if (!sessionId || hasNavigationState(deps.locationState)) return;
    deps.navigate(deps.paths.session(sessionId), { replace: true });
}

function followSession(sync: SyncState, deps: SyncDeps) {
    const { routeSessionId, sessionId } = deps;
    if (sessionId === (routeSessionId ?? "")) return;
    if (sync.staleOpens.delete(sessionId)) {
        if (routeSessionId) openRoutedSession(sync, deps, routeSessionId);
        else startNewChat(sync, deps);
        return;
    }
    if (!sessionId) deps.navigate(deps.paths.newChat, { replace: true });
    else if (!routeSessionId || routeSessionId === sync.unopenedRoute) deps.navigate(deps.paths.session(sessionId), { replace: true });
    else deps.navigate(deps.paths.session(sessionId));
}

function isEnteringScope(previous: SyncState["seen"], deps: SyncDeps): boolean {
    return !previous && deps.openSessionMayBeForeignOnEntry;
}

function hasScopeChanged(previous: SyncState["seen"], deps: SyncDeps): boolean {
    if (isEnteringScope(previous, deps)) return !!deps.sessionId;
    return !!previous && previous.scope !== deps.paths.newChat;
}

function foreignSessionAfterSync(sync: SyncState, previous: SyncState["seen"], deps: SyncDeps): string | null {
    if (isEnteringScope(previous, deps)) {
        return !!deps.sessionId && deps.isOpenSessionInScope(deps.sessionId) !== true ? deps.sessionId : null;
    }
    return sync.foreignSession === deps.sessionId ? sync.foreignSession : null;
}

function isBlockedByPendingOpen(sync: SyncState, deps: SyncDeps, routeChanged: boolean): boolean {
    if (sync.pending === null) return false;
    if (sync.pending === deps.sessionId) {
        sync.pending = null;
        return false;
    }
    return !routeChanged;
}

function redirectsKnownRoute(sync: SyncState, deps: SyncDeps, routeChanged: boolean): boolean {
    const redirect = routeChanged && deps.routeSessionId ? deps.redirectFor(deps.routeSessionId) : null;
    if (!redirect) return false;
    abandonPendingOpen(sync);
    deps.navigate(redirect, { replace: true });
    return true;
}

function syncRouteAndSession(syncRef: MutableRefObject<SyncState>, deps: SyncDeps) {
    const sync = syncRef.current;
    const previous = sync.seen;
    sync.seen = { route: deps.routeSessionId, session: deps.sessionId, scope: deps.paths.newChat };
    sync.latest = deps;
    sync.activeRoute = deps.routeSessionId;
    const entering = isEnteringScope(previous, deps);
    const scopeChanged = hasScopeChanged(previous, deps);
    const routeChanged = !previous || previous.route !== deps.routeSessionId || scopeChanged;
    const sessionChanged = !previous || previous.session !== deps.sessionId;
    if (routeChanged) sync.unopenedRoute = null;
    sync.foreignSession = foreignSessionAfterSync(sync, previous, deps);
    if (entering && !deps.routeSessionId) return;
    if (redirectsKnownRoute(sync, deps, routeChanged)) return;
    if (isBlockedByPendingOpen(sync, deps, routeChanged)) return;
    if (routeChanged) followRoute(sync, deps, scopeChanged);
    else if (sessionChanged) followSession(sync, deps);
}

interface SessionRouteOptions {
    scope?: SessionRouteScope;
}

export function useSessionRoute({ scope = "chat" }: SessionRouteOptions = {}): void {
    const { sessionId: routeSessionId } = useParams();
    const location = useLocation();
    const navigationType = useNavigationType();
    const navigate = useNavigate();
    const { sessionId, openSessionFromRoute, verifySessionForRoute, handleNewSession, addNotification } = useChatContext();
    const queryClient = useQueryClient();
    const { mode } = useUIModeContext();
    const chatPaths = useChatPaths();
    const isBuilder = scope === "builder";
    const paths = isBuilder ? BUILDER_PATHS : chatPaths;
    const notFoundMessage = !isBuilder && mode === UI_MODE.agentMode ? AGENT_CHAT_NOT_FOUND_MESSAGE : CHAT_NOT_FOUND_MESSAGE;
    const openInScope = useCallback((id: string) => openSessionFromRoute(id, scope), [openSessionFromRoute, scope]);
    const verifyInScope = useCallback((id: string) => verifySessionForRoute(id, scope), [verifySessionForRoute, scope]);
    const isOpenSessionInScope = useCallback(
        (id: string): boolean | undefined => {
            if (!isBuilder) return undefined;
            const agentId = cachedSessionAgent(queryClient, id);
            return agentId === undefined ? undefined : agentId === BUILDER_AGENT_NAME;
        },
        [isBuilder, queryClient]
    );
    const redirectsBuilderSessions = useBuilderEnabled() && !isBuilder && mode !== UI_MODE.agentMode;
    const redirectFor = useCallback((id: string): string | null => (redirectsBuilderSessions && cachedSessionAgent(queryClient, id) === BUILDER_AGENT_NAME ? builderSessionPath(id) : null), [redirectsBuilderSessions, queryClient]);
    const syncRef = useRef<SyncState>({ seen: null, pending: null, unopenedRoute: null, activeRoute: undefined, staleOpens: new Set(), openAttempts: 0, latest: null, foreignSession: null });

    useEffect(() => {
        const sync = syncRef.current;
        return () => {
            sync.activeRoute = undefined;
        };
    }, []);

    useEffect(() => {
        syncRouteAndSession(syncRef, {
            routeSessionId,
            sessionId,
            navigationType,
            locationState: location.state,
            navigate,
            paths,
            openSessionFromRoute: openInScope,
            verifySessionForRoute: verifyInScope,
            notFoundMessage,
            handleNewSession,
            addNotification,
            openSessionMayBeForeignOnEntry: isBuilder,
            isOpenSessionInScope,
            redirectFor,
        });
    }, [routeSessionId, sessionId, navigationType, location.state, navigate, paths, openInScope, verifyInScope, notFoundMessage, handleNewSession, addNotification, isBuilder, isOpenSessionInScope, redirectFor]);
}
