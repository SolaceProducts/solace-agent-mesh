// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api } from "@/api/client";
import type { PaginatedResponse } from "@/api/common";

import type { CreateMemoryRequest, MemoryAuditEvent, MemoryEntry, MemorySettings, UpdateMemoryRequest, UpdateMemoryReviewRequest } from "./types";

export async function fetchMemories(): Promise<PaginatedResponse<MemoryEntry>> {
    return api.webui.get(`/api/v1/memories`);
}

export async function createMemory(body: CreateMemoryRequest): Promise<MemoryEntry> {
    return api.webui.post(`/api/v1/memories`, body);
}

export async function updateMemory(id: string, body: UpdateMemoryRequest): Promise<MemoryEntry> {
    return api.webui.patch(`/api/v1/memories/${id}`, body);
}

export async function deleteMemory(id: string): Promise<void> {
    await api.webui.delete(`/api/v1/memories/${id}`);
}

export async function eraseMemories(): Promise<{ deleted: number }> {
    return api.webui.delete(`/api/v1/memories`);
}

export async function fetchMemorySettings(): Promise<MemorySettings> {
    return api.webui.get(`/api/v1/memories/settings`);
}

export async function updateMemorySettings(enabled: boolean): Promise<MemorySettings> {
    return api.webui.put(`/api/v1/memories/settings`, { enabled });
}

export async function fetchMemoryAudit(): Promise<PaginatedResponse<MemoryAuditEvent>> {
    return api.webui.get(`/api/v1/memories/audit`);
}

export async function fetchMemoryReviews(): Promise<PaginatedResponse<MemoryEntry>> {
    return api.webui.get(`/api/v1/memory-reviews`);
}

export async function reviewMemory(id: string, body: UpdateMemoryReviewRequest): Promise<MemoryEntry> {
    return api.webui.patch(`/api/v1/memory-reviews/${id}`, body);
}
