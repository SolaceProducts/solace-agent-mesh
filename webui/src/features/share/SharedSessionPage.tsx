// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { AlertCircle, ArrowLeft } from "lucide-react";
import type { ReactNode } from "react";
import { useDefaultLayout } from "react-resizable-panels";

import { SharedChatProvider } from "@/providers/SharedChatProvider";

import { SharedItemUnavailable } from "@/common/share/SharedItemUnavailable";
import { ToastList } from "@/common/toast/ToastContainer";

import { ChatMessage } from "@/features/chat";
import { SessionHeader } from "@/features/chat/sessionHeader";
import { useSharedSession } from "@/features/share/hooks";
import { SHARE_UNAVAILABLE_MESSAGE, SHARE_UNAVAILABLE_TITLE } from "@/features/share/shareAccess";
import { SharedChatShareControl } from "@/features/share/SharedChatShareControl";
import { ownedSessionIdOf, SharedChatFooter, SharedChatStamp } from "@/features/share/SharedChatFooter";
import { SharedSidePanel } from "@/features/share/SharedSidePanel";
import { useStandaloneToasts } from "@/features/share/useStandaloneToasts";

import { Button, ResizableHandle, ResizablePanel, ResizablePanelGroup, Spinner } from "@/ui";

export function SharedSessionPage() {
    const shared = useSharedSession();
    const { notifications, notify } = useStandaloneToasts();
    const { defaultLayout, onLayoutChanged } = useDefaultLayout({ id: "shared-session-side-panel", panelIds: ["shared-session-messages-panel", "shared-session-side-panel"] });
    const statusPage = sharedSessionStatusPage(shared);
    if (statusPage) {
        return (
            <>
                {statusPage}
                <ToastList notifications={notifications} />
            </>
        );
    }
    if (!shared.session) return null;

    const { session } = shared;
    const ownedSessionId = ownedSessionIdOf(session);
    const panelSizes = sidePanelSizes(shared.isSidePanelCollapsed);

    return (
        <SharedChatProvider
            artifacts={shared.convertedArtifacts}
            ragData={shared.ragData}
            sessionId={shared.sessionIdForProvider}
            shareId={shared.shareId || ""}
            previewInviteeId={shared.previewInviteeId}
            onOpenSidePanelTab={shared.handleProviderTabOpen}
            onSetTaskIdInSidePanel={shared.setSelectedTaskId}
        >
            <div className="flex h-screen flex-col">
                <SessionHeader
                    title={session.title}
                    titleAsHeading
                    showMobileNav={false}
                    leadingAction={
                        <Button variant="ghost" onClick={() => shared.navigate("/")} tooltip="Back" aria-label="Back">
                            <ArrowLeft className="size-5" />
                        </Button>
                    }
                    buttons={[<SharedChatStamp key="stamp" session={session} />, <SharedChatShareControl key="share" chatTitle={session.title} ownedSessionId={ownedSessionId} onNotify={notify} />]}
                />

                <div className="relative min-h-0 flex-1">
                    <ResizablePanelGroup orientation="horizontal" id="shared-session-side-panel" defaultLayout={defaultLayout} onLayoutChanged={onLayoutChanged} className="h-full">
                        <ResizablePanel defaultSize={panelSizes.messages} minSize="50%" id="shared-session-messages-panel">
                            <div className="relative flex h-full flex-col">
                                <main className="min-h-0 flex-1 overflow-y-auto p-6">
                                    <div className="mx-auto max-w-3xl space-y-4">
                                        <SharedMessageList messages={shared.messages} lastMessageIndexByTaskId={shared.lastMessageIndexByTaskId} />
                                    </div>
                                </main>
                                <div className="z-10 flex-shrink-0 px-6 pt-2 pb-4">
                                    <SharedChatFooter shared={shared} onNotify={notify} />
                                </div>
                            </div>
                        </ResizablePanel>

                        <ResizableHandle />

                        <ResizablePanel defaultSize={panelSizes.side} minSize={panelSizes.sideMin} maxSize={panelSizes.sideMax} id="shared-session-side-panel">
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
            <ToastList notifications={notifications} />
        </SharedChatProvider>
    );
}

type SharedMessages = ReturnType<typeof useSharedSession>["messages"];

const COLLAPSED_PANEL_SIZES = { messages: "96%", side: "4%", sideMin: "4%", sideMax: "4%" };
const EXPANDED_PANEL_SIZES = { messages: "70%", side: "30%", sideMin: "20%", sideMax: "50%" };

function sidePanelSizes(collapsed: boolean) {
    return collapsed ? COLLAPSED_PANEL_SIZES : EXPANDED_PANEL_SIZES;
}

function SharedMessageList({ messages, lastMessageIndexByTaskId }: Readonly<{ messages: SharedMessages; lastMessageIndexByTaskId: Map<string, number> }>) {
    if (messages.length === 0) {
        return (
            <div className="py-12 text-center text-(--secondary-text-wMain)">
                <p>No messages in this session.</p>
            </div>
        );
    }
    return messages.map((message, index) => {
        const isLastWithTaskId = !!(message.taskId && lastMessageIndexByTaskId.get(message.taskId) === index);
        return (
            <div key={message.metadata?.messageId || `msg-${index}`}>
                <ChatMessage message={message} isLastWithTaskId={isLastWithTaskId} />
            </div>
        );
    });
}

function sharedSessionStatusPage(shared: ReturnType<typeof useSharedSession>): ReactNode {
    if (shared.loading) {
        return (
            <div className="flex h-screen items-center justify-center">
                <Spinner size="large" variant="primary">
                    <p className="mt-4 text-sm text-(--secondary-text-wMain)">Loading shared session...</p>
                </Spinner>
            </div>
        );
    }

    if (shared.isUnavailable) {
        return (
            <div className="flex h-screen flex-col items-center justify-center gap-4 p-8">
                <SharedItemUnavailable title={SHARE_UNAVAILABLE_TITLE} message={SHARE_UNAVAILABLE_MESSAGE} onGoBack={() => shared.navigate("/")} goBackLabel="Go Home" />
            </div>
        );
    }

    if (shared.error) {
        return (
            <div className="flex h-screen flex-col items-center justify-center gap-4 p-8">
                <AlertCircle className="h-16 w-16 text-(--error-wMain)" />
                <h1 className="text-2xl font-semibold">Unable to View Shared Session</h1>
                <p className="max-w-md text-center text-(--secondary-text-wMain)">{shared.error}</p>
                <Button variant="outline" onClick={() => shared.navigate("/")}>
                    Go Home
                </Button>
            </div>
        );
    }

    if (!shared.session) {
        return (
            <div className="flex h-screen flex-col items-center justify-center gap-4 p-8">
                <AlertCircle className="h-16 w-16 text-(--secondary-text-wMain)" />
                <h1 className="text-2xl font-semibold">Shared Session Not Found</h1>
                <p className="text-(--secondary-text-wMain)">This shared session may have been deleted or the link is invalid.</p>
                <Button variant="outline" onClick={() => shared.navigate("/")}>
                    Go Home
                </Button>
            </div>
        );
    }
    return null;
}
