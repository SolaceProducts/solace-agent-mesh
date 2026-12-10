// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { MoreVertical, Trash2, X } from "lucide-react";
import type { ReactNode } from "react";

import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, Spinner } from "@/ui";
import { cn } from "@/utils";

import { RemoveAllPeopleMenu } from "./RemoveAllPeopleMenu";
import { RoleSelect } from "./RoleSelect";
import type { ShareOwner, SharePerson, SharePersonAction, ShareRoleOption } from "./types";
import { useIsCurrentUser } from "./useIsCurrentUser";

const OWNER_ROLE = "Owner";
const USER_HEADER = "User";
const ROLE_HEADER = "Role";
const ACTION_SLOT_CLASS = "size-8 shrink-0";
const DETAIL_COLUMN_CLASS = "w-36 shrink-0";
const HEADER_ACTION_SLOT_CLASS = "h-5 w-8 shrink-0";

interface RoleEditing {
    roles: ShareRoleOption[];
    disabled: boolean;
    onChange: (email: string, role: string) => void | Promise<void>;
}

interface PeopleWithAccessSectionProps {
    owner: ShareOwner;
    people: SharePerson[];
    roles?: ShareRoleOption[];
    isLoading?: boolean;
    isRemoving?: boolean;
    removeFromMenu?: boolean;
    detailHeader?: string;
    isChangingRole?: boolean;
    onRemove?: (email: string) => void | Promise<void>;
    onRemoveAll?: (emails: string[]) => void | Promise<void>;
    removeAllDescription?: (emails: string[]) => ReactNode;
    onChangeRole?: (email: string, role: string) => void | Promise<void>;
}

interface PersonRowProps {
    email: string;
    role: ReactNode;
    roleColumnClass: string;
    isYou?: boolean;
    testId: string;
    hasDetailColumn: boolean;
    detail?: ReactNode;
    action?: ReactNode;
}

function PersonRow({ email, role, roleColumnClass, isYou = false, testId, hasDetailColumn, detail, action }: Readonly<PersonRowProps>) {
    return (
        <li data-testid={testId} className="flex items-center gap-2 py-1 pr-1 pl-3">
            <span className="min-w-0 flex-1 truncate text-sm" title={email}>
                {email}
                {isYou && <span className="ml-1 text-(--secondary-text-wMain)">(you)</span>}
            </span>
            {hasDetailColumn && (
                <span data-testid="personDetail" className={DETAIL_COLUMN_CLASS}>
                    {detail}
                </span>
            )}
            <span data-testid="role" className={cn("shrink-0 text-sm text-(--secondary-text-wMain)", roleColumnClass)}>
                {role}
            </span>
            {action ?? <span aria-hidden className={ACTION_SLOT_CLASS} />}
        </li>
    );
}

function RemoveButton({ email, disabled, onRemove }: Readonly<{ email: string; disabled: boolean; onRemove: (email: string) => void | Promise<void> }>) {
    return (
        <Button variant="ghost" size="icon" className={ACTION_SLOT_CLASS} aria-label={`Remove ${email}`} tooltip="Remove" disabled={disabled} onClick={() => onRemove(email)}>
            <X className="size-4" />
        </Button>
    );
}

interface PersonActionProps {
    email: string;
    disabled: boolean;
    actions?: SharePersonAction[];
    onRemove: (email: string) => void | Promise<void>;
}

function PersonActionsMenu({ email, disabled, actions = [], onRemove }: Readonly<PersonActionProps>) {
    return (
        <DropdownMenu modal={false}>
            <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon" className={ACTION_SLOT_CLASS} aria-label={`Actions for ${email}`} disabled={disabled}>
                    <MoreVertical className="size-4" />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
                {actions.map(({ label, icon: Icon, onSelect }) => (
                    <DropdownMenuItem key={label} onClick={onSelect}>
                        <Icon className="mr-2 size-4" />
                        {label}
                    </DropdownMenuItem>
                ))}
                <DropdownMenuItem onClick={() => onRemove(email)}>
                    <Trash2 className="mr-2 size-4" />
                    Remove
                </DropdownMenuItem>
            </DropdownMenuContent>
        </DropdownMenu>
    );
}

