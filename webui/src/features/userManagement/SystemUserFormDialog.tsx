// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { useForm } from "react-hook-form";
import { useNavigate } from "react-router-dom";
import { z } from "zod";

import { useAssignableRoles, useCreateSystemUserMutation, useSystemUser, useUpdateSystemUserMutation } from "@/api/rbac";

import { MessageBanner } from "@/common/banners/MessageBanner";
import { PageLabel } from "@/common/layout";

import { Button } from "@/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/ui/dialog";
import { Input } from "@/ui/input";
import { Spinner } from "@/ui/spinner";

import type { SystemUser } from "@/types";

import { NoAssignableRolesBanner } from "./NoAssignableRolesBanner";
import { RoleMultiSelect } from "./RoleMultiSelect";
import { USER_MANAGEMENT_ROUTES } from "./routes";
import { BUILT_IN_SYSTEM_USER_NAMES } from "./utils";

const SYSTEM_USER_NAME = /^[a-z0-9][a-z0-9_-]*$/;

const displayName = z.string().trim().min(1, "Display name is required").max(255, "Use 255 characters or fewer");

const createSchema = z.object({
    name: z
        .string()
        .trim()
        .min(1, "Name is required")
        .max(255, "Use 255 characters or fewer")
        .regex(SYSTEM_USER_NAME, "Use lowercase letters, numbers, hyphens, and underscores, starting with a letter or number")
        .refine(name => !BUILT_IN_SYSTEM_USER_NAMES.has(name), "This name belongs to a built-in service account"),
    displayName,
});
const editSchema = createSchema.extend({ name: z.string() });
type FormValues = z.infer<typeof createSchema>;

interface SystemUserFormDialogProps {
    open: boolean;
    onOpenChange: (open: boolean) => void;
    systemUserId?: string;
}

export function SystemUserFormDialog({ open, onOpenChange, systemUserId }: Readonly<SystemUserFormDialogProps>) {
    const editing = systemUserId !== undefined;
    const existing = useSystemUser(systemUserId ?? "");
    const close = () => onOpenChange(false);

    let body;
    if (!editing) {
        body = <SystemUserForm onClose={close} />;
    } else if (existing.data) {
        body = <SystemUserForm existing={existing.data} onClose={close} />;
    } else if (existing.error) {
        body = <MessageBanner variant="error" message={existing.error.message} />;
    } else {
        body = <Spinner size="medium" />;
    }

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="flex max-h-[80vh] flex-col sm:max-w-2xl">
                <DialogHeader className="shrink-0">
                    <DialogTitle>{editing ? "Edit Service Account" : "Create Service Account"}</DialogTitle>
                    <DialogDescription>An identity for an automated process, with only the roles that process needs.</DialogDescription>
                </DialogHeader>
                {body}
            </DialogContent>
        </Dialog>
    );
}

interface SystemUserFormProps {
    existing?: SystemUser;
    onClose: () => void;
}

function SystemUserForm({ existing, onClose }: Readonly<SystemUserFormProps>) {
    const navigate = useNavigate();
    const { data: roles = [], isSuccess: rolesLoaded, isLoadingError: rolesFailed, error: rolesError } = useAssignableRoles();
    const createSystemUser = useCreateSystemUserMutation();
    const updateSystemUser = useUpdateSystemUserMutation();
    const saving = createSystemUser.isPending || updateSystemUser.isPending;
    const [selectedRoleIds, setSelectedRoleIds] = useState<string[]>(existing?.roleIds ?? []);
    const noAssignableRoles = rolesLoaded && roles.length === 0;

    const {
        register,
        handleSubmit,
        setError,
        formState: { errors },
    } = useForm<FormValues>({
        resolver: zodResolver(existing ? editSchema : createSchema),
        defaultValues: { name: existing?.name ?? "", displayName: existing?.displayName ?? "" },
    });

    const onSubmit = handleSubmit(async values => {
        if (selectedRoleIds.length === 0) {
            setError("root", { message: "Select at least one role." });
            return;
        }
        try {
            if (existing) {
                await updateSystemUser.mutateAsync({ id: existing.id, changes: { displayName: values.displayName, roleIds: selectedRoleIds } });
            } else {
                await createSystemUser.mutateAsync({ name: values.name, displayName: values.displayName, roleIds: selectedRoleIds });
            }
            onClose();
        } catch (e) {
            setError("root", { message: e instanceof Error ? e.message : "Failed to save the service account." });
        }
    });

    return (
        <form onSubmit={onSubmit} className="flex min-h-0 flex-1 flex-col">
            <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto py-2">
                {errors.root && <MessageBanner variant="error" message={errors.root.message} />}
                {noAssignableRoles && (
                    <NoAssignableRolesBanner
                        message={`No assignable roles exist yet. Create a role before you ${existing ? "edit" : "create"} a service account. System roles cannot be assigned directly.`}
                        actionLabel="Go to Roles"
                        onAction={() => {
                            onClose();
                            navigate(USER_MANAGEMENT_ROUTES.roles);
                        }}
                    />
                )}

                <div className="flex flex-col gap-1">
                    <PageLabel htmlFor="system-user-name" required={!existing}>
                        Name
                    </PageLabel>
                    <Input id="system-user-name" {...register("name")} readOnly={Boolean(existing)} aria-invalid={Boolean(errors.name)} aria-describedby="system-user-name-help" />
                    <span id="system-user-name-help" className="text-xs text-(--secondary-text-wMain)">
                        Entrypoints and evaluation experiments refer to the service account by this name. The name cannot be changed after the service account is created.
                    </span>
                    {errors.name && <span className="text-xs text-(--error-wMain)">{errors.name.message}</span>}
                </div>

                <div className="flex flex-col gap-1">
                    <PageLabel htmlFor="system-user-display-name" required>
                        Display Name
                    </PageLabel>
                    <Input id="system-user-display-name" {...register("displayName")} aria-invalid={Boolean(errors.displayName)} />
                    {errors.displayName && <span className="text-xs text-(--error-wMain)">{errors.displayName.message}</span>}
                </div>

                <div className="flex flex-col gap-1">
                    <PageLabel required>Roles</PageLabel>
                    {rolesFailed ? (
                        <MessageBanner variant="error" message={rolesError?.message || "Failed to load the roles. Close and try again."} />
                    ) : (
                        <RoleMultiSelect roles={roles} value={selectedRoleIds} onChange={setSelectedRoleIds} disabled={noAssignableRoles} />
                    )}
                </div>
            </div>

            <DialogFooter className="shrink-0">
                <Button type="button" variant="ghost" onClick={onClose} disabled={saving}>
                    Cancel
                </Button>
                <Button type="submit" variant="outline" disabled={saving || rolesFailed || selectedRoleIds.length === 0}>
                    {existing ? "Save" : "Create Service Account"}
                </Button>
            </DialogFooter>
        </form>
    );
}
