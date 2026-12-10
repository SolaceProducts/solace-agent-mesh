// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import type { ApiError } from "@/api/client";

import { volumeKeys } from "./keys";
import * as volumeService from "./service";
import type { CreateVolumeRequest } from "./types";

const MAX_RETRIES = 2;

export function retryUnlessClientError(failureCount: number, error: unknown): boolean {
    const status = (error as ApiError | null)?.status;
    if (status !== undefined && status >= 400 && status < 500) return false;
    return failureCount < MAX_RETRIES;
}

export function useVolumes() {
    return useQuery({ queryKey: volumeKeys.list(), queryFn: volumeService.fetchVolumes, refetchOnMount: "always", retry: retryUnlessClientError });
}

export function useSessionVolumes(sessionId: string | undefined) {
    return useQuery({ queryKey: volumeKeys.session(sessionId ?? ""), queryFn: sessionId ? () => volumeService.fetchSessionVolumes(sessionId) : skipToken, refetchOnMount: "always", retry: retryUnlessClientError });
}

export function useVolumeUsage() {
    return useQuery({ queryKey: volumeKeys.usage(), queryFn: volumeService.fetchVolumeUsage, refetchOnMount: "always", retry: retryUnlessClientError });
}

export function useVolumeFiles(volumeId: string | undefined) {
    return useQuery({ queryKey: volumeKeys.files(volumeId ?? ""), queryFn: volumeId ? ({ signal }) => volumeService.fetchVolumeFiles(volumeId, signal) : skipToken, refetchOnMount: "always", retry: retryUnlessClientError });
}

export function useDownloadVolumeFile(onDownloaded: (blob: Blob, path: string) => void) {
    return useMutation({
        mutationFn: ({ volumeId, path }: { volumeId: string; path: string }) => volumeService.downloadVolumeFile(volumeId, path),
        onSuccess: (blob, { path }) => onDownloaded(blob, path),
    });
}

export function useCreateVolume() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: (body: CreateVolumeRequest) => volumeService.createVolume(body),
        onSettled: () => {
            queryClient.invalidateQueries({ queryKey: volumeKeys.list() });
            queryClient.invalidateQueries({ queryKey: volumeKeys.usage() });
        },
    });
}

export function useDeleteVolume() {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn: (id: string) => volumeService.deleteVolume(id),
        onSuccess: (_result, id) => {
            queryClient.removeQueries({ queryKey: volumeKeys.detail(id) });
        },
        onSettled: () => {
            queryClient.invalidateQueries({ queryKey: volumeKeys.list() });
            queryClient.invalidateQueries({ queryKey: volumeKeys.usage() });
        },
    });
}
