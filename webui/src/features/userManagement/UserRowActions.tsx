// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";

import { useDeleteSystemUserMutation } from "@/api/rbac";

import { MorePopoverButton } from "@/common/buttons";
import { ConfirmationDialog } from "@/common/dialogs";
import { ErrorDialog } from "@/common/dialogs/ErrorDialog";

import { Menu, type MenuAction } from "@/ui/menu";
import { Popover, PopoverContent, PopoverTrigger } from "@/ui/popover";

import type { User } from "@/types";

import { EditUserBudgetDialog } from "./EditUserBudgetDialog";
import { SystemUserFormDialog } from "./SystemUserFormDialog";
import { SystemUserViewDialog } from "./SystemUserViewDialog";
import { UserFormDialog } from "./UserFormDialog";
import type { RoleLookup } from "./useRoleLookup";
import { isSystemUser } from "./utils";

interface UserRowActionsProps {
    user: User;
    roleById: RoleLookup;
    canEditBudget?: boolean;
    showBudgets?: boolean;
    serviceAccountList?: boolean;
}

export function UserRowActions({ user, roleById, canEditBudget = false, showBudgets = false, serviceAccountList = false }: Readonly<UserRowActionsProps>) {
    const [viewOpen, setViewOpen] = useState(false);
    const [editOpen, setEditOpen] = useState(false);
    const [budgetOpen, setBudgetOpen] = useState(false);
    const [editSystemUserOpen, setEditSystemUserOpen] = useState(false);
    const [confirmDelete, setConfirmDelete] = useState(false);
    const [deleteError, setDeleteError] = useState<string | null>(null);
    const deleteSystemUser = useDeleteSystemUserMutation();

    const systemUser = isSystemUser(user);
    const viewableSystemUser = serviceAccountList && systemUser;
    const editableSystemUser = viewableSystemUser && user.origin === "custom";
    const name = user.displayName || user.sub || user.id;

    const actions: MenuAction[] = [];
    if (viewableSystemUser) actions.push({ id: "viewSystemUser", label: "View", onClick: () => setViewOpen(true) });
    if (!systemUser) actions.push({ id: "edit", label: "Edit User Roles", onClick: () => setEditOpen(true) });
    if (editableSystemUser) actions.push({ id: "editSystemUser", label: "Edit", onClick: () => setEditSystemUserOpen(true) });
    if (canEditBudget) actions.push({ id: "editBudget", label: "Manage Budget", onClick: () => setBudgetOpen(true) });
    if (editableSystemUser) actions.push({ id: "deleteSystemUser", label: "Delete", divider: true, onClick: () => setConfirmDelete(true) });

    if (actions.length === 0) return null;

    return (
        <>
            <Popover>
                <PopoverTrigger data-testid="userRowMoreTrigger" onClick={e => e.stopPropagation()} asChild>
                    {MorePopoverButton}
                </PopoverTrigger>
                <PopoverContent align="end" side="bottom" className="w-auto" sideOffset={0} onClick={e => e.stopPropagation()}>
                    <Menu actions={actions} />
                </PopoverContent>
            </Popover>
            <UserFormDialog user={user} open={editOpen} onOpenChange={setEditOpen} />
            {viewableSystemUser && (
                <SystemUserViewDialog
                    user={viewOpen ? user : null}
                    roleById={roleById}
                    showBudget={showBudgets}
                    onOpenChange={setViewOpen}
                    onEdit={
                        editableSystemUser
                            ? () => {
                                  setViewOpen(false);
                                  setEditSystemUserOpen(true);
                              }
                            : undefined
                    }
                />
            )}
            {budgetOpen && <EditUserBudgetDialog user={user} open={budgetOpen} onOpenChange={setBudgetOpen} />}
            {editSystemUserOpen && <SystemUserFormDialog systemUserId={user.id} open={editSystemUserOpen} onOpenChange={setEditSystemUserOpen} />}
            {editableSystemUser && (
                <>
                    <ConfirmationDialog
                        open={confirmDelete}
                        title="Delete Service Account"
                        content={
                            <div>
                                The service account <span className="font-semibold">{name}</span> will be permanently deleted, together with its role grants, API keys, and budget assignments.
                            </div>
                        }
                        onOpenChange={setConfirmDelete}
                        onConfirm={async () => {
                            try {
                                await deleteSystemUser.mutateAsync(user.id);
                            } catch (e) {
                                setDeleteError(e instanceof Error ? e.message : "Failed to delete the service account.");
                            }
                        }}
                        actionLabels={{ confirm: "Delete" }}
                        isLoading={deleteSystemUser.isPending}
                    />
                    <ErrorDialog open={deleteError !== null} onOpenChange={open => !open && setDeleteError(null)} title="Service Account Deletion Failed" error={deleteError ?? ""} errorSource="api" />
                </>
            )}
        </>
    );
}
