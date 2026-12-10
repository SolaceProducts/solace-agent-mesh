// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useDefaultLayout } from "react-resizable-panels";
import { useLocation, useNavigate } from "react-router-dom";

import { api } from "@/api/client";

import { useChatPaths } from "@/providers/chat/useChatPaths";
import { UI_MODE, useChatContext, useProjectContext, useUIModeContext } from "@/providers/contexts";

import { FADE_OUT_DURATION_MS, SLIDE_OUT_DURATION_MS } from "@/hooks/useTurnDividerAnimation";

import type { ChatMessageListRef } from "@/ui/chat/chat-message-list";
import type { CollaborativeUser } from "@/types/collaboration";

import { CHAT_SIDE_PANEL_ID, SIDE_PANEL_COLLAPSED_SIZE, SIDE_PANEL_SIZES, useChatAgents, useChatSharing, useChatSidePanelSizing, useInlineTimelineActive, useSessionRoute, useTitleAnimation } from "@/features/chat/hooks";
import { PendingChatRequests } from "@/features/notifications/PendingChatRequests";
import { usePendingChatRequests } from "@/features/notifications/usePendingChatRequests";

import { LoadingMessageRow, PageLayout } from "@/common";
import { useIsAutoTitleGenerationEnabled, useIsChatSharingEnabled, useIsMobile, usePinnedAgentResolution, useTurnDividerAnimation } from "@/hooks";
import type { Session } from "@/types";
import { CHAT_STYLES, ChatMessageList, ResizableHandle, ResizablePanel, ResizablePanelGroup, Sheet, SheetContent, SheetTitle } from "@/ui";
import { cn } from "@/utils";

import { BudgetStatusBanner } from "./BudgetStatusBanner";
import { ChatInputArea } from "./ChatInputArea";
import { ChatMessage } from "./ChatMessage";
import { buildCollaborativeUsers, buildShareNotifications, chatBodyState, computeHeaderButtons, computeShareNotificationInsertions, headerLeadingAction, RecentChatsDrawer, recentChatsOffsetClass, type ShareNotification } from "./ChatPage.helpers";
import { ChatSidePanel } from "./ChatSidePanel";
import { SessionHeader, useSessionHeaderActions, useSessionSchedule } from "./sessionHeader";
import { ShareNotificationMessage } from "./ShareNotificationMessage";

const COLLAPSED_STYLE = { height: 0, overflow: "hidden" } as const;
const NO_OVERFLOW_ANCHOR_STYLE = { overflowAnchor: "none" } as const;
const OVERFLOW_ANCHOR_AUTO_STYLE = { overflowAnchor: "auto" } as const;
const CHAT_PANEL_SIZES = {
    default: 50,
    min: 30,
    max: 96,
};

const CHAT_PANEL_GROUP_ID = "chat-side-panel";

