// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { MessageCircle, Share2 } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { useMarkShareViewed } from "@/api/share";

import { useChatSessionHref } from "@/providers/chat/useChatSessionNavigation";
import { useChatContext, useThemeContext } from "@/providers/contexts";

import type { SharedWithMeItem } from "@/types/share";

import { isActiveSession, isActiveShare, useActiveChatEntry, useRecentChatsViewAllPath, useVisibleRecentEntries } from "@/features/chat/recentChats";
import { MAX_RECENT_CHATS } from "@/features/navigation/constants";

import { ChatRowLink, SessionIcon } from "@/common";
import type { Session } from "@/types";
import { Popover, PopoverContent, PopoverTrigger, Spinner } from "@/ui";
import { cn, hasUnseenShare, resolveAgentSessionRoute, sharedChatPath } from "@/utils";

import { iconStyles, iconWrapperStyles, navButtonStyles } from "./navigationStyles";

const FLYOUT_MAX_ITEMS = 8;
const RECENT_SESSIONS_FETCH_LIMIT_SHARED_WITH_EXPANDED_LIST = MAX_RECENT_CHATS;

const CLOSE_GRACE_MS = 150;

const flyoutSessionButtonStyles = "relative flex w-full cursor-pointer items-center gap-2 px-3 py-2 text-left transition-colors hover:bg-(--darkSurface-bgHover)";

const flyoutSessionButtonActiveStyles = "bg-(--darkSurface-bgActive)";

const flyoutSessionTextStyles = "min-w-0 flex-1 truncate text-sm text-(--darkSurface-textMuted)";

const flyoutSessionTextActiveStyles = "font-bold text-(--darkSurface-text)";

const unseenBarStyles = "absolute top-1/2 left-0.5 h-[24px] w-1 -translate-y-1/2 rounded-sm bg-(--info-wMain)";

export interface RecentChatsFlyoutProps {
    readonly label?: string;
}

