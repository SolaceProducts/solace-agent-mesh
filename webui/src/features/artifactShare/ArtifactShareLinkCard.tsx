// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { ExternalLink, Link2, MoreVertical } from "lucide-react";

import { LINK_ACTIONS_LABEL } from "@/common/share/generalAccess";
import { GeneralAccessSection } from "@/common/share/GeneralAccessSection";
import { ShareCopyButton } from "@/common/share/ShareDialogFooter";
import type { ShareLinkControl } from "@/common/share/types";

import type { ArtifactShare } from "@/types/artifactShare";
import type { ShareGeneralAccess } from "@/types/share";

import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui";

const PREVIEW_ARTIFACT_LABEL = "Preview Artifact";

interface ArtifactShareLinkCardProps {
    shareLink: ArtifactShare | null;
    generalAccess: ShareGeneralAccess;
    status?: string;
    isChangingAccess: boolean;
    canChangeAccess: boolean;
    copy: Omit<ShareLinkControl, "status">;
    onChangeAccess: (generalAccess: ShareGeneralAccess) => unknown;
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
                    {PREVIEW_ARTIFACT_LABEL}
                </DropdownMenuItem>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

export function ArtifactShareLinkCard({ shareLink, generalAccess, status, isChangingAccess, canChangeAccess, copy, onChangeAccess }: Readonly<ArtifactShareLinkCardProps>) {
    return (
        <section aria-labelledby="artifact-share-link-heading" className="flex flex-col gap-4 rounded-md bg-(--background-w20) p-4" data-testid="artifactShareLinkCard">
            <div className="flex items-start justify-between gap-2">
                <div className="flex min-w-0 flex-col gap-1">
                    <div className="flex items-center gap-2">
                        <Link2 className="h-4 w-4" />
                        <h3 id="artifact-share-link-heading" className="text-sm font-bold">
                            Sharing Link
                        </h3>
                    </div>
                    {status && (
                        <p className="text-sm text-(--secondary-text-wMain)" data-testid="artifactShareLinkStatus">
                            {status}
                        </p>
                    )}
                </div>
                {shareLink && generalAccess === "organization" && <LinkActionsMenu shareUrl={shareLink.shareUrl} />}
            </div>
            <div className="flex items-center justify-between gap-4">
                {canChangeAccess ? <GeneralAccessSection generalAccess={generalAccess} allowedDomains={shareLink?.allowedDomains} disabled={isChangingAccess} onChange={onChangeAccess} /> : <span />}
                <ShareCopyButton {...copy} />
            </div>
        </section>
    );
}
