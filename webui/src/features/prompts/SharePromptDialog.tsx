// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo } from "react";

import { useCreatePromptShares, useDeletePromptShare, usePromptShares, useUpdatePromptShare } from "@/api/prompt-sharing";

import { useChatContext, useConfigContext } from "@/providers/contexts";

import { ShareDialog } from "@/common/share/ShareDialog";
import type { ShareRoleOption } from "@/common/share/types";

import type { PromptGroup } from "@/types/prompts";
import type { PromptShareAccessLevel } from "@/types/promptSharing";

interface SharePromptDialogProps {
    isOpen: boolean;
    onClose: () => void;
    promptGroup: PromptGroup;
}

const PROMPT_ROLES: ShareRoleOption[] = [
    { value: "resource_viewer", label: "Viewer", description: "Can use the most active version" },
    { value: "resource_editor", label: "Editor", description: "Can update and create new versions" },
];

const isPromptRole = (role: string | undefined): role is PromptShareAccessLevel => PROMPT_ROLES.some(r => r.value === role);
const roleLabel = (role: PromptShareAccessLevel) => PROMPT_ROLES.find(r => r.value === role)?.label ?? role;
const errorText = (error: unknown) => (error instanceof Error && error.message ? error.message : "unknown error");
const peopleCount = (count: number) => (count === 1 ? "1 person" : `${count} people`);

export function SharePromptDialog({ isOpen, onClose, promptGroup }: Readonly<SharePromptDialogProps>) {
    const { identityServiceType } = useConfigContext();
    const { addNotification } = useChatContext();

    const sharesQuery = usePromptShares(promptGroup.id);
    const createShares = useCreatePromptShares();
    const updateShare = useUpdatePromptShare();
    const deleteShare = useDeletePromptShare();

    const people = useMemo(() => (sharesQuery.data?.data ?? []).map(s => ({ email: s.userEmail, role: s.accessLevel })), [sharesQuery.data?.data]);

    const addPeople = useCallback(
        async (emails: string[], role?: string): Promise<boolean> => {
            const accessLevel = isPromptRole(role) ? role : "resource_viewer";
            try {
                await createShares.mutateAsync({ promptGroupId: promptGroup.id, body: { shares: emails.map(userEmail => ({ userEmail, accessLevel })) } });
                addNotification(`${peopleCount(emails.length)} added as ${roleLabel(accessLevel)}`, "success");
                return true;
            } catch (error) {
                addNotification(`Couldn't add people: ${errorText(error)}`, "warning");
                return false;
            }
        },
        [createShares, promptGroup.id, addNotification]
    );

    const changeRole = useCallback(
        async (email: string, role: string) => {
            if (!isPromptRole(role)) return;
            try {
                await updateShare.mutateAsync({ promptGroupId: promptGroup.id, userEmail: email, accessLevel: role });
                addNotification(`${email} is now ${roleLabel(role)}`, "success");
            } catch (error) {
                addNotification(`Couldn't change access for ${email}: ${errorText(error)}`, "warning");
            }
        },
        [updateShare, promptGroup.id, addNotification]
    );

    const removePerson = useCallback(
        async (email: string) => {
            try {
                await deleteShare.mutateAsync({ promptGroupId: promptGroup.id, userEmail: email });
                addNotification(`${email} removed`, "success");
            } catch (error) {
                addNotification(`Couldn't remove ${email}: ${errorText(error)}`, "warning");
            }
        },
        [deleteShare, promptGroup.id, addNotification]
    );

    const removeEveryone = useCallback(
        async (emails: string[]) => {
            const results = await Promise.allSettled(emails.map(userEmail => deleteShare.mutateAsync({ promptGroupId: promptGroup.id, userEmail })));
            const failed = results.filter(r => r.status === "rejected").length;
            if (failed === 0) {
                addNotification(`${peopleCount(emails.length)} removed`, "success");
                return;
            }
            addNotification(`Couldn't remove ${peopleCount(failed)}. Try again.`, "warning");
        },
        [deleteShare, promptGroup.id, addNotification]
    );

    return (
        <ShareDialog
            open={isOpen}
            onOpenChange={open => !open && onClose()}
            resourceName={promptGroup.name}
            owner={{ email: promptGroup.userId }}
            people={people}
            isLoadingPeople={sharesQuery.isLoading}
            peopleError={sharesQuery.error ? "Couldn't load who has access to this prompt." : undefined}
            manage={{
                searchPeople: identityServiceType !== null,
                roles: PROMPT_ROLES,
                isRemoving: deleteShare.isPending,
                isChangingRole: updateShare.isPending,
                onAdd: addPeople,
                onRemove: removePerson,
                onRemoveAll: removeEveryone,
                onChangeRole: changeRole,
            }}
        />
    );
}
