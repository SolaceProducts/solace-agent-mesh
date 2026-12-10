// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useRef } from "react";
import { AlertCircle } from "lucide-react";
import { useDefaultLayout } from "react-resizable-panels";
import { useNavigate } from "react-router-dom";

import { useMarkShareViewed } from "@/api/share";

import { useChatContext } from "@/providers/contexts";
import { SharedChatProvider } from "@/providers/SharedChatProvider";

import { SharedItemUnavailable } from "@/common/share/SharedItemUnavailable";

import { chatSessionPath } from "@/utils/chatRoutes";

import { ChatMessage } from "@/features/chat";
import { SessionHeader } from "@/features/chat/sessionHeader";
import { useSharedSession } from "@/features/share/hooks";
import { SHARE_UNAVAILABLE_MESSAGE, SHARE_UNAVAILABLE_TITLE } from "@/features/share/shareAccess";
import { ownedSessionIdOf, SharedChatFooter, SharedChatStamp } from "@/features/share/SharedChatFooter";
import { SharedChatShareControl } from "@/features/share/SharedChatShareControl";
import { SharedSidePanel } from "@/features/share/SharedSidePanel";

import { PageLayout } from "@/common";
import { Button, CHAT_STYLES, ResizableHandle, ResizablePanel, ResizablePanelGroup, Spinner } from "@/ui";

export function SharedChatViewPage() {
    const shared = useSharedSession();
    const { defaultLayout, onLayoutChanged } = useDefaultLayout({ id: "shared-chat-view-side-panel", panelIds: ["shared-chat-view-messages-panel", "shared-chat-view-side-panel"] });
    const navigate = useNavigate();
    const { mutate: markShareViewed } = useMarkShareViewed();
    const { addNotification } = useChatContext();

    const markedShareIdRef = useRef<string | null>(null);
    const loadedShareId = shared.session ? shared.shareId : null;
    useEffect(() => {
        if (!loadedShareId || markedShareIdRef.current === loadedShareId) return;
        markedShareIdRef.current = loadedShareId;
        markShareViewed(loadedShareId);
    }, [loadedShareId, markShareViewed]);

    if (shared.loading) {
        return (
            <PageLayout className="items-center justify-center">
                <Spinner size="large" variant="primary">
                    <p className="mt-4 text-sm text-(--secondary-text-wMain)">Loading shared chat...</p>
                </Spinner>
            </PageLayout>
        );
    }

    if (shared.isUnavailable) {
        return (
            <PageLayout className="items-center justify-center gap-4 p-8">
                <SharedItemUnavailable title={SHARE_UNAVAILABLE_TITLE} message={SHARE_UNAVAILABLE_MESSAGE} onGoBack={() => shared.navigate("/chat")} goBackLabel="Go to Chat" />
            </PageLayout>
        );
    }

    if (shared.error) {
        return (
            <PageLayout className="items-center justify-center gap-4 p-8">
                <AlertCircle className="h-16 w-16 text-(--error-wMain)" />
                <h1 className="text-2xl font-semibold">Unable to View Shared Chat</h1>
                <p className="max-w-md text-center text-(--secondary-text-wMain)">{shared.error}</p>
                <Button variant="outline" onClick={() => shared.navigate("/chat")}>
                    Go to Chat
                </Button>
            </PageLayout>
        );
    }

    if (!shared.session) {
        return (
            <PageLayout className="items-center justify-center gap-4 p-8">
                <AlertCircle className="h-16 w-16 text-(--secondary-text-wMain)" />
                <h1 className="text-2xl font-semibold">Shared Chat Not Found</h1>
                <p className="text-(--secondary-text-wMain)">This shared chat may have been deleted or the link is invalid.</p>
                <Button variant="outline" onClick={() => shared.navigate("/chat")}>
                    Go to Chat
                </Button>
            </PageLayout>
        );
    }

    const { session } = shared;

    const headerButtons = [<SharedChatStamp key="shared-info" session={session} />, <SharedChatShareControl key="share" chatTitle={session.title} ownedSessionId={ownedSessionIdOf(session)} onNotify={addNotification} />];

    return (
        <SharedChatProvider
            artifacts={shared.convertedArtifacts}
            ragData={shared.ragData}
            sessionId={shared.sessionIdForProvider}
            shareId={shared.shareId || ""}
            previewInviteeId={shared.previewInviteeId}
            onOpenSidePanelTab={shared.handleProviderTabOpen}
            onSetTaskIdInSidePanel={shared.setSelectedTaskId}
            onSwitchSession={sid => navigate(chatSessionPath(sid))}
            onNewSession={() => navigate("/chat", { state: { newChat: true } })}
        >
            <PageLayout className="relative">
                <div>
                    <SessionHeader title={session.title} buttons={headerButtons} />
                </div>

                <div className="flex min-h-0 flex-1">
                    <div className="min-h-0 flex-1 overflow-x-auto">
                        <ResizablePanelGroup orientation="horizontal" id="shared-chat-view-side-panel" defaultLayout={defaultLayout} onLayoutChanged={onLayoutChanged} className="h-full">
                            <ResizablePanel defaultSize={`${shared.isSidePanelCollapsed ? 96 : 70}%`} minSize="50%" id="shared-chat-view-messages-panel">
                                <div className="flex h-full w-full flex-col">
                                    <div className="flex min-h-0 flex-1 flex-col py-6">
                                        <main className="h-full overflow-y-auto px-6">
                                            <div className="mx-auto max-w-3xl space-y-4">
                                                {shared.messages.length === 0 ? (
                                                    <div className="py-12 text-center text-(--secondary-text-wMain)">
                                                        <p>No messages in this shared chat.</p>
                                                    </div>
                                                ) : (
                                                    shared.messages.map((message, index) => {
                                                        const isLastWithTaskId = !!(message.taskId && shared.lastMessageIndexByTaskId.get(message.taskId) === index);
                                                        return (
                                                            <div key={message.metadata?.messageId || `msg-${index}`}>
                                                                <ChatMessage message={message} isLastWithTaskId={isLastWithTaskId} />
                                                            </div>
                                                        );
                                                    })
                                                )}
                                            </div>
                                        </main>

                                        <div style={CHAT_STYLES}>
                                            <SharedChatFooter shared={shared} onNotify={addNotification} />
                                        </div>
                                    </div>
                                </div>
                            </ResizablePanel>

                            <ResizableHandle />

                            <ResizablePanel defaultSize={`${shared.isSidePanelCollapsed ? 4 : 30}%`} minSize={`${shared.isSidePanelCollapsed ? 4 : 20}%`} maxSize={`${shared.isSidePanelCollapsed ? 4 : 50}%`} id="shared-chat-view-side-panel">
                                <SharedSidePanel
                                    isCollapsed={shared.isSidePanelCollapsed}
                                    activeTab={shared.activeSidePanelTab}
                                    onTabChange={shared.setActiveSidePanelTab}
                                    onToggle={shared.toggleSidePanel}
                                    onOpenTab={shared.openSidePanelTab}
                                    hasRagSources={shared.hasRagSources}
                                    handleSharedArtifactDownload={shared.handleSharedArtifactDownload}
                                    session={session}
                                    selectedTaskId={shared.selectedTaskId}
                                    onTaskSelect={shared.setSelectedTaskId}
                                    ragData={shared.ragData}
                                />
                            </ResizablePanel>
                        </ResizablePanelGroup>
                    </div>
                </div>
            </PageLayout>
        </SharedChatProvider>
    );
}
