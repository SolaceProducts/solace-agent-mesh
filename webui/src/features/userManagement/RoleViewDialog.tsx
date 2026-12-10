// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Button } from "@/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, VisuallyHidden } from "@/ui/dialog";

import type { RBACRole } from "@/types";

import { ScopeBundleEditor } from "./scopeBundles/ScopeBundleEditor";
import { useRoleComponentOptions } from "./useRoleComponentOptions";
import { originLabel } from "./utils";

interface RoleViewDialogProps {
    role: RBACRole | null;
    onOpenChange: (open: boolean) => void;
    onEdit?: (role: RBACRole) => void;
}

export function RoleViewDialog({ role, onOpenChange, onEdit }: Readonly<RoleViewDialogProps>) {
    const components = useRoleComponentOptions(role !== null);

    return (
        <Dialog open={role !== null} onOpenChange={onOpenChange}>
            <DialogContent showCloseButton={false} className="flex h-[80vh] flex-col sm:max-w-5xl">
                {role && (
                    <>
                        <DialogHeader className="shrink-0">
                            <div className="flex items-center justify-between gap-4">
                                <DialogTitle>{role.name}</DialogTitle>
                                {onEdit && role.origin === "custom" && (
                                    <Button variant="outline" size="sm" onClick={() => onEdit(role)}>
                                        Edit
                                    </Button>
                                )}
                            </div>
                            <VisuallyHidden>
                                <DialogDescription>Read-only details for the {role.name} role.</DialogDescription>
                            </VisuallyHidden>
                        </DialogHeader>

                        <div className="mt-6 flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto">
                            <div className="flex shrink-0 items-center gap-2">
                                <span className="text-sm text-(--secondary-text-wMain)">Type</span>
                                <div>{originLabel(role.origin)}</div>
                            </div>
                            <div className="mb-2 flex shrink-0 flex-col gap-1">
                                <span className="text-sm text-(--secondary-text-wMain)">Description</span>
                                <p className="text-sm">{role.description || "No description."}</p>
                            </div>
                            <div className="my-2 flex flex-col">
                                <ScopeBundleEditor value={role.scopes} onChange={() => {}} agents={components.data.agents} workflows={components.data.workflows} onRetryComponents={components.error ? () => components.refetch() : undefined} disabled />
                            </div>
                        </div>

                        <DialogFooter className="shrink-0">
                            <DialogClose asChild>
                                <Button variant="outline">Close</Button>
                            </DialogClose>
                        </DialogFooter>
                    </>
                )}
            </DialogContent>
        </Dialog>
    );
}
