// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { LucideIcon } from "lucide-react";
import { Check, Link2 } from "lucide-react";

import { Button, Spinner } from "@/ui";

import type { ShareLinkControl } from "./types";

function CopyButtonContent({ label, Icon, isCopying, copied }: Readonly<{ label: string; Icon: LucideIcon; isCopying: boolean; copied: boolean }>) {
    if (copied) {
        return (
            <>
                <Check className="h-4 w-4" />
                Copied
            </>
        );
    }
    return (
        <>
            {isCopying ? <Spinner size="small" variant="muted" /> : <Icon className="h-4 w-4" />}
            {label}
        </>
    );
}

export function ShareDialogFooter({ status, copyLabel, copyIcon = Link2, isCopying = false, disabled = false, copied, onCopy }: Readonly<ShareLinkControl>) {
    return (
        <div className="flex w-full items-center justify-between gap-4">
            <div className="flex min-w-0 flex-col items-start gap-1">
                {status && (
                    <span className="text-sm text-(--secondary-text-wMain)" data-testid="shareFooterStatus">
                        {status}
                    </span>
                )}
            </div>
            <ShareCopyButton copyLabel={copyLabel} copyIcon={copyIcon} isCopying={isCopying} disabled={disabled} copied={copied} onCopy={onCopy} />
        </div>
    );
}

export function ShareCopyButton({ copyLabel, copyIcon = Link2, isCopying = false, disabled = false, copied, onCopy }: Readonly<Omit<ShareLinkControl, "status">>) {
    return (
        <Button variant="outline" onClick={onCopy} disabled={isCopying || disabled} aria-label={copyLabel} className="shrink-0 gap-2">
            <CopyButtonContent label={copyLabel} Icon={copyIcon} isCopying={isCopying} copied={copied} />
        </Button>
    );
}
