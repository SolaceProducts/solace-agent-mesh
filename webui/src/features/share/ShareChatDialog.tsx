// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo, useState } from "react";
import { ExternalLink } from "lucide-react";

import { useSessionDetail } from "@/api/sessions";
import { PREVIEW_INVITEE_PARAM, useAddShareUsers, useDeleteShareUsers, useUpdateShareSnapshot } from "@/api/share";

import { useConfigContext } from "@/providers/contexts";

import { COPY_LINK_LABEL, getShareFooterState } from "@/common/share/generalAccess";
import { ShareDialog } from "@/common/share/ShareDialog";
import type { ShareNotify, SharePerson } from "@/common/share/types";

import type { ShareGeneralAccess } from "@/types/share";

import { ConfirmationDialog } from "@/common";

import { ChatShareLinkCard } from "./ChatShareLinkCard";
import { chatRoleLabel, isChatEditor, LIVE_CHAT_DETAIL, PREVIEW_CHAT_LABEL, SHARE_CHAT_DESCRIPTION, SNAPSHOT_FROM_HEADER } from "./shareAccess";
import { SnapshotFromCell } from "./SnapshotFromCell";
import { useChatShareLink } from "./useChatShareLink";

const VIEWER_ACCESS_LEVEL = "resource_viewer";

interface ShareChatDialogProps {
    sessionId: string;
    sessionTitle: string;
    open: boolean;
    onOpenChange: (open: boolean) => void;
    onNotify?: ShareNotify;
    autoFocusAddPeople?: boolean;
}

const SHARE_PEOPLE_LOAD_FAILED_MESSAGE = "Couldn't load who has access to this chat. Close and reopen Share to try again.";

const errorText = (error: unknown) => (error instanceof Error && error.message ? error.message : "unknown error");
const removeEditorDescription = (email: string) => `${email} currently sees this chat as it continues. If you add them again later, they'll see a snapshot from that time.`;
const removeViewerDescription = (email: string) => `${email} currently sees a snapshot of this chat. If you add them again later, they'll see the snapshot from that time, which may include newer messages if you've continued the chat.`;

const REMOVE_LATER_SNAPSHOT = "If you add them again later, they'll see a snapshot from that time";
const NEWER_MESSAGES = "which may include newer messages if you've continued the chat.";
const removeEveryoneDescription = (count: number, editorCount: number) => {
    if (editorCount === 0) return `These ${count} people currently see a snapshot of this chat. If you add them again later, they'll see the snapshot from that time, ${NEWER_MESSAGES}`;
    if (editorCount === count) return `These ${count} people currently see this chat as it continues. ${REMOVE_LATER_SNAPSHOT}.`;
    return `These ${count} people currently see this chat: viewers see a snapshot, and editors see it as it continues. ${REMOVE_LATER_SNAPSHOT}, ${NEWER_MESSAGES}`;
};

const ORGANIZATION_STILL_OPENS = "Anyone in your organization can still open the link, so after you remove them they'll see the link's snapshot instead.";
const withAccessNote = (description: string, generalAccess: ShareGeneralAccess) => (generalAccess === "organization" ? `${description} ${ORGANIZATION_STILL_OPENS}` : description);

const previewUrlFor = (shareUrl: string, inviteeId: string) => `${shareUrl}?${PREVIEW_INVITEE_PARAM}=${encodeURIComponent(inviteeId)}`;

const openInNewTab = (url: string) => window.open(url, "_blank", "noopener,noreferrer");

const peopleCount = (count: number) => (count === 1 ? "1 person" : `${count} people`);

