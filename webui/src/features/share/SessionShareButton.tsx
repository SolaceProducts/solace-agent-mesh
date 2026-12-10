// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useSessionShareScope } from "@/api/share";

import { openShareSessionDialog, useIsChatSharingEnabled } from "@/hooks";

import { ShareButton } from "./ShareButton";

interface SessionShareButtonProps {
    sessionId: string | null;
    sessionTitle: string;
    className?: string;
}

export function SessionShareButton({ sessionId, sessionTitle, className }: Readonly<SessionShareButtonProps>) {
    const chatSharingEnabled = useIsChatSharingEnabled();
    const shareable = chatSharingEnabled && !!sessionId;
    const { data: shareScope } = useSessionShareScope(shareable ? sessionId : "");

    if (!shareable) return null;

    const openDialog = () => openShareSessionDialog({ id: sessionId, name: sessionTitle, createdAt: "", updatedAt: "" });
    return <ShareButton sessionId={sessionId} sessionTitle={sessionTitle} shareScope={shareScope} onClick={openDialog} className={className} />;
}
