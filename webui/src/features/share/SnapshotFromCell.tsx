// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Loader2, RefreshCw } from "lucide-react";

import { Button, Tooltip, TooltipContent, TooltipTrigger } from "@/ui";

import { UPDATE_SNAPSHOT_LABEL } from "./shareAccess";
import { SnapshotTimeLabel } from "./SnapshotTimeLabel";

interface SnapshotFromCellProps {
    email: string;
    snapshotTime: string;
    isBehind: boolean;
    isUpdating: boolean;
    disabled: boolean;
    onUpdate: (email: string) => void | Promise<void>;
}

export function SnapshotFromCell({ email, snapshotTime, isBehind, isUpdating, disabled, onUpdate }: Readonly<SnapshotFromCellProps>) {
    return (
        <span className="flex items-center gap-1">
            <SnapshotTimeLabel iso={snapshotTime} className="text-sm text-(--secondary-text-wMain)" />
            {isBehind && (
                <Tooltip>
                    <TooltipTrigger asChild>
                        <Button variant="ghost" size="icon" className="h-6 w-6 shrink-0" aria-label={`Update Snapshot for ${email}`} disabled={disabled} onClick={() => onUpdate(email)}>
                            {isUpdating ? <Loader2 className="h-3.5 w-3.5 animate-spin" /> : <RefreshCw className="h-3.5 w-3.5" />}
                        </Button>
                    </TooltipTrigger>
                    <TooltipContent>{UPDATE_SNAPSHOT_LABEL}</TooltipContent>
                </Tooltip>
            )}
        </span>
    );
}
