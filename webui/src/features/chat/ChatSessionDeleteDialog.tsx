// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";

import { useSessionVolumes } from "@/api/volumes";

import { useIsVolumesEnabled } from "@/hooks/useIsVolumesEnabled";

import { ConfirmationDialog, type ConfirmationDialogProps } from "@/common";

export interface ChatSessionDeleteDialogProps extends Omit<ConfirmationDialogProps, "title" | "content" | "onOpenChange"> {
    sessionId?: string;
    sessionName: string;
    onCancel: () => void;
}

interface ChatVolumeCounts {
    temporary: number;
    attached: number;
}

function useChatVolumeCounts(sessionId: string | undefined): ChatVolumeCounts {
    const volumesEnabled = useIsVolumesEnabled();
    const { data = [] } = useSessionVolumes(volumesEnabled ? sessionId : undefined);
    const temporary = data.filter(volume => volume.expiresAt || volume.ttl).length;
    return { temporary, attached: data.length - temporary };
}

function temporaryVolumesNotice(count: number): string {
    if (count === 1) {
        return "This chat has a temporary volume. It is not deleted now: the cleanup job deletes it when it expires.";
    }
    return `This chat has ${count} temporary volumes. They are not deleted now: the cleanup job deletes them when they expire.`;
}

function attachedVolumesNotice(count: number): string {
    if (count === 1) {
        return "The volume attached to this chat is not deleted with the chat.";
    }
    return `The ${count} volumes attached to this chat are not deleted with the chat.`;
}

export const ChatSessionDeleteDialog = React.memo<ChatSessionDeleteDialogProps>(({ open, onCancel, onConfirm, sessionId, sessionName }) => {
    const volumeCounts = useChatVolumeCounts(open ? sessionId : undefined);
    return (
        <ConfirmationDialog
            open={open}
            onOpenChange={open => !open && onCancel()}
            title="Delete Chat"
            content={
                <>
                    <p>
                        This removes <strong>{sessionName}</strong> and its artifacts from your chats and stops any task still running in it. You can't undo this.
                    </p>
                    {volumeCounts.temporary > 0 && <p className="mt-2">{temporaryVolumesNotice(volumeCounts.temporary)}</p>}
                    {volumeCounts.attached > 0 && <p className="mt-2">{attachedVolumesNotice(volumeCounts.attached)}</p>}
                </>
            }
            actionLabels={{
                confirm: "Delete",
            }}
            onConfirm={onConfirm}
        />
    );
});
