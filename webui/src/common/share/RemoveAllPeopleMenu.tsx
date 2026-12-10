// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useState } from "react";
import { MoreVertical, Trash2 } from "lucide-react";

import { ConfirmationDialog } from "@/common/dialogs/ConfirmationDialog";

import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui";

export const REMOVE_ALL_USERS_LABEL = "Remove All Users";

const peopleCount = (count: number) => (count === 1 ? "1 person" : `${count} people`);
const defaultDescription = (emails: string[]) => `${peopleCount(emails.length)} will lose access. You can add them again later.`;

interface RemoveAllPeopleMenuProps {
    emails: string[];
    disabled: boolean;
    className: string;
    description?: (emails: string[]) => ReactNode;
    onRemoveAll: (emails: string[]) => void | Promise<void>;
}

export function RemoveAllPeopleMenu({ emails, disabled, className, description = defaultDescription, onRemoveAll }: Readonly<RemoveAllPeopleMenuProps>) {
    const [confirming, setConfirming] = useState(false);

    return (
        <>
            <DropdownMenu modal={false}>
                <DropdownMenuTrigger asChild>
                    <Button variant="ghost" size="icon" className={className} aria-label="Actions for all people" disabled={disabled}>
                        <MoreVertical className="size-4" />
                    </Button>
                </DropdownMenuTrigger>
                <DropdownMenuContent align="end">
                    <DropdownMenuItem onClick={() => setConfirming(true)}>
                        <Trash2 className="mr-2 size-4" />
                        {REMOVE_ALL_USERS_LABEL}
                    </DropdownMenuItem>
                </DropdownMenuContent>
            </DropdownMenu>
            <ConfirmationDialog
                open={confirming}
                onOpenChange={setConfirming}
                title={`${REMOVE_ALL_USERS_LABEL}?`}
                description={description(emails)}
                actionLabels={{ confirm: "Remove All" }}
                isLoading={disabled}
                onConfirm={() => onRemoveAll(emails)}
            />
        </>
    );
}
