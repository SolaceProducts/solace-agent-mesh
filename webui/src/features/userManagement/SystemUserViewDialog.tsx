// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useMemo } from "react";
import { AlertCircle } from "lucide-react";

import { useServiceAccountDependents } from "@/api/rbac";

import { AccordionCard } from "@/ui/accordion-card";
import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, VisuallyHidden } from "@/ui/dialog";
import { Spinner } from "@/ui/spinner";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

import { HelpPopover, MessageBanner } from "@/common";
import type { User } from "@/types";
import { ENTRYPOINT_TYPE_LABELS } from "@/utils";

import { UserBudgetCell } from "./UserBudgetCells";
import type { RoleLookup } from "./useRoleLookup";
import { UserRoleChips } from "./UserRoleChips";
import { originLabel, runAsName } from "./utils";

const NONE = "—";
const DEPLOYED_ONLY_HELP = "The saved entrypoint configuration doesn't use this service account, but the deployed entrypoint does. Redeploy the entrypoint to stop using this service account.";
const SAVED_ONLY_HELP = "The saved entrypoint configuration uses this service account. Deploy the entrypoint to start using it.";
const NAMED_ONLY_HELP = "This entrypoint names this service account as its Run As but doesn't use it. To clear the Run As, open the entrypoint and save it.";
const USAGE_FAILED = "The entrypoints and experiments that run as this service account could not be loaded.";

interface SystemUserViewDialogProps {
    user: User | null;
    roleById: RoleLookup;
    showBudget: boolean;
    onOpenChange: (open: boolean) => void;
    onEdit?: () => void;
}

export function SystemUserViewDialog({ user, roleById, showBudget, onOpenChange, onEdit }: Readonly<SystemUserViewDialogProps>) {
    return (
        <Dialog open={user !== null} onOpenChange={onOpenChange}>
            <DialogContent showCloseButton={false} className="flex max-h-[80vh] flex-col sm:max-w-2xl">
                {user && <SystemUserDetails user={user} roleById={roleById} showBudget={showBudget} onEdit={onEdit} />}
            </DialogContent>
        </Dialog>
    );
}

function SystemUserDetails({ user, roleById, showBudget, onEdit }: Readonly<Omit<SystemUserViewDialogProps, "onOpenChange"> & { user: User }>) {
    const title = user.displayName || runAsName(user.sub);

    return (
        <>
            <DialogHeader className="shrink-0">
                <div className="flex items-center justify-between gap-4">
                    <DialogTitle>{title}</DialogTitle>
                    {onEdit && user.origin === "custom" && (
                        <Button variant="outline" size="sm" onClick={onEdit}>
                            Edit
                        </Button>
                    )}
                </div>
                <VisuallyHidden>
                    <DialogDescription>Read-only details for the {title} service account.</DialogDescription>
                </VisuallyHidden>
            </DialogHeader>

            <div className="mt-4 flex min-h-0 flex-1 flex-col gap-6 overflow-y-auto">
                <dl className="grid grid-cols-[max-content_1fr] items-baseline gap-x-6 gap-y-3 text-sm">
                    <Detail label="Name">{runAsName(user.sub)}</Detail>
                    <Detail label="Display Name">{user.displayName || NONE}</Detail>
                    <Detail label="Type">{user.origin ? originLabel(user.origin) : NONE}</Detail>
                    <Detail label="Roles">{user.roles.length === 0 ? "No roles assigned." : <UserRoleChips roles={user.roles} roleById={roleById} max={user.roles.length} />}</Detail>
                    {showBudget && (
                        <Detail label="Budget">
                            <UserBudgetCell budget={user.budget} topUp={user.budgetTopUp} effectiveAmount={user.effectiveBudgetAmount} />
                        </Detail>
                    )}
                </dl>
                <Usage serviceAccountId={user.id} />
            </div>

            <DialogFooter className="shrink-0">
                <DialogClose asChild>
                    <Button variant="outline">Close</Button>
                </DialogClose>
            </DialogFooter>
        </>
    );
}

function Detail({ label, children }: Readonly<{ label: string; children: ReactNode }>) {
    return (
        <>
            <dt className="text-(--secondary-text-wMain)">{label}</dt>
            <dd className="min-w-0">{children}</dd>
        </>
    );
}

interface UsageItem {
    key: string;
    name: string;
    kind: string;
    deploymentHelp?: string;
}

const entrypointKind = (entrypointType: string) => `${ENTRYPOINT_TYPE_LABELS[entrypointType] ?? ""} Entrypoint`.trim();

function deploymentHelp(saved: boolean, deployed: boolean): string | undefined {
    if (deployed && !saved) return DEPLOYED_ONLY_HELP;
    if (saved && !deployed) return SAVED_ONLY_HELP;
    if (!saved && !deployed) return NAMED_ONLY_HELP;
    return undefined;
}

function Usage({ serviceAccountId }: Readonly<{ serviceAccountId: string }>) {
    const { data: usage, isPending: loading, isError: failed } = useServiceAccountDependents(serviceAccountId);

    const items = useMemo<UsageItem[]>(() => {
        const found: UsageItem[] = [];
        if (!usage) return found;
        for (const entrypoint of usage.entrypoints) {
            found.push({
                key: `entrypoint-${entrypoint.id}`,
                name: entrypoint.name,
                kind: entrypointKind(entrypoint.entrypointType),
                deploymentHelp: deploymentHelp(entrypoint.saved, entrypoint.deployed),
            });
        }
        for (const experiment of usage.evaluationExperiments) {
            found.push({ key: `experiment-${experiment.id}`, name: experiment.name, kind: "Experiment" });
        }
        return found.sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: "base" }));
    }, [usage]);

    return (
        <AccordionCard
            variant="borderless"
            value="usage"
            trigger={
                <span className="flex items-center gap-2 font-semibold">
                    {loading || failed ? "Service Account Usage " : `Service Account Usage (${items.length})`}
                    {loading && <Spinner size="small" />}
                    {failed && (
                        <Tooltip>
                            <TooltipTrigger asChild>
                                <AlertCircle className="size-4 shrink-0 text-(--error-w100)" aria-label={USAGE_FAILED} />
                            </TooltipTrigger>
                            <TooltipContent>{USAGE_FAILED}</TooltipContent>
                        </Tooltip>
                    )}
                </span>
            }
        >
            <div className="flex flex-col gap-2 text-sm">
                {failed && <MessageBanner variant="error" message={USAGE_FAILED} />}
                {!loading && items.length === 0 && !failed && <div className="rounded-sm bg-(--secondary-w10) p-8 text-center text-(--secondary-text-wMain)">No entrypoints or experiments run as this service account.</div>}
                {items.length > 0 && !failed && (
                    <ul className="divide-y rounded-xs border">
                        {items.map(item => (
                            <li key={item.key} className="flex min-w-0 items-center gap-2 px-3 py-2">
                                <span className="truncate">{item.name}</span>
                                <Badge>{item.kind}</Badge>
                                {item.deploymentHelp && (
                                    <span className="ml-auto flex shrink-0">
                                        <HelpPopover label={`${item.name} usage details`} content={item.deploymentHelp} size="16" align="end" />
                                    </span>
                                )}
                            </li>
                        ))}
                    </ul>
                )}
            </div>
        </AccordionCard>
    );
}
