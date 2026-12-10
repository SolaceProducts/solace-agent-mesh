// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { LucideIcon } from "lucide-react";
import type { ReactNode } from "react";

export type ShareNotify = (message: string, type?: "success" | "info" | "warning") => void;

export interface ShareRoleOption {
    value: string;
    label: string;
    description?: string;
}

export interface SharePersonAction {
    label: string;
    icon: LucideIcon;
    onSelect: () => void;
}

export interface SharePerson {
    email: string;
    role: string;
    detail?: ReactNode;
    actions?: SharePersonAction[];
}

export interface ShareOwner {
    email: string;
}

export interface ShareManagement {
    searchPeople: boolean;
    autoFocusAddPeople?: boolean;
    isRemoving?: boolean;
    removeFromMenu?: boolean;
    detailHeader?: string;
    roles?: ShareRoleOption[];
    isChangingRole?: boolean;
    onAdd: (emails: string[], role?: string) => Promise<boolean>;
    onRemove: (email: string) => void | Promise<void>;
    onRemoveAll?: (emails: string[]) => void | Promise<void>;
    removeAllDescription?: (emails: string[]) => ReactNode;
    onChangeRole?: (email: string, role: string) => void | Promise<void>;
}

export interface ShareLinkControl {
    status?: string;
    copyLabel: string;
    copyIcon?: LucideIcon;
    isCopying?: boolean;
    disabled?: boolean;
    copied: boolean;
    onCopy: () => void | Promise<void>;
}
