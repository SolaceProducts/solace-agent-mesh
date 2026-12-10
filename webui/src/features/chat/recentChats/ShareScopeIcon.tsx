// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { sharedScopeDisplay } from "@/common/share/shareScope";

import type { ShareScope } from "@/types/share";

import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui";

interface ShareScopeIconProps {
    shareScope?: ShareScope | null;
}

export function ShareScopeIcon({ shareScope }: Readonly<ShareScopeIconProps>) {
    const shared = sharedScopeDisplay(shareScope);
    if (!shared) return null;
    const Icon = shared.icon;
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <span className="inline-flex shrink-0 cursor-default">
                    <Icon role="img" aria-label={shared.label} className="h-4 w-4 text-(--secondary-text-wMain)" />
                </span>
            </TooltipTrigger>
            <TooltipContent>{shared.label}</TooltipContent>
        </Tooltip>
    );
}
