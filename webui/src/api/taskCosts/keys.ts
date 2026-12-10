// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const taskCostKeys = {
    all: ["taskCosts"] as const,
    traces: (traceIds: readonly string[], revision: string) => [...taskCostKeys.all, "traces", traceIds.join(","), revision] as const,
};
