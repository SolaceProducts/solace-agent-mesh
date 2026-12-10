// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api } from "@/api/client";
import type { PaginatedResponse } from "@/api/common";

import type { RunAsAccount, UserProvisionedVia } from "@/types";

export async function listRunAsAccounts(): Promise<RunAsAccount[]> {
    const page = await api.platform.get<PaginatedResponse<RunAsAccount>>("/api/internal/platform/runAsAccounts");
    return page.data;
}

export async function listExperimentRunAsAccounts(): Promise<RunAsAccount[]> {
    const page = await api.platform.get<PaginatedResponse<RunAsAccount>>("/api/internal/platform/evaluations/runAsAccounts");
    return page.data;
}

export interface ListUsersParams {
    pageNumber: number;
    pageSize: number;
    search?: string;
    roleId?: string;
    provisionedVia?: readonly UserProvisionedVia[];
    budgetId?: string;
    sort?: string;
    expandBudget?: boolean;
}

export interface GetUserParams {
    expandBudget?: boolean;
}

export type ComponentAccessTarget = { agentId: string } | { workflowId: string };

export interface ComponentAccessUser {
    id: string;
    displayName: string;
    userName: string;
    email: string;
    isSystemUser: boolean;
}

export interface ComponentAccessPageParams {
    search?: string;
    pageNumber: number;
    pageSize: number;
}

export interface ListClaimMappingsParams {
    pageNumber: number;
    pageSize: number;
    search?: string;
    roleId?: string;
    sort?: string;
}
