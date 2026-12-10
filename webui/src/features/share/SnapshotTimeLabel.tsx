// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui";
import { cn } from "@/utils";

import { formatFullSnapshotTime, formatSnapshotTime } from "./snapshotTime";

interface SnapshotTimeLabelProps {
    iso: string;
    className?: string;
}

export function SnapshotTimeLabel({ iso, className }: Readonly<SnapshotTimeLabelProps>) {
    return (
        <Tooltip>
            <TooltipTrigger type="button" className={cn("inline cursor-default whitespace-nowrap", className)} data-testid="shareSnapshotTime">
                <time dateTime={iso}>{formatSnapshotTime(iso)}</time>
            </TooltipTrigger>
            <TooltipContent>{formatFullSnapshotTime(iso)}</TooltipContent>
        </Tooltip>
    );
}
