// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { memoryKeys } from "./keys";
import * as memoryService from "./service";
import type { CreateMemoryRequest, UpdateMemoryRequest, UpdateMemoryReviewRequest } from "./types";

export function useMemories() {
    return useQuery({ queryKey: memoryKeys.list(), queryFn: memoryService.fetchMemories, refetchOnMount: "always" });
}

export function useMemorySettings() {
    return useQuery({ queryKey: memoryKeys.settings(), queryFn: memoryService.fetchMemorySettings, refetchOnMount: "always", retry: 1 });
}

export function useMemoryAudit(enabled = true) {
    return useQuery({ queryKey: memoryKeys.audit(), queryFn: memoryService.fetchMemoryAudit, enabled, refetchOnMount: "always" });
}

export function useMemoryReviews(enabled = true) {
    return useQuery({ queryKey: memoryKeys.reviews(), queryFn: memoryService.fetchMemoryReviews, enabled, refetchOnMount: "always" });
}

function useInvalidatingMutation<TVariables, TResult>(mutationFn: (vars: TVariables) => Promise<TResult>, onError?: (error: unknown, variables: TVariables) => void) {
    const queryClient = useQueryClient();
    return useMutation({
        mutationFn,
        onError,
        onSettled: () => {
            queryClient.invalidateQueries({ queryKey: memoryKeys.all });
        },
    });
}

export function useCreateMemory() {
    return useInvalidatingMutation((body: CreateMemoryRequest) => memoryService.createMemory(body));
}

export function useUpdateMemory() {
    return useInvalidatingMutation(({ id, body }: { id: string; body: UpdateMemoryRequest }) => memoryService.updateMemory(id, body));
}

export function useDeleteMemory(onError?: (error: unknown, id: string) => void) {
    return useInvalidatingMutation((id: string) => memoryService.deleteMemory(id), onError);
}

export function useEraseMemories() {
    return useInvalidatingMutation(() => memoryService.eraseMemories());
}

export function useUpdateMemorySettings(onError?: (error: unknown, enabled: boolean) => void) {
    return useInvalidatingMutation((enabled: boolean) => memoryService.updateMemorySettings(enabled), onError);
}

export function useReviewMemory(onError?: (error: unknown) => void) {
    return useInvalidatingMutation(({ id, body }: { id: string; body: UpdateMemoryReviewRequest }) => memoryService.reviewMemory(id, body), onError);
}