export function ChatPage() {
    const queryClient = useQueryClient();
    const { mode, pinnedAgentName, showRecentChatsPanel } = useUIModeContext();
    const { activeProject } = useProjectContext();
    const autoTitleGenerationEnabled = useIsAutoTitleGenerationEnabled();
    const chatSharingEnabled = useIsChatSharingEnabled();
    const isMobile = useIsMobile();
    const location = useLocation();
    const navigate = useNavigate();
    const chatPaths = useChatPaths();
    const { isLoading: isLoadingAgents, isRefetching, isError: hasAgentsError, refetch } = useChatAgents();
    const {
        agents,
        sessionId,
        sessionName,
        messages,
        isSidePanelCollapsed,
        setIsSidePanelCollapsed,
        isResponding,
        isLoadingSession,
        currentTaskId,
        isCollaborativeSession,
        currentUserEmail,
        sessionOwnerName,
        sessionOwnerEmail,
        handleNewSession,
        turnDividerIndex,
        selectedAgentName,
    } = useChatContext();

    useSessionRoute();

    const [isMobileSidePanelOpen, setIsMobileSidePanelOpen] = useState(false);
    const openMobileSidePanel = useCallback(() => setIsMobileSidePanelOpen(true), []);
    const { chatSidePanelRef, isSidePanelTransitioning, handleSidepanelToggle, handleSidepanelResize, handlePanelLayoutChange } = useChatSidePanelSizing({
        isMobile,
        isSidePanelCollapsed,
        setIsSidePanelCollapsed,
        openMobileSidePanel,
    });
    const [isForkingChat, setIsForkingChat] = useState(false);
    const [shareNotifications, setShareNotifications] = useState<ShareNotification[]>([]);
    const [sharedEditorUsers, setSharedEditorUsers] = useState<CollaborativeUser[]>([]);

    useEffect(() => {
        const handleShareUpdated = (event: Event) => {
            const detail = (event as CustomEvent).detail;
            if (detail?.sessionId === sessionId) {
                queryClient.invalidateQueries({ queryKey: ["shares"] });
            }
        };
        window.addEventListener("share-updated", handleShareUpdated);
        return () => window.removeEventListener("share-updated", handleShareUpdated);
    }, [sessionId, queryClient]);

    const handleForkCollaborativeChat = useCallback(async () => {
        if (!sessionId || isForkingChat) return;
        setIsForkingChat(true);
        try {
            const response = await api.webui.post(`/api/v1/sessions/${sessionId}/fork`);
            const newSessionId = response?.sessionId || response?.session_id || response?.data?.sessionId || response?.data?.session_id;
            if (newSessionId) {
                window.dispatchEvent(new CustomEvent("new-chat-session"));
                navigate(chatPaths.session(newSessionId));
            }
        } catch (error) {
            console.error("Failed to fork chat:", error);
        } finally {
            setIsForkingChat(false);
        }
    }, [sessionId, isForkingChat, navigate, chatPaths]);

    const collaborativeTimestampRef = useRef<number>(Date.now());
    const prevIsCollaborativeRef = useRef(isCollaborativeSession);
    useEffect(() => {
        if (isCollaborativeSession && !prevIsCollaborativeRef.current) {
            collaborativeTimestampRef.current = Date.now();
        }
        prevIsCollaborativeRef.current = isCollaborativeSession;
    }, [isCollaborativeSession]);
    const collaborativeTimestamp = collaborativeTimestampRef.current;

    const chatMessageListRef = useRef<ChatMessageListRef>(null);

    const taskToSessionRef = useRef<Map<string, string>>(new Map());
    const [taskMapVersion, setTaskMapVersion] = useState(0);

    const { hasDivider, isHistoryCollapsed, isExitingHistory, newTurnAnchorRef, collapsedUpToIndex } = useTurnDividerAnimation({
        turnDividerIndex,
        messagesLength: messages.length,
        sessionId,
        chatMessageListRef,
    });
    const dividerIdx = hasDivider && turnDividerIndex !== null ? turnDividerIndex : 0;
    const collapseIdx = collapsedUpToIndex ?? 0;
    const prevTurnRef = useRef<HTMLDivElement>(null);
    const [prevTurnHeight, setPrevTurnHeight] = useState(0);
    useEffect(() => {
        if (isExitingHistory && prevTurnRef.current) {
            setPrevTurnHeight(prevTurnRef.current.offsetHeight);
        } else if (!isExitingHistory) {
            setPrevTurnHeight(0);
        }
    }, [isExitingHistory]);

    const { shareUsers, shareScope } = useChatSharing(sessionId, isCollaborativeSession);

    useEffect(() => {
        if (isCollaborativeSession || !sessionId || shareUsers.length === 0) {
            setShareNotifications([]);
            setSharedEditorUsers([]);
            return;
        }
        const { notifications, editorUsers } = buildShareNotifications(shareUsers);
        setShareNotifications(notifications);
        setSharedEditorUsers(editorUsers);
    }, [sessionId, isCollaborativeSession, shareUsers]);

    useEffect(() => {
        if (currentTaskId && !taskToSessionRef.current.has(currentTaskId)) {
            taskToSessionRef.current.set(currentTaskId, sessionId);
            setTaskMapVersion(v => v + 1);
        }
    }, [currentTaskId, sessionId]);

    const respondingSessionId = useMemo(() => {
        if (!currentTaskId) return null;
        return taskToSessionRef.current.get(currentTaskId) || null;
        // eslint-disable-next-line react-hooks/exhaustive-deps
    }, [currentTaskId, taskMapVersion]);

    const { defaultLayout, onLayoutChanged } = useDefaultLayout({ id: CHAT_PANEL_GROUP_ID, panelIds: isMobile ? ["chat-panel"] : ["chat-panel", "chat-side-panel"] });

    const rawPageTitle = useMemo(() => {
        return sessionName || "New Chat";
    }, [sessionName]);

    const { text: pageTitle, isAnimating: isTitleAnimating, isGenerating: isTitleGenerating } = useTitleAnimation(rawPageTitle, sessionId);

    const isWaitingForTitle = useMemo(() => {
        if (!autoTitleGenerationEnabled) {
            return false;
        }
        const isNewChat = !sessionName || sessionName === "New Chat";
        const isThisSessionResponding = respondingSessionId === sessionId;
        return (isNewChat && isThisSessionResponding) || isTitleGenerating;
    }, [sessionName, sessionId, respondingSessionId, isTitleGenerating, autoTitleGenerationEnabled]);

    const titleAnimationClass = useMemo(() => {
        if (!autoTitleGenerationEnabled) {
            return "opacity-100";
        }
        if (isWaitingForTitle) {
            return "animate-pulse-slow";
        }
        if (isTitleAnimating) {
            return "animate-pulse opacity-50";
        }
        return "opacity-100";
    }, [isWaitingForTitle, isTitleAnimating, autoTitleGenerationEnabled]);

    const collaborativeUsers = useMemo<CollaborativeUser[]>(() => {
        if (!isCollaborativeSession) return [];
        return buildCollaborativeUsers(messages, sessionOwnerEmail, sessionOwnerName);
    }, [isCollaborativeSession, messages, sessionOwnerEmail, sessionOwnerName]);

    const shareNotificationInsertions = useMemo(() => {
        if (shareNotifications.length === 0 || isCollaborativeSession || messages.length === 0) {
            return [];
        }
        return computeShareNotificationInsertions(shareNotifications, messages);
    }, [shareNotifications, isCollaborativeSession, messages]);

    const renderShareNotifications = useCallback(
        (index: number) =>
            shareNotificationInsertions
                .filter(n => n.insertAfterIndex === index)
                .map((notification, nIdx) =>
                    notification.variant === "role-changed" ? (
                        <ShareNotificationMessage
                            key={`share-notif-${notification.timestamp}-${nIdx}`}
                            variant="role-changed"
                            sharedWith={notification.names}
                            fromAccessLevel={notification.fromAccessLevel}
                            toAccessLevel={notification.toAccessLevel}
                            timestamp={notification.timestamp}
                        />
                    ) : (
                        <ShareNotificationMessage key={`share-notif-${notification.timestamp}-${nIdx}`} variant="shared-with-users" sharedWith={notification.names} accessLevel={notification.accessLevel} timestamp={notification.timestamp} />
                    )
                ),
        [shareNotificationInsertions]
    );

    const lastMessageIndexByTaskId = useMemo(() => {
        const map = new Map<string, number>();
        messages.forEach((message, index) => {
            if (message.taskId) {
                map.set(message.taskId, index);
            }
        });
        return map;
    }, [messages]);

    const liveRequestIds = useMemo(() => new Set(messages.flatMap(m => (m.userInputRequest ? [m.userInputRequest.requestId] : []))), [messages]);
    const chatRequests = usePendingChatRequests(sessionId, liveRequestIds);
    const hasChatRequests = chatRequests.waiting.length > 0 || chatRequests.answered.length > 0;

    const isWelcomeState = useMemo(() => {
        if (hasChatRequests) return false;
        if (messages.length === 0) return true;
        if (messages.length === 1 && !messages[0].isUser && messages[0].metadata?.sessionId === "") return true;
        return false;
    }, [messages, hasChatRequests]);

    const isAgentMode = mode === UI_MODE.agentMode;
    const noAgentSpecified = isAgentMode && !pinnedAgentName && messages.length === 0;
    const isAwaitingPinnedAgent = isAgentMode && !!pinnedAgentName && messages.length === 0 && !selectedAgentName;
    const { timedOut: pinnedAgentTimedOut } = usePinnedAgentResolution(isAwaitingPinnedAgent, pinnedAgentName);

    const inlineTimelineActive = useInlineTimelineActive(messages);

    const [isRecentChatsOpen, setIsRecentChatsOpen] = useState(false);
    const drawerOffsetClass = recentChatsOffsetClass(showRecentChatsPanel && isRecentChatsOpen);

    useEffect(() => {
        const state = location.state as { newChat?: boolean } | null;
        if (!state?.newChat) return;

        handleNewSession();
        navigate(location.pathname, { replace: true, state: {} });
    }, [location.state, location.pathname, navigate, handleNewSession]);

    const { schedule, scheduledTaskId, scheduledTaskName } = useSessionSchedule(sessionId);

    const currentSessionForMenu = useMemo<Session>(
        () => ({
            id: sessionId ?? "",
            name: sessionName ?? null,
            createdAt: "",
            updatedAt: "",
            project: activeProject ? { id: activeProject.id, name: activeProject.name } : null,
            scheduledTaskId,
            scheduledTaskName,
        }),
        [sessionId, sessionName, activeProject, scheduledTaskId, scheduledTaskName]
    );

    const sessionHeaderActions = useSessionHeaderActions(sessionId ? currentSessionForMenu : null);

    const headerButtons = computeHeaderButtons({
        chatSharingEnabled,
        sessionId: sessionId ?? null,
        sessionName: sessionName ?? null,
        isCollaborativeSession,
        collaborativeUsers,
        sharedEditorUsers,
        currentUserEmail,
        isForkingChat,
        isMobile,
        handleForkCollaborativeChat,
        onShare: sessionHeaderActions.share,
        shareScope,
        setIsMobileSidePanelOpen,
    });

    return (
        <PageLayout className="relative">
            <RecentChatsDrawer show={showRecentChatsPanel} open={isRecentChatsOpen} />
            <div className={cn("transition-all duration-300", drawerOffsetClass)}>
                <SessionHeader
                    title={pageTitle}
                    titleClassName={titleAnimationClass}
                    rename={sessionHeaderActions.rename}
                    project={activeProject}
                    schedule={schedule}
                    leadingAction={headerLeadingAction({ showRecentChatsPanel, onToggleRecentChats: () => setIsRecentChatsOpen(open => !open) })}
                    buttons={headerButtons}
                    menu={sessionHeaderActions.menu}
                />
                <BudgetStatusBanner />
            </div>
            <div className={cn("flex min-h-0 min-w-0 flex-1 transition-all duration-300", drawerOffsetClass)}>
                <div data-testid="chat-content-area" className="min-h-0 min-w-0 flex-1 overflow-x-auto transition-all duration-300">
                    <ResizablePanelGroup
                        orientation="horizontal"
                        id={CHAT_PANEL_GROUP_ID}
                        defaultLayout={defaultLayout}
                        onLayoutChange={handlePanelLayoutChange}
                        onLayoutChanged={onLayoutChanged}
                        className={isSidePanelTransitioning ? "h-full [&>[data-panel]]:transition-[flex-grow] [&>[data-panel]]:duration-300 [&>[data-panel]]:ease-in-out" : "h-full"}
                    >
                        <ResizablePanel defaultSize={`${CHAT_PANEL_SIZES.default}%`} minSize={`${CHAT_PANEL_SIZES.min}%`} maxSize={`${CHAT_PANEL_SIZES.max}%`} id="chat-panel">
                            <div className="flex h-full w-full min-w-0 flex-col">
                                <div className="flex min-h-0 min-w-0 flex-1 flex-col py-6">
                                    {chatBodyState({
                                        isLoadingSession,
                                        noAgentSpecified,
                                        isAwaitingPinnedAgent,
                                        pinnedAgentTimedOut,
                                        isWelcomeState,
                                        isResponding,
                                        isLoadingAgents,
                                        hasAgentsError,
                                        agents,
                                        selectedAgentName,
                                        agentsRefetch: { refetch, isRefetching },
                                    }) ?? (
                                        <>
                                            <ChatMessageList className="text-base" ref={chatMessageListRef}>
                                                {hasDivider && (
                                                    <div style={isHistoryCollapsed ? COLLAPSED_STYLE : undefined}>
                                                        {isCollaborativeSession && (
                                                            <ShareNotificationMessage variant="shared-with-users" sharedBy={sessionOwnerName || "Someone"} sharedWith={["you"]} accessLevel="editor" timestamp={collaborativeTimestamp} />
                                                        )}
                                                        {messages.slice(0, collapseIdx).map((message, index) => {
                                                            const isLastWithTaskId = !!(message.taskId && lastMessageIndexByTaskId.get(message.taskId) === index);
                                                            const messageKey = message.metadata?.messageId || `temp-${index}`;
                                                            return (
                                                                <div key={messageKey} style={NO_OVERFLOW_ANCHOR_STYLE}>
                                                                    <ChatMessage message={message} isLastWithTaskId={isLastWithTaskId} isStreaming={false} />
                                                                    {renderShareNotifications(index)}
                                                                </div>
                                                            );
                                                        })}
                                                    </div>
                                                )}
                                                {hasDivider && collapseIdx < dividerIdx && (
                                                    <div
                                                        ref={prevTurnRef}
                                                        style={{
                                                            marginTop: isExitingHistory && prevTurnHeight > 0 ? `-${prevTurnHeight}px` : 0,
                                                            opacity: isExitingHistory ? 0 : 1,
                                                            transition: isExitingHistory ? `margin-top ${SLIDE_OUT_DURATION_MS}ms ease-out, opacity ${FADE_OUT_DURATION_MS}ms ease-in` : undefined,
                                                            overflow: "hidden",
                                                        }}
                                                    >
                                                        {messages.slice(collapseIdx, dividerIdx).map((message, i) => {
                                                            const index = i + collapseIdx;
                                                            const isLastWithTaskId = !!(message.taskId && lastMessageIndexByTaskId.get(message.taskId) === index);
                                                            const messageKey = message.metadata?.messageId || `temp-${index}`;
                                                            return (
                                                                <div key={messageKey}>
                                                                    <ChatMessage message={message} isLastWithTaskId={isLastWithTaskId} isStreaming={false} />
                                                                    {renderShareNotifications(index)}
                                                                </div>
                                                            );
                                                        })}
                                                    </div>
                                                )}
                                                {(hasDivider ? messages.slice(dividerIdx) : messages).map((message, i) => {
                                                    const index = hasDivider ? i + dividerIdx : i;
                                                    const isLastWithTaskId = !!(message.taskId && lastMessageIndexByTaskId.get(message.taskId) === index);
                                                    const messageKey = message.metadata?.messageId || `temp-${index}`;
                                                    const isLastMessage = index === messages.length - 1;
                                                    const shouldStream = isLastMessage && isResponding && !message.isUser;
                                                    const isNewTurnStart = hasDivider && i === 0;

                                                    const showCollabBannerInNewSection = isCollaborativeSession && i === 0 && (!hasDivider || isHistoryCollapsed || isExitingHistory);

                                                    return (
                                                        <div key={messageKey} ref={isNewTurnStart ? newTurnAnchorRef : undefined} style={isNewTurnStart ? OVERFLOW_ANCHOR_AUTO_STYLE : undefined}>
                                                            {showCollabBannerInNewSection && (
                                                                <ShareNotificationMessage variant="shared-with-users" sharedBy={sessionOwnerName || "Someone"} sharedWith={["you"]} accessLevel="editor" timestamp={collaborativeTimestamp} />
                                                            )}
                                                            <div>
                                                                <ChatMessage message={message} isLastWithTaskId={isLastWithTaskId} isStreaming={shouldStream} />
                                                            </div>
                                                            {renderShareNotifications(index)}
                                                        </div>
                                                    );
                                                })}
                                                <PendingChatRequests {...chatRequests} />
                                                {isResponding && !inlineTimelineActive && <LoadingMessageRow />}
                                            </ChatMessageList>
                                            <div className="shrink-0" style={CHAT_STYLES}>
                                                <ChatInputArea agents={agents} scrollToBottom={chatMessageListRef.current?.scrollToBottom} autoFocus />
                                            </div>
                                        </>
                                    )}
                                </div>
                            </div>
                        </ResizablePanel>
                        {!isMobile && (
                            <>
                                <ResizableHandle />
                                <ResizablePanel
                                    panelRef={chatSidePanelRef}
                                    defaultSize={`${SIDE_PANEL_SIZES.default}%`}
                                    minSize={`${SIDE_PANEL_SIZES.min}%`}
                                    maxSize={`${SIDE_PANEL_SIZES.max}%`}
                                    collapsedSize={`${SIDE_PANEL_COLLAPSED_SIZE}%`}
                                    collapsible={true}
                                    onResize={handleSidepanelResize}
                                    id={CHAT_SIDE_PANEL_ID}
                                >
                                    <div className="h-full" data-testid="chatSidePanel">
                                        <ChatSidePanel onCollapsedToggle={handleSidepanelToggle} isSidePanelCollapsed={isSidePanelCollapsed} setIsSidePanelCollapsed={setIsSidePanelCollapsed} />
                                    </div>
                                </ResizablePanel>
                            </>
                        )}
                    </ResizablePanelGroup>
                </div>
            </div>
            <Sheet open={isMobile && isMobileSidePanelOpen} onOpenChange={setIsMobileSidePanelOpen}>
                <SheetContent side="right" showClose={false} className="w-screen max-w-none border-l-0 p-0 sm:max-w-none">
                    <SheetTitle className="sr-only">Activity panel</SheetTitle>
                    <ChatSidePanel
                        onCollapsedToggle={() => setIsMobileSidePanelOpen(false)}
                        isSidePanelCollapsed={false}
                        setIsSidePanelCollapsed={collapsed => {
                            if (collapsed) setIsMobileSidePanelOpen(false);
                        }}
                    />
                </SheetContent>
            </Sheet>
        </PageLayout>
    );
}