export function ShareChatDialog({ sessionId, sessionTitle, open, onOpenChange, onNotify, autoFocusAddPeople = false }: Readonly<ShareChatDialogProps>) {
    const { identityServiceType } = useConfigContext();
    const link = useChatShareLink({ sessionId, isOpen: open, onNotify });
    const shareId = link.shareLink?.id;

    const sessionQuery = useSessionDetail(sessionId, { enabled: open });
    const addShareUsers = useAddShareUsers();
    const deleteShareUsers = useDeleteShareUsers();
    const updateSnapshot = useUpdateShareSnapshot();

    const invitees = link.invitees;
    const shareUrl = link.shareLink?.shareUrl;
    const ownerEmail = sessionQuery.data?.ownerEmail ?? link.inviteesOwnerEmail ?? sessionQuery.data?.userId ?? "";
    const generalAccess = link.generalAccess;
    const [pendingRemoval, setPendingRemoval] = useState<string | null>(null);
    const footerState = getShareFooterState(generalAccess, invitees.length);
    const pendingRemovalIsEditor = invitees.some(u => u.userEmail === pendingRemoval && isChatEditor(u.accessLevel));
    const describePerson = pendingRemovalIsEditor ? removeEditorDescription : removeViewerDescription;
    const removePersonDescription = (email: string) => withAccessNote(describePerson(email), generalAccess);
    const copyControl = {
        copyLabel: link.isAccessKnown ? footerState.copyLabel : COPY_LINK_LABEL,
        isCopying: link.isCopying,
        disabled: !link.isAccessKnown,
        copied: link.copied,
        onCopy: () => link.copyLink(footerState.variant),
    };

    const handleAddPeople = useCallback(
        async (emails: string[]): Promise<boolean> => {
            const activeLink = await link.ensureLink();
            if (!activeLink) return false;
            try {
                const { addedCount } = await addShareUsers.mutateAsync({ shareId: activeLink.id, data: { shares: emails.map(userEmail => ({ userEmail, accessLevel: VIEWER_ACCESS_LEVEL })), generalAccess: activeLink.generalAccess } });
                if (addedCount === 0) {
                    onNotify?.("Couldn't add people. Try again.", "warning");
                    return false;
                }
                onNotify?.(`${peopleCount(addedCount)} added`, "success");
                return true;
            } catch (error) {
                onNotify?.(`Couldn't add people: ${errorText(error)}`, "warning");
                return false;
            }
        },
        [link, addShareUsers, onNotify]
    );

    const removePerson = useCallback(
        async (email: string) => {
            if (!shareId) return;
            try {
                await deleteShareUsers.mutateAsync({ shareId, data: { userEmails: [email] } });
                onNotify?.(`${email} removed`, "success");
            } catch (error) {
                onNotify?.(`Couldn't remove ${email}: ${errorText(error)}`, "warning");
            }
        },
        [shareId, deleteShareUsers, onNotify]
    );

    const removeEveryone = useCallback(
        async (emails: string[]) => {
            if (!shareId) return;
            try {
                await deleteShareUsers.mutateAsync({ shareId, data: { userEmails: emails } });
                onNotify?.(`${peopleCount(emails.length)} removed`, "success");
            } catch (error) {
                onNotify?.(`Couldn't remove everyone: ${errorText(error)}`, "warning");
            }
        },
        [shareId, deleteShareUsers, onNotify]
    );

    const describeRemoveEveryone = useCallback(
        (emails: string[]) => {
            const editors = new Set(invitees.filter(u => isChatEditor(u.accessLevel)).map(u => u.userEmail));
            if (emails.length !== 1) return withAccessNote(removeEveryoneDescription(emails.length, emails.filter(e => editors.has(e)).length), generalAccess);
            const describeOne = editors.has(emails[0]) ? removeEditorDescription : removeViewerDescription;
            return withAccessNote(describeOne(emails[0]), generalAccess);
        },
        [invitees, generalAccess]
    );

    const handleUpdatePersonSnapshot = useCallback(
        async (email: string) => {
            if (!shareId) return;
            try {
                await updateSnapshot.mutateAsync({ shareId, userEmail: email });
                onNotify?.(`Snapshot updated for ${email}`, "success");
            } catch (error) {
                onNotify?.(`Couldn't update the snapshot for ${email}: ${errorText(error)}`, "warning");
            }
        },
        [shareId, updateSnapshot, onNotify]
    );

    const updatingEmail = updateSnapshot.isPending ? updateSnapshot.variables?.userEmail : undefined;
    const people = useMemo<SharePerson[]>(
        () =>
            invitees.map(u => ({
                email: u.userEmail,
                role: chatRoleLabel(u.accessLevel),
                detail: isChatEditor(u.accessLevel) ? (
                    <span className="text-sm text-(--secondary-text-wMain)">{LIVE_CHAT_DETAIL}</span>
                ) : (
                    <SnapshotFromCell email={u.userEmail} snapshotTime={u.addedAt} isBehind={!!u.hasUnsharedMessages} isUpdating={updatingEmail === u.userEmail} disabled={updateSnapshot.isPending} onUpdate={handleUpdatePersonSnapshot} />
                ),
                actions: shareUrl ? [{ label: PREVIEW_CHAT_LABEL, icon: ExternalLink, onSelect: () => openInNewTab(previewUrlFor(shareUrl, u.id)) }] : undefined,
            })),
        [invitees, shareUrl, updatingEmail, updateSnapshot.isPending, handleUpdatePersonSnapshot]
    );

    const handleUpdateSnapshot = useCallback(async () => {
        if (!shareId) return;
        try {
            await updateSnapshot.mutateAsync({ shareId });
            onNotify?.("Snapshot updated", "success");
        } catch (error) {
            onNotify?.(`Couldn't update the snapshot: ${errorText(error)}`, "warning");
        }
    }, [shareId, updateSnapshot, onNotify]);

    return (
        <ShareDialog
            open={open}
            onOpenChange={onOpenChange}
            resourceName={sessionTitle}
            description={SHARE_CHAT_DESCRIPTION}
            owner={{ email: ownerEmail }}
            people={people}
            isLoadingPeople={link.isLoading}
            peopleError={link.loadFailed ? SHARE_PEOPLE_LOAD_FAILED_MESSAGE : undefined}
            manage={{
                searchPeople: identityServiceType !== null,
                autoFocusAddPeople,
                isRemoving: deleteShareUsers.isPending,
                removeFromMenu: true,
                detailHeader: SNAPSHOT_FROM_HEADER,
                onAdd: handleAddPeople,
                onRemove: setPendingRemoval,
                onRemoveAll: removeEveryone,
                removeAllDescription: describeRemoveEveryone,
            }}
        >
            <ChatShareLinkCard
                shareLink={link.shareLink}
                generalAccess={generalAccess}
                status={link.isAccessKnown ? footerState.status : undefined}
                copy={copyControl}
                isChangingAccess={link.isUpdatingGeneralAccess || !link.isAccessKnown}
                canChangeAccess={!link.loadFailed}
                isUpdatingSnapshot={updateSnapshot.isPending && !updatingEmail}
                showSnapshot={invitees.length === 0 || generalAccess === "organization"}
                hasInvitees={invitees.length > 0}
                onChangeAccess={link.changeGeneralAccess}
                onUpdateSnapshot={handleUpdateSnapshot}
            />
            <ConfirmationDialog
                open={pendingRemoval !== null}
                onOpenChange={isOpen => !isOpen && setPendingRemoval(null)}
                title={`Remove ${pendingRemoval ?? ""}?`}
                description={pendingRemoval ? removePersonDescription(pendingRemoval) : undefined}
                actionLabels={{ confirm: "Remove" }}
                isLoading={deleteShareUsers.isPending}
                onConfirm={async () => {
                    if (pendingRemoval) await removePerson(pendingRemoval);
                }}
            />
        </ShareDialog>
    );
}
