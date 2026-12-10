// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fetchAllPages, type PaginatedResponse } from "@/api/common";

import { blobToBase64 } from "@/utils/file";

import type { ArtifactShare, ArtifactShareContent, ArtifactSharedWithMe, ArtifactShareUser, CreateArtifactShareRequest, ListArtifactSharesParams, UpdateArtifactShareRequest } from "@/types/artifactShare";

import { api, getErrorFromResponse } from "../client";

const ARTIFACT_SHARES_BASE = "/api/v1/artifactShares";

export const ARTIFACT_SHARE_PREVIEW_MAX_BYTES = 50 * 1024 * 1024;

export type HttpStatusError = Error & { status?: number };

export function getHttpStatus(error: unknown): number | undefined {
    return error instanceof Error ? (error as HttpStatusError).status : undefined;
}

async function errorFromResponse(response: Response): Promise<HttpStatusError> {
    const error: HttpStatusError = new Error(await getErrorFromResponse(response));
    error.status = response.status;
    return error;
}

function sharePath(shareId: string): string {
    return `${ARTIFACT_SHARES_BASE}/${encodeURIComponent(shareId)}`;
}

export async function createArtifactShare(request: CreateArtifactShareRequest): Promise<ArtifactShare> {
    return api.webui.post<ArtifactShare>(ARTIFACT_SHARES_BASE, request);
}

export async function listArtifactShares(params: ListArtifactSharesParams = {}): Promise<PaginatedResponse<ArtifactShare>> {
    const query = new URLSearchParams();
    if (params.sessionId) query.append("sessionId", params.sessionId);
    if (params.filename) query.append("filename", params.filename);
    if (params.pageNumber != null) query.append("pageNumber", params.pageNumber.toString());
    if (params.pageSize != null) query.append("pageSize", params.pageSize.toString());
    const qs = query.toString();
    return api.webui.get<PaginatedResponse<ArtifactShare>>(qs ? `${ARTIFACT_SHARES_BASE}?${qs}` : ARTIFACT_SHARES_BASE);
}

export async function listArtifactSharesSharedWithMe(): Promise<ArtifactSharedWithMe[]> {
    const items = await fetchAllPages(({ pageNumber, pageSize }) => api.webui.get<PaginatedResponse<ArtifactSharedWithMe>>(`${ARTIFACT_SHARES_BASE}/sharedWithMe?pageNumber=${pageNumber}&pageSize=${pageSize}`));
    const seen = new Set<string>();
    return items.filter(item => !seen.has(item.id) && seen.add(item.id));
}

export async function getArtifactShare(shareId: string): Promise<ArtifactShare> {
    return api.webui.get<ArtifactShare>(sharePath(shareId));
}

async function fetchArtifactShareContent(shareId: string): Promise<Response> {
    const response = await api.webui.get(`${sharePath(shareId)}/content`, { fullResponse: true });
    if (!response.ok) {
        throw await errorFromResponse(response);
    }
    return response;
}

export async function getArtifactShareContent(shareId: string): Promise<ArtifactShareContent> {
    const response = await fetchArtifactShareContent(shareId);
    const contentType = response.headers.get("Content-Type") || "application/octet-stream";
    const mimeType = contentType.split(";")[0].trim();
    const declaredSize = Number(response.headers.get("Content-Length"));
    if (Number.isFinite(declaredSize) && declaredSize > ARTIFACT_SHARE_PREVIEW_MAX_BYTES) {
        await response.body?.cancel().catch(() => undefined);
        return { content: "", mimeType, size: declaredSize, previewSkipped: true };
    }
    const read = await readUpToPreviewLimit(response, mimeType);
    if (!read.blob) {
        return { content: "", mimeType, size: read.size, previewSkipped: true };
    }
    return { content: await blobToBase64(read.blob), mimeType, size: read.blob.size, previewSkipped: false };
}

async function readUpToPreviewLimit(response: Response, mimeType: string): Promise<{ blob: Blob | null; size: number }> {
    if (!response.body) {
        const blob = await response.blob();
        return blob.size > ARTIFACT_SHARE_PREVIEW_MAX_BYTES ? { blob: null, size: blob.size } : { blob, size: blob.size };
    }
    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let size = 0;
    for (;;) {
        const { done, value } = await reader.read();
        if (done) break;
        size += value.byteLength;
        if (size > ARTIFACT_SHARE_PREVIEW_MAX_BYTES) {
            await reader.cancel().catch(() => undefined);
            return { blob: null, size };
        }
        chunks.push(value);
    }
    return { blob: new Blob(chunks as BlobPart[], { type: mimeType }), size };
}

export async function downloadArtifactShareContent(shareId: string): Promise<Blob> {
    const response = await fetchArtifactShareContent(shareId);
    return response.blob();
}

export async function updateArtifactShare(shareId: string, patch: UpdateArtifactShareRequest): Promise<ArtifactShare> {
    return api.webui.patch<ArtifactShare>(sharePath(shareId), patch);
}

export async function listArtifactShareUsers(shareId: string): Promise<PaginatedResponse<ArtifactShareUser>> {
    return api.webui.get<PaginatedResponse<ArtifactShareUser>>(`${sharePath(shareId)}/users`);
}

export async function addArtifactShareUsers(shareId: string, emails: string[]): Promise<void> {
    await api.webui.post(`${sharePath(shareId)}/users`, {
        shares: emails.map(userEmail => ({ userEmail, accessLevel: "resource_viewer" })),
    });
}

export async function removeArtifactShareUsers(shareId: string, emails: string[]): Promise<void> {
    const init = {
        fullResponse: true as const,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ userEmails: emails }),
    };
    const response = await api.webui.delete(`${sharePath(shareId)}/users`, init);
    if (!response.ok) {
        throw await errorFromResponse(response);
    }
}
