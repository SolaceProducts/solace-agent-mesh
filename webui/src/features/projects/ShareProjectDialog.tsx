// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo } from "react";

import { useCreateProjectShares, useDeleteProjectShares, useProjectShares } from "@/api/projects/hooks";

import { useChatContext, useConfigContext } from "@/providers/contexts";

import { ShareDialog } from "@/common/share/ShareDialog";
import { buildAppUrl, useCopyLink } from "@/common/share/useCopyLink";

import type { Project } from "@/types/projects";

const VIEWER_ACCESS_LEVEL = "resource_viewer";
const VIEWER_ROLE = "Viewer";
const PROJECT_LINK_STATUS = "Only people with access can open this link";

interface ShareProjectDialogProps {
    isOpen: boolean;
    onClose: () => void;
    project: Project;
}

const errorText = (error: unknown) => (error instanceof Error && error.message ? error.message : "unknown error");
const peopleCount = (count: number) => (count === 1 ? "1 person" : `${count} people`);

const buildProjectUrl = (projectId: string) => buildAppUrl(`/projects/${projectId}`);

export function ShareProjectDialog({ isOpen, onClose, project }: Readonly<ShareProjectDialogProps>) {
    const { identityServiceType } = useConfigContext();
    const { addNotification } = useChatContext();

    const sharesQuery = useProjectShares(project.id);
    const createShares = useCreateProjectShares();
    const deleteShares = useDeleteProjectShares();
    const { copied, copy } = useCopyLink({ url: buildProjectUrl(project.id), isOpen, onNotify: addNotification });

    const people = useMemo(() => (sharesQuery.data?.shares ?? []).map(s => ({ email: s.userEmail, role: VIEWER_ROLE })), [sharesQuery.data?.shares]);

    const addPeople = useCallback(
        async (emails: string[]): Promise<boolean> => {
            try {
                await createShares.mutateAsync({ projectId: project.id, data: { shares: emails.map(userEmail => ({ userEmail, accessLevel: VIEWER_ACCESS_LEVEL })) } });
                addNotification(`${peopleCount(emails.length)} added`, "success");
                return true;
            } catch (error) {
                addNotification(`Couldn't add people: ${errorText(error)}`, "warning");
                return false;
            }
        },
        [createShares, project.id, addNotification]
    );

    const removePerson = useCallback(
        async (email: string) => {
            try {
                await deleteShares.mutateAsync({ projectId: project.id, data: { userEmails: [email] } });
                addNotification(`${email} removed`, "success");
            } catch (error) {
                addNotification(`Couldn't remove ${email}: ${errorText(error)}`, "warning");
            }
        },
        [deleteShares, project.id, addNotification]
    );

    const removeEveryone = useCallback(
        async (emails: string[]) => {
            try {
                await deleteShares.mutateAsync({ projectId: project.id, data: { userEmails: emails } });
                addNotification(`${peopleCount(emails.length)} removed`, "success");
            } catch (error) {
                addNotification(`Couldn't remove everyone: ${errorText(error)}`, "warning");
            }
        },
        [deleteShares, project.id, addNotification]
    );

    return (
        <ShareDialog
            open={isOpen}
            onOpenChange={open => !open && onClose()}
            resourceName={project.name}
            owner={{ email: sharesQuery.data?.ownerEmail ?? "" }}
            people={people}
            isLoadingPeople={sharesQuery.isLoading}
            peopleError={sharesQuery.error ? "Couldn't load who has access to this project." : undefined}
            manage={{ searchPeople: identityServiceType !== null, isRemoving: deleteShares.isPending, onAdd: addPeople, onRemove: removePerson, onRemoveAll: removeEveryone }}
            link={{ status: PROJECT_LINK_STATUS, copyLabel: "Copy Link", copied, onCopy: copy }}
        />
    );
}