export function RecentChatsFlyout({ label = "Recent Chats" }: RecentChatsFlyoutProps) {
    const navigate = useNavigate();
    const { agentSessionRoutes } = useChatContext();
    const { currentTheme } = useThemeContext();
    const isDark = currentTheme === "dark";

    const [open, setOpen] = useState(false);
    const closeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const cancelClose = useCallback(() => {
        if (closeTimerRef.current) {
            clearTimeout(closeTimerRef.current);
            closeTimerRef.current = null;
        }
    }, []);

    const scheduleClose = useCallback(() => {
        cancelClose();
        closeTimerRef.current = setTimeout(() => setOpen(false), CLOSE_GRACE_MS);
    }, [cancelClose]);

    const openNow = useCallback(() => {
        cancelClose();
        setOpen(true);
    }, [cancelClose]);

    useEffect(() => {
        return () => {
            cancelClose();
        };
    }, [cancelClose]);

    const { entries: recentEntries, isLoading, isError } = useVisibleRecentEntries(RECENT_SESSIONS_FETCH_LIMIT_SHARED_WITH_EXPANDED_LIST);
    const sessionHref = useChatSessionHref();
    const activeEntry = useActiveChatEntry();
    const recentChatsViewAllPath = useRecentChatsViewAllPath();
    const markShareViewedMutation = useMarkShareViewed();

    const entries = useMemo(() => recentEntries.slice(0, FLYOUT_MAX_ITEMS), [recentEntries]);

    const closeFlyout = useCallback(() => setOpen(false), []);

    const followSharedLink = useCallback(
        (item: SharedWithMeItem) => {
            setOpen(false);
            markShareViewedMutation.mutate(item.id);
        },
        [markShareViewedMutation]
    );

    const handleIconClick = useCallback(() => {
        setOpen(false);
        navigate(recentChatsViewAllPath);
    }, [navigate, recentChatsViewAllPath]);

    const handleSessionClick = useCallback(
        (session: Session) => {
            const route = resolveAgentSessionRoute(session, agentSessionRoutes);
            setOpen(false);
            if (!route) return;
            window.dispatchEvent(
                new CustomEvent("agent-session-navigate", {
                    detail: { sessionId: session.id, route, agentId: session.agentId, isEphemeralTest: session.isEphemeralTest === true },
                })
            );
        },
        [agentSessionRoutes]
    );

    const renderBody = () => {
        if (isLoading && entries.length === 0) {
            return (
                <div className="flex items-center justify-center px-3 py-4">
                    <Spinner />
                </div>
            );
        }
        if (isError && entries.length === 0) {
            return <div className="flex flex-col items-center px-3 py-4 text-xs text-(--darkSurface-textMuted)">Could not load chats</div>;
        }
        if (entries.length === 0) {
            return (
                <div className="flex flex-col items-center px-3 py-4 text-xs text-(--darkSurface-textMuted)">
                    <MessageCircle className="mb-2 h-6 w-6" />
                    No recent chats
                </div>
            );
        }
        return (
            <ul className="flex flex-col" aria-label={label}>
                {entries.map(entry => {
                    if (entry.kind === "shared") {
                        const { shared } = entry;
                        const isSharedActive = isActiveShare(activeEntry, shared.id);
                        return (
                            <li key={`shared-${shared.id}`}>
                                <ChatRowLink
                                    to={sharedChatPath(shared.id)}
                                    onFollow={() => followSharedLink(shared)}
                                    aria-current={isSharedActive ? "page" : undefined}
                                    className={cn(flyoutSessionButtonStyles, isSharedActive && flyoutSessionButtonActiveStyles)}
                                >
                                    {hasUnseenShare(shared) && <span aria-label="Unseen updates" className={unseenBarStyles} />}
                                    <Share2 className="h-4 w-4 flex-shrink-0 text-(--darkSurface-textMuted)" aria-label="Shared with me" />
                                    <span className={cn(flyoutSessionTextStyles, isSharedActive && flyoutSessionTextActiveStyles)}>{shared.title}</span>
                                </ChatRowLink>
                            </li>
                        );
                    }

                    const { session } = entry;
                    const trimmed = session.name?.trim() ?? "";
                    const displayName = trimmed.length > 0 ? trimmed : "New Chat";
                    const isActive = isActiveSession(activeEntry, session.id);
                    return (
                        <li key={session.id}>
                            <ChatRowLink
                                to={sessionHref(session)}
                                onActivate={() => handleSessionClick(session)}
                                onFollow={closeFlyout}
                                aria-current={isActive ? "page" : undefined}
                                className={cn(flyoutSessionButtonStyles, isActive && flyoutSessionButtonActiveStyles)}
                            >
                                <SessionIcon session={session} className="text-(--darkSurface-textMuted)" />
                                <span className={cn(flyoutSessionTextStyles, isActive && flyoutSessionTextActiveStyles)}>{displayName}</span>
                            </ChatRowLink>
                        </li>
                    );
                })}
            </ul>
        );
    };

    return (
        <Popover open={open} onOpenChange={setOpen}>
            <PopoverTrigger asChild>
                <button type="button" aria-label={label} onClick={handleIconClick} onMouseEnter={openNow} onMouseLeave={scheduleClose} onFocus={openNow} onBlur={scheduleClose} className={navButtonStyles()}>
                    <div className={iconWrapperStyles({ active: false, withMargin: true })}>
                        <MessageCircle className={iconStyles({ active: false })} />
                    </div>
                </button>
            </PopoverTrigger>
            <PopoverContent
                side="right"
                align="start"
                sideOffset={isDark ? 1 : 0}
                alignOffset={-1}
                onMouseEnter={openNow}
                onMouseLeave={scheduleClose}
                onFocusCapture={cancelClose}
                onBlurCapture={scheduleClose}
                onOpenAutoFocus={e => e.preventDefault()}
                onCloseAutoFocus={e => e.preventDefault()}
                className="w-72 rounded-l-none border border-l-0 border-(--secondary-w70) bg-(--darkSurface-bg) py-1 text-(--darkSurface-text)"
            >
                <div className="px-3 py-2">
                    <span className="text-sm font-bold text-(--darkSurface-textMuted)">{label}</span>
                </div>
                {renderBody()}
            </PopoverContent>
        </Popover>
    );
}
