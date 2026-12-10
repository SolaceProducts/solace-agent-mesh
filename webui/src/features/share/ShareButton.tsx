// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Share2 } from "lucide-react";

import type { ShareScope } from "@/types/share";

import { Button } from "@/ui";

interface ShareButtonProps {
    sessionId: string;
    sessionTitle: string;
    sessionUpdatedTime?: string;
    shareScope?: ShareScope | null;
    className?: string;
    onClick?: () => void;
}

const SHARE_BUTTON_HINTS: Record<ShareScope, string> = {
    private: "Only you can see this chat. Share it",
    organization: "Anyone in your organization can view. Manage sharing",
    invited: "Shared with specific people. Manage sharing",
};

const UNKNOWN_SCOPE_HINT = "Share this chat";

export function ShareButton({ className, onClick, shareScope = null }: Readonly<ShareButtonProps>) {
    return (
        <Button variant="ghost" size="sm" onClick={onClick} className={className} title={shareScope ? SHARE_BUTTON_HINTS[shareScope] : UNKNOWN_SCOPE_HINT}>
            <Share2 className="h-4 w-4" />
            <span className="ml-2 hidden sm:inline">Share</span>
        </Button>
    );
}
