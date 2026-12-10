// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Info, Loader2, MessageCircle, UserLock } from "lucide-react";

import type { ShareNotify } from "@/common/share/types";

import { chatSessionPath } from "@/utils/chatRoutes";

import { formatDateYMD, useSharedSession } from "@/features/share/hooks";
import { SharedOwnerPreviewBanner } from "@/features/share/SharedOwnerPreviewBanner";
import { SharedSnapshotViewerNote } from "@/features/share/SharedSnapshotViewerNote";
import { SnapshotTimeLabel } from "@/features/share/SnapshotTimeLabel";

import { Button, Tooltip, TooltipContent, TooltipTrigger } from "@/ui";

type SharedSessionState = ReturnType<typeof useSharedSession>;
type SharedSession = NonNullable<SharedSessionState["session"]>;

export function ownedSessionIdOf(session: SharedSession): string | null {
    return session.isOwner ? (session.sessionId ?? null) : null;
}

export function SharedChatFooter({ shared, onNotify }: Readonly<{ shared: SharedSessionState; onNotify?: ShareNotify }>) {
    const { session } = shared;
    if (!session) return null;
    const ownedSessionId = ownedSessionIdOf(session);
    if (!ownedSessionId) {
        return <SharedReadOnlyBar snapshotTime={session.snapshotTime} isForking={shared.isForking} onFork={shared.handleForkChat} />;
    }
    return (
        <div className="mx-auto max-w-3xl">
            <SharedOwnerPreviewBanner
                shareId={shared.shareId || session.id}
                snapshotTime={session.snapshotTime}
                hasUnsharedMessages={session.hasUnsharedMessages ?? false}
                previewOfEmail={session.previewOf?.userEmail}
                generalAccess={session.generalAccess}
                onGoToChat={() => shared.navigate(chatSessionPath(ownedSessionId))}
                onNotify={onNotify}
            />
        </div>
    );
}

const UNKNOWN_SHARER = "Unknown";

function sharerLabelOf(session: SharedSession): string {
    if (session.isOwner) return "you";
    return session.ownerEmail || UNKNOWN_SHARER;
}

function SharerIcon({ session }: Readonly<{ session: SharedSession }>) {
    const sharer = sharerLabelOf(session);
    return (
        <Tooltip>
            <TooltipTrigger type="button" className="inline-flex cursor-default">
                <UserLock role="img" aria-label={`Shared by ${sharer}`} className="h-4 w-4 text-(--secondary-wMain)" />
            </TooltipTrigger>
            <TooltipContent>
                Shared by <span className="font-bold">{sharer}</span>
            </TooltipContent>
        </Tooltip>
    );
}

function RoleLabel({ isOwner }: Readonly<{ isOwner: boolean }>) {
    const role = isOwner ? "Owner" : "Viewer";
    const description = isOwner ? "You own this chat" : "You are a viewer of this chat";
    return (
        <Tooltip>
            <TooltipTrigger type="button" className="cursor-default">
                {role}
                <span className="sr-only"> ({description})</span>
            </TooltipTrigger>
            <TooltipContent>
                {isOwner ? (
                    <>
                        You <span className="font-bold">own</span> this chat
                    </>
                ) : (
                    <>
                        You are a <span className="font-bold">viewer</span> of this chat
                    </>
                )}
            </TooltipContent>
        </Tooltip>
    );
}

export function SharedChatStamp({ session }: Readonly<{ session: SharedSession }>) {
    return (
        <div className="flex items-center gap-2 text-sm text-(--secondary-text-wMain)">
            <SharerIcon session={session} />
            <RoleLabel isOwner={session.isOwner ?? false} />
            <div className="h-4 w-px bg-(--secondary-w40)" />
            {session.snapshotTime ? (
                <span>
                    Snapshot from <SnapshotTimeLabel iso={session.snapshotTime} className="font-bold" />
                </span>
            ) : (
                <span>
                    Shared by <span className="font-bold">{session.ownerEmail || UNKNOWN_SHARER}</span> on <span className="font-bold">{formatDateYMD(session.createdAt)}</span>
                </span>
            )}
        </div>
    );
}

function SharedReadOnlyBar({ snapshotTime, isForking, onFork }: Readonly<{ snapshotTime?: string | null; isForking: boolean; onFork: () => void }>) {
    return (
        <div className="mx-auto flex max-w-3xl items-center gap-3 rounded-lg border border-(--secondary-w20) bg-(--background-w20) px-4 py-3 shadow-sm">
            <Info className="h-5 w-5 flex-shrink-0 text-(--secondary-text-wMain)" />
            <div className="flex flex-col gap-0.5">
                <span className="text-sm text-(--secondary-text-wMain)">This chat is read-only. To build off of it, continue a new conversation.</span>
                {snapshotTime && <SharedSnapshotViewerNote snapshotTime={snapshotTime} />}
            </div>
            <Button variant="outline" size="sm" onClick={onFork} disabled={isForking} className="ml-auto flex-shrink-0">
                {isForking ? <Loader2 className="mr-2 h-4 w-4 animate-spin" /> : <MessageCircle className="mr-2 h-4 w-4" />}
                Continue in New Chat
            </Button>
        </div>
    );
}
