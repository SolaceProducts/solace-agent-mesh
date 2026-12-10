// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api, type ApiError } from "@/api/client";

import type { ModelCatalogEntry, ModelPricing, ModelType } from "./types";

export interface ModelData {
    alias: string;
    provider: string;
    modelName: string;
    apiBase: string | null;
    description: string | null;
    authType: string;
    authConfig: Record<string, unknown>;
    modelParams: Record<string, unknown>;
    maxInputTokens: number | null;
    pricing?: ModelPricing;
}

export interface CreateModelData extends ModelData {
    modelType?: ModelType;
}

export interface TestConnectionRequest {
    modelId?: string;
    provider?: string;
    modelName?: string;
    apiBase?: string;
    authConfig: Record<string, unknown>;
    modelParams: Record<string, unknown>;
    modelType?: ModelType;
}

export interface TestConnectionResponse {
    success: boolean;
    message: string;
}

export interface AzureWorkloadIdentitySubject {
    issuer: string;
    namespace: string;
    serviceAccount: string;
    audiences: string[];
}

export async function fetchModelCatalogEntry(provider: string, modelName: string, modelType: ModelType): Promise<ModelCatalogEntry | null> {
    const query = new URLSearchParams({ provider, modelName, modelType }).toString();
    try {
        const entry = await api.platform.get<ModelCatalogEntry>(`/api/internal/platform/modelCatalog/entry?${query}`);
        return { ...entry, dataAsOf: entry.dataAsOf || null };
    } catch (error) {
        if ((error as ApiError).status === 404) return null;
        throw error;
    }
}
