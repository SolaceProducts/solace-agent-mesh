// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import type { PaginatedResponse } from "@/api/common";

import type { ArtifactShare, CreateArtifactShareRequest, ListArtifactSharesParams, UpdateArtifactShareRequest } from "@/types/artifactShare";

import { artifactShareKeys } from "./keys";
import * as artifactShareService from "./service";

const MAX_RETRIES = 2;

function retryUnlessClientError(failureCount: number, error: unknown): boolean {
    const status = artifactShareService.getHttpStatus(error);
    if (status !== undefined && status >= 400 && status < 500) return false;
    return failureCount < MAX_RETRIES;
}

export function useArtifactShares(filters: ListArtifactSharesParams, options?: { enabled?: boolean }) {
    return useQuery({
        queryKey: artifactShareKeys.list(filters),
        queryFn: () => artifactShareService.listArtifactShares(filters),
        enabled: options?.enabled ?? true,
        retry: retryUnlessClientError,
        staleTime: 0,
    });
}

export function useArtifactSharesSharedWithMe(options?: { enabled?: boolean }) {
    return useQuery({
        queryKey: artifactShareKeys.sharedWithMe(),
        queryFn: () => artifactShareService.listArtifactSharesSharedWithMe(),
        enabled: options?.enabled ?? true,
        retry: retryUnlessClientError,
        staleTime: 0,
    });
}

export const ARTIFACT_SHARE_POLL_MS = 5000;

export function useArtifactShare(shareId: string | undefined, options?: { poll?: boolean }) {
    return useQuery({
        queryKey: artifactShareKeys.detail(shareId ?? ""),
        queryFn: shareId ? () => artifactShareService.getArtifactShare(shareId) : skipToken,
        retry: retryUnlessClientError,
        refetchInterval: options?.poll ? ARTIFACT_SHARE_POLL_MS : false,
        refetchOnWindowFocus: true,
    });
}

export function useArtifactShareContent(shareId: string | undefined, revision: string | undefined, options?: { enabled?: boolean }) {
    return useQuery({
        queryKey: artifactShareKeys.content(shareId ?? "", revision ?? ""),
        placeholderData: (previous, previousQuery) => (previousQuery?.queryKey[2] === shareId ? previous : undefined),
        queryFn: shareId ? () => artifactShareService.getArtifactShareContent(shareId) : skipToken,
        enabled: options?.enabled ?? true,
        retry: retryUnlessClientError,
    });
}

export function useArtifactShareUsers(shareId: string | undefined) {
    return useQuery({
        queryKey: artifactShareKeys.users(shareId ?? ""),
        queryFn: shareId ? () => artifactShareService.listArtifactShareUsers(shareId) : skipToken,
        retry: retryUnlessClientError,
        staleTime: 0,
    });
}

export function useCreateArtifactShare() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: (request: CreateArtifactShareRequest) => artifactShareService.createArtifactShare(request),
        onError: (_error, request) => {
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.list({ sessionId: request.sessionId, filename: request.filename }) });
        },
        onSuccess: (share, request) => {
            queryClient.setQueryData<ArtifactShare>(artifactShareKeys.detail(share.id), share);
            queryClient.setQueryData<PaginatedResponse<ArtifactShare>>(artifactShareKeys.list({ sessionId: request.sessionId, filename: request.filename }), current => ({
                data: [share, ...(current?.data ?? []).filter(existing => existing.id !== share.id)],
                meta: current?.meta ?? { pagination: { pageNumber: 1, count: 1, pageSize: 1, nextPage: null, totalPages: 1 } },
            }));
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.lists() });
        },
    });
}

export function useUpdateArtifactShare() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: ({ shareId, patch }: { shareId: string; patch: UpdateArtifactShareRequest }) => artifactShareService.updateArtifactShare(shareId, patch),
        onError: (_error, { shareId }) => {
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.detail(shareId) });
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.lists() });
        },
        onSuccess: share => {
            queryClient.setQueryData<ArtifactShare>(artifactShareKeys.detail(share.id), share);
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.lists() });
        },
    });
}

export function useAddArtifactShareUsers() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: ({ shareId, emails }: { shareId: string; emails: string[] }) => artifactShareService.addArtifactShareUsers(shareId, emails),
        onSuccess: (_, { shareId }) => {
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.users(shareId) });
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.sharedWithMe() });
        },
    });
}

export function useRemoveArtifactShareUsers() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: ({ shareId, emails }: { shareId: string; emails: string[] }) => artifactShareService.removeArtifactShareUsers(shareId, emails),
        onSuccess: (_, { shareId }) => {
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.users(shareId) });
            queryClient.invalidateQueries({ queryKey: artifactShareKeys.sharedWithMe() });
        },
    });
}
