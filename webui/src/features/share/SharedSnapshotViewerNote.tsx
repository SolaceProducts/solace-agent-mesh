// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { SnapshotTimeLabel } from "./SnapshotTimeLabel";

interface SharedSnapshotViewerNoteProps {
    snapshotTime: string;
}

export function SharedSnapshotViewerNote({ snapshotTime }: Readonly<SharedSnapshotViewerNoteProps>) {
    return (
        <span className="text-xs text-(--secondary-text-wMain)" data-testid="sharedSnapshotViewerNote">
            You're seeing a snapshot of this chat from <SnapshotTimeLabel iso={snapshotTime} />. The owner may have continued it since.
        </span>
    );
}
