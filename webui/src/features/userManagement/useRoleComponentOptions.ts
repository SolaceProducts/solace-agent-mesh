// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useAgents } from "@/api/agents";
import { useWorkflowsQuery } from "@/api/workflows";

import type { ComponentOption } from "./scopeBundles/bundles";

export function useRoleComponentOptions(enabled: boolean) {
    const agentsQuery = useAgents({ enabled });
    const workflowsQuery = useWorkflowsQuery({ enabled });
    const { data: agentData, refetch: refetchAgents } = agentsQuery;
    const { data: workflowData, refetch: refetchWorkflows } = workflowsQuery;
    const error = agentsQuery.error ?? workflowsQuery.error;
    const isLoading = agentsQuery.isLoading || workflowsQuery.isLoading;
    return useMemo(
        () => ({
            data: {
                agents: (agentData ?? []).filter(a => a.id).map<ComponentOption>(a => ({ id: a.id!, name: a.name, description: a.description })),
                workflows: (workflowData ?? []).map<ComponentOption>(w => ({ id: w.id, name: w.displayName || w.name, description: w.description })),
            },
            isLoading,
            error,
            refetch: () => Promise.all([refetchAgents(), refetchWorkflows()]),
        }),
        [agentData, workflowData, isLoading, error, refetchAgents, refetchWorkflows]
    );
}
