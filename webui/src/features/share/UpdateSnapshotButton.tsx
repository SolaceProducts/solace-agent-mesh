// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Loader2, RefreshCw } from "lucide-react";

import { Button } from "@/ui";

import { UPDATE_SNAPSHOT_LABEL } from "./shareAccess";

interface UpdateSnapshotButtonProps {
    isPending: boolean;
    onClick: () => void | Promise<void>;
}

export function UpdateSnapshotButton({ isPending, onClick }: Readonly<UpdateSnapshotButtonProps>) {
    return (
        <Button variant="outline" size="sm" onClick={onClick} disabled={isPending} className="flex-shrink-0">
            {isPending ? <Loader2 className="h-4 w-4 animate-spin" /> : <RefreshCw className="h-4 w-4" />}
            {UPDATE_SNAPSHOT_LABEL}
        </Button>
    );
}
