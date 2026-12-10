// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ReactNode } from "react";

import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/ui";

import { AddPeopleField } from "./AddPeopleField";
import { PeopleWithAccessSection } from "./PeopleWithAccessSection";
import { ShareDialogFooter } from "./ShareDialogFooter";
import type { ShareLinkControl, ShareManagement, ShareOwner, SharePerson } from "./types";

interface ShareDialogProps {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    resourceName: string;
    description?: ReactNode;
    titleBadge?: ReactNode;
    owner: ShareOwner;
    people: SharePerson[];
    isLoadingPeople?: boolean;
    peopleError?: string;
    manage?: ShareManagement;
    link?: ShareLinkControl;
    children?: ReactNode;
}

function ShareTitle({ resourceName, badge }: Readonly<{ resourceName: string; badge?: ReactNode }>) {
    const title = (
        <DialogTitle className="flex min-w-0 pr-8 leading-normal" title={resourceName}>
            <span className="flex-shrink-0">Share&nbsp;“</span>
            <span className="truncate">{resourceName}</span>
            <span className="flex-shrink-0">”</span>
        </DialogTitle>
    );
    if (!badge) return title;
    return (
        <div className="flex min-w-0 items-center gap-2 pr-8">
            {title}
            <span className="flex-shrink-0">{badge}</span>
        </div>
    );
}

export function ShareDialog({ open, onOpenChange, resourceName, description, titleBadge, owner, people, isLoadingPeople = false, peopleError, manage, link, children }: Readonly<ShareDialogProps>) {
    const excludeEmails = [owner.email, ...people.map(p => p.email)].filter(Boolean);

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent showCloseButton className="flex max-h-[85vh] flex-col overflow-hidden sm:max-w-xl">
                <DialogHeader className="mb-4 flex-shrink-0">
                    <ShareTitle resourceName={resourceName} badge={titleBadge} />
                    {description ? <DialogDescription>{description}</DialogDescription> : <DialogDescription className="sr-only">Choose who has access</DialogDescription>}
                </DialogHeader>
                <div className="flex min-h-0 flex-1 flex-col gap-6 overflow-y-auto py-2">
                    {manage && <AddPeopleField searchPeople={manage.searchPeople} excludeEmails={excludeEmails} disabled={isLoadingPeople || !!peopleError} autoFocus={manage.autoFocusAddPeople} roles={manage.roles} onAdd={manage.onAdd} />}
                    {peopleError ? (
                        <p className="text-sm text-(--secondary-text-wMain)">{peopleError}</p>
                    ) : (
                        <PeopleWithAccessSection
                            owner={owner}
                            people={people}
                            roles={manage?.roles}
                            isLoading={isLoadingPeople}
                            isRemoving={manage?.isRemoving}
                            removeFromMenu={manage?.removeFromMenu}
                            detailHeader={manage?.detailHeader}
                            isChangingRole={manage?.isChangingRole}
                            onRemove={manage?.onRemove}
                            onRemoveAll={manage?.onRemoveAll}
                            removeAllDescription={manage?.removeAllDescription}
                            onChangeRole={manage?.onChangeRole}
                        />
                    )}
                    {children}
                </div>
                {link && (
                    <DialogFooter className="flex-shrink-0 border-t border-(--secondary-w20) pt-4">
                        <ShareDialogFooter {...link} />
                    </DialogFooter>
                )}
            </DialogContent>
        </Dialog>
    );
}
