// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { PaginatedResponse } from "@/api/common";

import type { BatchPromptShareRequest, BatchPromptShareResponse, PromptShareAccessLevel, PromptShareResponse } from "@/types/promptSharing";

import { api } from "../client";

export const getPromptShares = async (promptGroupId: string) => {
    return api.webui.get<PaginatedResponse<PromptShareResponse>>(`/api/v1/prompts/groups/${promptGroupId}/shares`);
};

export const createPromptShares = async (promptGroupId: string, body: BatchPromptShareRequest) => {
    return api.webui.post<BatchPromptShareResponse>(`/api/v1/prompts/groups/${promptGroupId}/shares`, body);
};

const promptShareItemPath = (promptGroupId: string, userEmail: string) => `/api/v1/prompts/groups/${promptGroupId}/shares/${encodeURIComponent(userEmail)}`;

export const updatePromptShare = async (promptGroupId: string, userEmail: string, accessLevel: PromptShareAccessLevel) => {
    return api.webui.patch<PromptShareResponse>(promptShareItemPath(promptGroupId, userEmail), { accessLevel });
};

export const deletePromptShare = async (promptGroupId: string, userEmail: string): Promise<void> => {
    await api.webui.delete(promptShareItemPath(promptGroupId, userEmail));
};
