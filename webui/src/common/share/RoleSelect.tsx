// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui";

import type { ShareRoleOption } from "./types";

interface RoleSelectProps {
    roles: ShareRoleOption[];
    value: string;
    label: string;
    disabled?: boolean;
    onChange: (role: string) => void;
}

export function RoleSelect({ roles, value, label, disabled = false, onChange }: Readonly<RoleSelectProps>) {
    const selected = roles.find(r => r.value === value);
    return (
        <Select value={value} onValueChange={onChange} disabled={disabled}>
            <SelectTrigger size="sm" aria-label={label} className="w-full">
                <SelectValue>{selected?.label}</SelectValue>
            </SelectTrigger>
            <SelectContent align="end">
                {roles.map(role => (
                    <SelectItem key={role.value} value={role.value}>
                        <span className="flex flex-col">
                            <span>{role.label}</span>
                            {role.description && <span className="text-xs text-(--secondary-text-wMain)">{role.description}</span>}
                        </span>
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );
}
