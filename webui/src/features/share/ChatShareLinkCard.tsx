// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { ExternalLink, Link2, Loader2, MoreVertical, RefreshCw } from "lucide-react";

import { LINK_ACTIONS_LABEL } from "@/common/share/generalAccess";
import { GeneralAccessSection } from "@/common/share/GeneralAccessSection";
import { ShareCopyButton } from "@/common/share/ShareDialogFooter";
import type { ShareLinkControl } from "@/common/share/types";

import type { ShareGeneralAccess, ShareLink } from "@/types/share";

import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, Tooltip, TooltipContent, TooltipTrigger } from "@/ui";

import { INVITEES_OWN_SNAPSHOTS_STATUS, ORGANIZATION_SNAPSHOT_STATUS, PREVIEW_CHAT_LABEL, PRIVATE_SNAPSHOT_STATUS, UPDATE_SNAPSHOT_LABEL } from "./shareAccess";
import { SnapshotTimeLabel } from "./SnapshotTimeLabel";

interface ChatShareLinkCardProps {
    shareLink: ShareLink | null;
    generalAccess: ShareGeneralAccess;
    status?: string;
    isChangingAccess: boolean;
    canChangeAccess: boolean;
    copy: Omit<ShareLinkControl, "status">;
    isUpdatingSnapshot: boolean;
    showSnapshot: boolean;
    hasInvitees: boolean;
    onChangeAccess: (generalAccess: ShareGeneralAccess) => unknown;
    onUpdateSnapshot: () => void | Promise<void>;
}

interface LinkSnapshot {
    snapshotTime: string;
    isUpToDate: boolean;
}

function UpdateSnapshotButton({ isUpdating, onUpdate }: Readonly<{ isUpdating: boolean; onUpdate: () => void | Promise<void> }>) {
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <Button variant="ghost" size="icon" className="h-8 w-8" aria-label={UPDATE_SNAPSHOT_LABEL} disabled={isUpdating} onClick={onUpdate}>
                    {isUpdating ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
                </Button>
            </TooltipTrigger>
            <TooltipContent>{UPDATE_SNAPSHOT_LABEL}</TooltipContent>
        </Tooltip>
    );
}

function linkStatusEnding(isOrganization: boolean, hasInvitees: boolean): string {
    if (!isOrganization) return ".";
    return hasInvitees ? `. ${INVITEES_OWN_SNAPSHOTS_STATUS}.` : "";
}

function LinkStatus({ status, generalAccess, snapshot, hasInvitees }: Readonly<{ status: string; generalAccess: ShareGeneralAccess; snapshot: LinkSnapshot | null; hasInvitees: boolean }>) {
    const isOrganization = generalAccess === "organization";
    const sentence = isOrganization ? ORGANIZATION_SNAPSHOT_STATUS : PRIVATE_SNAPSHOT_STATUS;
    const ending = linkStatusEnding(isOrganization, hasInvitees);
    return (
        <p className="text-sm text-(--secondary-text-wMain)" data-testid="shareLinkStatus">
            {snapshot ? (
                <>
                    {sentence} <SnapshotTimeLabel iso={snapshot.snapshotTime} className="font-medium text-(--primary-text-wMain)" />
                    {ending}
                </>
            ) : (
                status
            )}
        </p>
    );
}

function LinkActionsMenu({ shareUrl }: Readonly<{ shareUrl: string }>) {
    return (
        <DropdownMenu modal={false}>
            <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" className="h-8 w-8 shrink-0" aria-label={LINK_ACTIONS_LABEL}>
                    <MoreVertical className="h-4 w-4" />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
                <DropdownMenuItem onClick={() => window.open(shareUrl, "_blank", "noopener,noreferrer")}>
                    <ExternalLink className="mr-2 h-4 w-4" />
                    {PREVIEW_CHAT_LABEL}
                </DropdownMenuItem>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

export function ChatShareLinkCard({ shareLink, generalAccess, status, isChangingAccess, canChangeAccess, copy, isUpdatingSnapshot, showSnapshot, hasInvitees, onChangeAccess, onUpdateSnapshot }: Readonly<ChatShareLinkCardProps>) {
    const snapshot = shareLink && showSnapshot ? { snapshotTime: shareLink.snapshotTime, isUpToDate: !shareLink.hasUnsharedMessages } : null;
    return (
        <section aria-labelledby="share-link-card-heading" className="flex flex-col gap-4 rounded-md bg-(--background-w20) p-4" data-testid="shareLinkCard">
            <div className="flex items-start justify-between gap-2">
                <div className="flex min-w-0 flex-col gap-1">
                    <div className="flex items-center gap-2">
                        <Link2 className="h-4 w-4" />
                        <h3 id="share-link-card-heading" className="text-sm font-bold">
                            Sharing Link
                        </h3>
                    </div>
                    {status && <LinkStatus status={status} generalAccess={generalAccess} snapshot={snapshot} hasInvitees={hasInvitees} />}
                </div>
                <div className="flex shrink-0 items-center gap-1">
                    {snapshot && !snapshot.isUpToDate && <UpdateSnapshotButton isUpdating={isUpdatingSnapshot} onUpdate={onUpdateSnapshot} />}
                    {shareLink && generalAccess === "organization" && <LinkActionsMenu shareUrl={shareLink.shareUrl} />}
                </div>
            </div>
            <div className="flex items-center justify-between gap-4">
                {canChangeAccess ? <GeneralAccessSection generalAccess={generalAccess} allowedDomains={shareLink?.allowedDomains} disabled={isChangingAccess} onChange={onChangeAccess} /> : <span />}
                <ShareCopyButton {...copy} />
            </div>
        </section>
    );
}
