// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo, useState } from "react";

import { useAddArtifactShareUsers, useRemoveArtifactShareUsers } from "@/api/artifactShare";
import { useSessionDetail } from "@/api/sessions";

import { useConfigContext } from "@/providers/contexts";

import { COPY_LINK_LABEL, getShareFooterState } from "@/common/share/generalAccess";
import { ShareDialog } from "@/common/share/ShareDialog";
import type { ShareNotify, SharePerson } from "@/common/share/types";

import { formatDateYMD } from "@/utils/format";

import { LifecycleBadge } from "@/ui/lifecycleBadge";
import type { ShareGeneralAccess } from "@/types/share";

import { ConfirmationDialog } from "@/common";

import { ArtifactShareLinkCard } from "./ArtifactShareLinkCard";
import { errorText, useArtifactShareLink } from "./useArtifactShareLink";

const VIEWER_ROLE = "Viewer";
const SHARED_ON_HEADER = "Shared On";
const SHARE_DESCRIPTION = "People you share with see the latest version of this file as a full page.";
const LOAD_FAILED_MESSAGE = "Couldn't load who has access to this file. Close and reopen Share to try again.";
const ORGANIZATION_STILL_OPENS = "Anyone in your organization can still open the link, so they can still view this file.";

const peopleCount = (count: number) => (count === 1 ? "1 person" : `${count} people`);
const removeDescription = (who: string, generalAccess: ShareGeneralAccess) => {
    const description = `${who} will lose access to this file.`;
    return generalAccess === "organization" ? `${description} ${ORGANIZATION_STILL_OPENS}` : description;
};

interface ShareArtifactDialogProps {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    sessionId: string;
    filename: string;
    onNotify?: ShareNotify;
}

export function ShareArtifactDialog({ open, onOpenChange, sessionId, filename, onNotify }: Readonly<ShareArtifactDialogProps>) {
    const { identityServiceType } = useConfigContext();
    const link = useArtifactShareLink({ sessionId, filename, isOpen: open, onNotify });
    const sessionQuery = useSessionDetail(sessionId, { enabled: open });
    const addUsers = useAddArtifactShareUsers();
    const removeUsers = useRemoveArtifactShareUsers();
    const [pendingRemoval, setPendingRemoval] = useState<string | null>(null);

    const shareId = link.shareLink?.id;
    const generalAccess = link.generalAccess;
    const footerState = getShareFooterState(generalAccess, link.invitees.length);
    const ownerEmail = link.shareLink?.owner.email || sessionQuery.data?.ownerEmail || sessionQuery.data?.userId || "";

    const handleAdd = useCallback(
        async (emails: string[]): Promise<boolean> => {
            const activeLink = await link.ensureLink();
            if (!activeLink) return false;
            try {
                await addUsers.mutateAsync({ shareId: activeLink.id, emails });
                onNotify?.(`${peopleCount(emails.length)} added`, "success");
                return true;
            } catch (error) {
                onNotify?.(`Couldn't add people: ${errorText(error)}`, "warning");
                return false;
            }
        },
        [link, addUsers, onNotify]
    );

    const removePeople = useCallback(
        async (emails: string[]) => {
            if (!shareId) return;
            try {
                await removeUsers.mutateAsync({ shareId, emails });
                onNotify?.(emails.length === 1 ? `${emails[0]} removed` : `${peopleCount(emails.length)} removed`, "success");
            } catch (error) {
                onNotify?.(`Couldn't remove people: ${errorText(error)}`, "warning");
            }
        },
        [shareId, removeUsers, onNotify]
    );

    const people = useMemo<SharePerson[]>(
        () =>
            link.invitees.map(user => ({
                email: user.userEmail,
                role: VIEWER_ROLE,
                detail: <span className="text-sm whitespace-nowrap text-(--secondary-text-wMain)">{formatDateYMD(user.addedAt)}</span>,
            })),
        [link.invitees]
    );

    return (
        <ShareDialog
            open={open}
            onOpenChange={onOpenChange}
            resourceName={filename}
            titleBadge={<LifecycleBadge>EXPERIMENTAL</LifecycleBadge>}
            description={SHARE_DESCRIPTION}
            owner={{ email: ownerEmail }}
            people={people}
            isLoadingPeople={link.isLoading}
            peopleError={link.loadFailed ? LOAD_FAILED_MESSAGE : undefined}
            manage={{
                searchPeople: identityServiceType !== null,
                isRemoving: removeUsers.isPending,
                removeFromMenu: true,
                detailHeader: SHARED_ON_HEADER,
                onAdd: handleAdd,
                onRemove: setPendingRemoval,
                onRemoveAll: removePeople,
                removeAllDescription: emails => removeDescription(emails.length === 1 ? emails[0] : peopleCount(emails.length), generalAccess),
            }}
        >
            <ArtifactShareLinkCard
                shareLink={link.shareLink}
                generalAccess={generalAccess}
                status={link.isAccessKnown ? footerState.status : undefined}
                copy={{
                    copyLabel: link.isAccessKnown ? footerState.copyLabel : COPY_LINK_LABEL,
                    isCopying: link.isCopying,
                    disabled: !link.isAccessKnown,
                    copied: link.copied,
                    onCopy: () => link.copyLink(footerState.variant),
                }}
                isChangingAccess={link.isUpdatingGeneralAccess || !link.isAccessKnown}
                canChangeAccess={!link.loadFailed}
                onChangeAccess={link.changeGeneralAccess}
            />
            <ConfirmationDialog
                open={pendingRemoval !== null}
                onOpenChange={isOpen => !isOpen && setPendingRemoval(null)}
                title={`Remove ${pendingRemoval ?? ""}?`}
                description={pendingRemoval ? removeDescription(pendingRemoval, generalAccess) : undefined}
                actionLabels={{ confirm: "Remove" }}
                isLoading={removeUsers.isPending}
                onConfirm={async () => {
                    if (pendingRemoval) await removePeople([pendingRemoval]);
                }}
            />
        </ShareDialog>
    );
}
