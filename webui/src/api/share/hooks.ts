// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";
import { skipToken, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { sessionKeys } from "@/api/sessions/keys";

import { useCacheUserId } from "@/hooks/useCacheUserId";

import { shareScopeOfLink } from "@/common/share/shareScope";

import type { BatchAddShareUsersRequest, BatchDeleteShareUsersRequest, CreateShareLinkRequest, SharedSessionView, SharedWithMeItem, ShareGeneralAccess, ShareLink, ShareUsersResponse, UpdateShareLinkRequest } from "../../types/share";
import type { ApiError } from "../client";

import { shareKeys } from "./keys";
import * as shareService from "./service";

interface ShareQueryOptions {
    refetchOnFocus?: boolean;
}

const focusRefetch = (options?: ShareQueryOptions) => (options?.refetchOnFocus ? "always" : true);

export function useShareLink(sessionId: string, options?: ShareQueryOptions) {
    return useQuery({
        queryKey: shareKeys.link(sessionId),
        queryFn: () => shareService.getShareLinkForSession(sessionId),
        enabled: !!sessionId,
        refetchOnWindowFocus: focusRefetch(options),
    });
}

export function useShareLinks(params?: { pageNumber?: number; pageSize?: number; search?: string }) {
    return useQuery({
        queryKey: shareKeys.list(params),
        queryFn: () => shareService.listShareLinks(params),
    });
}

export function useSharedWithMe(options?: { enabled?: boolean }) {
    const userId = useCacheUserId();
    return useQuery({
        queryKey: shareKeys.sharedWithMe(userId),
        queryFn: shareService.listSharedWithMe,
        enabled: options?.enabled ?? true,
        staleTime: 0,
    });
}

const MAX_QUERY_RETRIES = 3;

const isClientError = (error: unknown): boolean => {
    const status = (error as ApiError | null)?.status;
    return typeof status === "number" && status >= 400 && status < 500;
};

const retryUnlessClientError = (failureCount: number, error: unknown) => !isClientError(error) && failureCount < MAX_QUERY_RETRIES;

export function useShareUsers(shareId: string | undefined, options?: ShareQueryOptions) {
    return useQuery({
        queryKey: shareKeys.users(shareId ?? ""),
        queryFn: shareId ? () => shareService.getShareUsers(shareId) : skipToken,
        retry: retryUnlessClientError,
        refetchOnWindowFocus: focusRefetch(options),
    });
}

export function useSessionShareScope(sessionId: string) {
    const linkQuery = useShareLink(sessionId);
    const link = linkQuery.data;
    const usersQuery = useShareUsers(link?.id);
    const { isLoading: linkLoading, error: linkError, refetch: refetchLink } = linkQuery;
    const { isLoading: usersLoading, error: usersError, refetch: refetchUsers } = usersQuery;
    return useMemo(
        () => ({
            data: shareScopeOfLink(link, usersQuery.data),
            isLoading: linkLoading || usersLoading,
            error: linkError ?? usersError,
            refetch: async () => {
                await Promise.all(link ? [refetchLink(), refetchUsers()] : [refetchLink()]);
            },
        }),
        [link, usersQuery.data, linkLoading, usersLoading, linkError, usersError, refetchLink, refetchUsers]
    );
}

export function useSharedSessionView(shareId: string, previewInviteeId: string | null = null) {
    return useQuery({
        queryKey: shareKeys.viewAs(shareId, previewInviteeId),
        queryFn: () => shareService.viewSharedSession(shareId, previewInviteeId),
        enabled: !!shareId,
        staleTime: 0,
        gcTime: 0,
        retry: retryUnlessClientError,
    });
}

export function useCreateShareLink() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ sessionId, options }: { sessionId: string; options?: CreateShareLinkRequest }) => shareService.createShareLink(sessionId, options),
        onSuccess: (link, { sessionId }) => {
            queryClient.setQueryData<ShareLink | null>(shareKeys.link(sessionId), link);
            queryClient.invalidateQueries({ queryKey: shareKeys.lists() });
            queryClient.invalidateQueries({ queryKey: sessionKeys.lists() });
        },
    });
}

export function useUpdateShareLink() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ shareId, options }: { shareId: string; options: UpdateShareLinkRequest }) => shareService.updateShareLink(shareId, options),
        onSuccess: () => {
            queryClient.invalidateQueries({ queryKey: shareKeys.all });
            queryClient.invalidateQueries({ queryKey: sessionKeys.lists() });
        },
    });
}

export function useUpdateShareGeneralAccess() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ shareId, generalAccess }: { shareId: string; generalAccess: ShareGeneralAccess }) => shareService.updateShareLink(shareId, { generalAccess }),
        onSuccess: (link, { shareId, generalAccess }) => {
            if (link?.sessionId) {
                queryClient.setQueryData<ShareLink | null>(shareKeys.link(link.sessionId), prev => (prev ? { ...prev, ...link, generalAccess } : link));
            }
            queryClient.setQueryData<ShareUsersResponse>(shareKeys.users(shareId), prev => (prev ? { ...prev, generalAccess } : prev));
            queryClient.setQueriesData<SharedSessionView>({ queryKey: shareKeys.view(shareId) }, prev => (prev ? { ...prev, generalAccess } : prev));
            queryClient.invalidateQueries({ queryKey: shareKeys.lists() });
            queryClient.invalidateQueries({ queryKey: sessionKeys.lists() });
        },
    });
}

export function useAddShareUsers() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ shareId, data }: { shareId: string; data: BatchAddShareUsersRequest }) => shareService.addShareUsers(shareId, data),
        onSuccess: (_, { shareId }) => {
            queryClient.invalidateQueries({ queryKey: shareKeys.users(shareId) });
            queryClient.invalidateQueries({ queryKey: sessionKeys.lists() });
        },
    });
}

export function useDeleteShareUsers() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ shareId, data }: { shareId: string; data: BatchDeleteShareUsersRequest }) => shareService.deleteShareUsers(shareId, data),
        onSuccess: (_, { shareId, data }) => {
            const removed = new Set(data.userEmails);
            queryClient.setQueryData<ShareUsersResponse>(shareKeys.users(shareId), prev => (prev ? { ...prev, users: prev.users.filter(u => !removed.has(u.userEmail)) } : prev));
            queryClient.invalidateQueries({ queryKey: shareKeys.users(shareId) });
            queryClient.invalidateQueries({ queryKey: sessionKeys.lists() });
        },
    });
}

export function useMarkShareViewed() {
    const queryClient = useQueryClient();
    const userId = useCacheUserId();

    return useMutation({
        mutationFn: (shareId: string) => shareService.markShareViewed(shareId),
        onSuccess: ({ viewedAt }, shareId) => {
            queryClient.setQueryData<SharedWithMeItem[]>(shareKeys.sharedWithMe(userId), items => items?.map(item => (item.id === shareId ? { ...item, viewedAt } : item)));
        },
    });
}

export function useUpdateShareSnapshot() {
    const queryClient = useQueryClient();

    return useMutation({
        mutationFn: ({ shareId, userEmail }: { shareId: string; userEmail?: string }) => shareService.updateShareSnapshot(shareId, userEmail),
        onSuccess: (_, { shareId }) => {
            queryClient.invalidateQueries({ queryKey: shareKeys.users(shareId) });
            queryClient.invalidateQueries({ queryKey: shareKeys.view(shareId) });
            queryClient.invalidateQueries({ queryKey: shareKeys.links() });
        },
    });
}

export function useForkSharedChat() {
    return useMutation({
        mutationFn: (shareId: string) => shareService.forkSharedChat(shareId),
    });
}
