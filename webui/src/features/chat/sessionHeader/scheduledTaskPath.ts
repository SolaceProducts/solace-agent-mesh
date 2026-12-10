// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export function scheduledTaskPath(scheduledTaskId: string): string {
    return `/scheduled-tasks?taskId=${encodeURIComponent(scheduledTaskId)}`;
}
