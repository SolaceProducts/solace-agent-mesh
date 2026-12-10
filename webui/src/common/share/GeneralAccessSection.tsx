// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Building2, Lock } from "lucide-react";

import type { ShareGeneralAccess } from "@/types/share";

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui";

import { getGeneralAccessLabel, getOrganizationLabel, INVITED_LABEL } from "./generalAccess";

interface GeneralAccessSectionProps {
    generalAccess: ShareGeneralAccess;
    allowedDomains?: string[] | null;
    disabled?: boolean;
    onChange?: (generalAccess: ShareGeneralAccess) => unknown;
}

const isGeneralAccess = (value: string): value is ShareGeneralAccess => value === "invited" || value === "organization";

export function GeneralAccessSection({ generalAccess, allowedDomains, disabled = false, onChange }: Readonly<GeneralAccessSectionProps>) {
    const Icon = generalAccess === "organization" ? Building2 : Lock;
    const label = getGeneralAccessLabel(generalAccess, allowedDomains);

    return (
        <section aria-label="General access" className="flex flex-col gap-2">
            <div className="flex items-center gap-3">
                <span className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-(--secondary-w10)" data-testid={generalAccess === "organization" ? "generalAccessIconOrganization" : "generalAccessIconInvited"}>
                    <Icon className="h-4 w-4 text-(--secondary-text-wMain)" />
                </span>
                <div className="flex min-w-0 flex-1">
                    <Select value={generalAccess} disabled={disabled} onValueChange={value => isGeneralAccess(value) && value !== generalAccess && onChange?.(value)}>
                        <SelectTrigger className="w-fit min-w-56" aria-label="General access">
                            <SelectValue>{label}</SelectValue>
                        </SelectTrigger>
                        <SelectContent>
                            <SelectItem value="invited">{INVITED_LABEL}</SelectItem>
                            <SelectItem value="organization">{getOrganizationLabel(allowedDomains)}</SelectItem>
                        </SelectContent>
                    </Select>
                </div>
            </div>
        </section>
    );
}
