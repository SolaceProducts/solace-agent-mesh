// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api, apiErrorFromResponse } from "@/api/client";
import { fetchAllPages, type PaginatedResponse } from "@/api/common";

import type { CreateVolumeRequest, Volume, VolumeFile, VolumeUsage } from "./types";

export async function fetchVolumes(): Promise<Volume[]> {
    return fetchAllPages(({ pageNumber, pageSize }) => api.webui.get<PaginatedResponse<Volume>>(`/api/v1/volumes?pageNumber=${pageNumber}&pageSize=${pageSize}`));
}

export async function fetchSessionVolumes(sessionId: string): Promise<Volume[]> {
    return fetchAllPages(({ pageNumber, pageSize }) => api.webui.get<PaginatedResponse<Volume>>(`/api/v1/volumes?sessionId=${encodeURIComponent(sessionId)}&pageNumber=${pageNumber}&pageSize=${pageSize}`));
}

export async function fetchVolumeUsage(): Promise<VolumeUsage> {
    return api.webui.get(`/api/v1/user/volumes/usage`);
}

const VOLUME_FILES_PAGE_SIZE = 100;
const VOLUME_FILES_MAX_PAGES = 1000;
const VOLUME_FILES_CONCURRENCY = 4;

const DOWNLOAD_INTERRUPTED_MESSAGE = "The download was interrupted. Try again.";

function fetchVolumeFilesPage(id: string, pageNumber: number, signal?: AbortSignal): Promise<PaginatedResponse<VolumeFile>> {
    return api.webui.get<PaginatedResponse<VolumeFile>>(`/api/v1/volumes/${encodeURIComponent(id)}/files?pageNumber=${pageNumber}&pageSize=${VOLUME_FILES_PAGE_SIZE}`, { signal });
}

export async function fetchVolumeFiles(id: string, signal?: AbortSignal): Promise<VolumeFile[]> {
    const first = await fetchVolumeFilesPage(id, 1, signal);
    const totalPages = Math.min(first.meta?.pagination?.totalPages ?? 1, VOLUME_FILES_MAX_PAGES);
    const pages: PaginatedResponse<VolumeFile>[] = [first];
    let nextPage = 2;
    const fetchRemainingPages = async () => {
        while (nextPage <= totalPages) {
            const pageNumber = nextPage++;
            pages[pageNumber - 1] = await fetchVolumeFilesPage(id, pageNumber, signal);
        }
    };
    const workers = Math.min(VOLUME_FILES_CONCURRENCY, Math.max(totalPages - 1, 0));
    await Promise.all(Array.from({ length: workers }, fetchRemainingPages));

    const byPath = new Map<string, VolumeFile>();
    for (const page of pages) {
        for (const file of page.data ?? []) byPath.set(file.path, file);
    }
    return [...byPath.values()];
}

export async function downloadVolumeFile(id: string, path: string): Promise<Blob> {
    const response = await api.webui.get(`/api/v1/volumes/${encodeURIComponent(id)}/files/download?path=${encodeURIComponent(path)}`, { fullResponse: true });
    if (!response.ok) throw await apiErrorFromResponse(response);
    try {
        return await response.blob();
    } catch (error) {
        if (error instanceof TypeError) throw new Error(DOWNLOAD_INTERRUPTED_MESSAGE, { cause: error });
        throw error;
    }
}

export async function createVolume(body: CreateVolumeRequest): Promise<Volume> {
    return api.webui.post(`/api/v1/volumes`, body);
}

export async function deleteVolume(id: string): Promise<void> {
    await api.webui.delete(`/api/v1/volumes/${encodeURIComponent(id)}`);
}