function PersonRole({ person, roles, editing }: Readonly<{ person: SharePerson; roles?: ShareRoleOption[]; editing?: RoleEditing }>) {
    if (editing) {
        return <RoleSelect roles={editing.roles} value={person.role} label={`Role for ${person.email}`} disabled={editing.disabled} onChange={role => editing.onChange(person.email, role)} />;
    }
    return roles?.find(r => r.value === person.role)?.label ?? person.role;
}

function PersonRemoveAction({ inMenu, actions, ...props }: Readonly<PersonActionProps & { inMenu: boolean }>) {
    return inMenu ? <PersonActionsMenu actions={actions} {...props} /> : <RemoveButton {...props} />;
}

const HEADER_CLASS = "text-xs font-medium text-(--secondary-text-wMain)";

function ColumnHeaders({ detailHeader, roleColumnClass, action }: Readonly<{ detailHeader?: string; roleColumnClass: string; action?: ReactNode }>) {
    return (
        <div data-testid="peopleColumnHeaders" className="flex h-5 items-center gap-2 pr-1 pl-3">
            <span className={cn("flex-1", HEADER_CLASS)}>{USER_HEADER}</span>
            {detailHeader !== undefined && <span className={cn(DETAIL_COLUMN_CLASS, HEADER_CLASS)}>{detailHeader}</span>}
            <span className={cn("shrink-0", roleColumnClass, HEADER_CLASS)}>{ROLE_HEADER}</span>
            {action ?? <span aria-hidden className={HEADER_ACTION_SLOT_CLASS} />}
        </div>
    );
}

const byEmail = (a: SharePerson, b: SharePerson) => a.email.localeCompare(b.email, undefined, { sensitivity: "base" });

export function PeopleWithAccessSection({
    owner,
    people,
    roles,
    isLoading = false,
    isRemoving = false,
    removeFromMenu = false,
    detailHeader,
    isChangingRole = false,
    onRemove,
    onRemoveAll,
    removeAllDescription,
    onChangeRole,
}: Readonly<PeopleWithAccessSectionProps>) {
    const isCurrentUser = useIsCurrentUser();
    const sortedPeople = [...people].sort(byEmail);
    const editing: RoleEditing | undefined = roles && onChangeRole ? { roles, disabled: isChangingRole, onChange: onChangeRole } : undefined;
    const roleColumnClass = editing ? "w-28" : "w-16";
    const ownerRoleColumnClass = editing ? "w-28 pl-3" : "w-16";
    const hasDetailColumn = detailHeader !== undefined;
    const removeAll =
        onRemoveAll && sortedPeople.length > 0 ? <RemoveAllPeopleMenu emails={sortedPeople.map(p => p.email)} disabled={isRemoving} className={HEADER_ACTION_SLOT_CLASS} description={removeAllDescription} onRemoveAll={onRemoveAll} /> : undefined;
    const showHeaders = !isLoading && (hasDetailColumn || onRemoveAll !== undefined);

    return (
        <section aria-labelledby="share-people-heading" className="flex flex-col gap-2">
            <h3 id="share-people-heading" className="text-sm font-semibold">
                People with Access
            </h3>
            {showHeaders && <ColumnHeaders detailHeader={detailHeader} roleColumnClass={roleColumnClass} action={removeAll} />}
            {isLoading ? (
                <output className="flex items-center justify-center py-4">
                    <Spinner size="small" variant="muted" />
                </output>
            ) : (
                <ul className="max-h-60 divide-y divide-(--secondary-w20) overflow-y-auto rounded-md border border-(--secondary-w40)">
                    {owner.email && <PersonRow email={owner.email} role={OWNER_ROLE} roleColumnClass={ownerRoleColumnClass} isYou={isCurrentUser(owner.email)} testId="owner-row" hasDetailColumn={hasDetailColumn} />}
                    {sortedPeople.map(person => (
                        <PersonRow
                            key={person.email}
                            email={person.email}
                            role={<PersonRole person={person} roles={roles} editing={editing} />}
                            roleColumnClass={roleColumnClass}
                            isYou={isCurrentUser(person.email)}
                            testId="share-row"
                            hasDetailColumn={hasDetailColumn}
                            detail={person.detail}
                            action={onRemove ? <PersonRemoveAction email={person.email} disabled={isRemoving} inMenu={removeFromMenu} actions={person.actions} onRemove={onRemove} /> : undefined}
                        />
                    ))}
                </ul>
            )}
        </section>
    );
}
