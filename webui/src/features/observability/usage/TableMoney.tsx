// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

import { formatTableMoney, tableMoneyRoundedExact } from "@/utils";

export function TableMoney({ amount }: Readonly<{ amount: string }>) {
    const shown = formatTableMoney(amount);
    const exact = tableMoneyRoundedExact(amount);
    if (!exact) return shown;
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <span>{shown}</span>
            </TooltipTrigger>
            <TooltipContent>{exact}</TooltipContent>
        </Tooltip>
    );
}
