// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";

import type { ShareNotify } from "@/common/share/types";

import { ShareButton } from "./ShareButton";
import { ShareChatDialog } from "./ShareChatDialog";

interface SharedChatShareControlProps {
    chatTitle: string;
    ownedSessionId?: string | null;
    onNotify?: ShareNotify;
}

export function SharedChatShareControl({ chatTitle, ownedSessionId, onNotify }: Readonly<SharedChatShareControlProps>) {
    const [open, setOpen] = useState(false);

    if (!ownedSessionId) {
        return null;
    }

    return (
        <>
            <ShareButton sessionId={ownedSessionId} sessionTitle={chatTitle} onClick={() => setOpen(true)} />
            <ShareChatDialog sessionId={ownedSessionId} sessionTitle={chatTitle} open={open} onOpenChange={setOpen} onNotify={onNotify} />
        </>
    );
}
