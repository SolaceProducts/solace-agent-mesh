// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useState } from "react";

import { useCreateShareLink, useShareLink, useShareUsers, useUpdateShareGeneralAccess } from "@/api/share";

import { DEFAULT_GENERAL_ACCESS, PRIVATE_LINK_COPIED_MESSAGE, type ShareFooterVariant } from "@/common/share/generalAccess";
import type { ShareNotify } from "@/common/share/types";
import { useCopiedFeedback } from "@/common/share/useCopiedFeedback";

import { copyDeferredToClipboard, copyToClipboard } from "@/utils/clipboard";

import type { SharedLinkUserInfo, ShareGeneralAccess, ShareLink } from "@/types/share";

interface UseChatShareLinkOptions {
    sessionId: string;
    isOpen: boolean;
    onNotify?: ShareNotify;
}

export interface UseChatShareLinkResult {
    shareLink: ShareLink | null;
    generalAccess: ShareGeneralAccess;
    invitees: SharedLinkUserInfo[];
    inviteesOwnerEmail?: string;
    isLoading: boolean;
    loadFailed: boolean;
    isAccessKnown: boolean;
    isCopying: boolean;
    copied: boolean;
    isUpdatingGeneralAccess: boolean;
    ensureLink: () => Promise<ShareLink | null>;
    copyLink: (variant: ShareFooterVariant) => Promise<void>;
    changeGeneralAccess: (generalAccess: ShareGeneralAccess) => Promise<boolean>;
}

const GENERAL_ACCESS_CHANGED_MESSAGE: Record<ShareGeneralAccess, string> = {
    invited: "Only people invited can open this link now",
    organization: "Anyone in your organization with the link can view now",
};

async function copyWhenReady(urlPromise: Promise<string>): Promise<boolean> {
    const deferredCopy = copyDeferredToClipboard(urlPromise).catch(() => false);
    const url = await urlPromise;
    return (await deferredCopy) || copyToClipboard(url);
}

const NO_INVITEES: SharedLinkUserInfo[] = [];

const errorText = (error: unknown, fallback: string) => (error instanceof Error && error.message ? error.message : fallback);

export function useChatShareLink({ sessionId, isOpen, onNotify }: UseChatShareLinkOptions): UseChatShareLinkResult {
    const shareLinkQuery = useShareLink(sessionId, { refetchOnFocus: isOpen });
    const createLink = useCreateShareLink();
    const updateGeneralAccess = useUpdateShareGeneralAccess();
    const { copied, markCopied, reset: resetCopied } = useCopiedFeedback();

    const [isCopying, setIsCopying] = useState(false);

    const shareLink = shareLinkQuery.data ?? null;
    const usersQuery = useShareUsers(shareLink?.id, { refetchOnFocus: isOpen });
    const isLoading = shareLinkQuery.isLoading || (!!shareLink && usersQuery.isLoading);
    const loadFailed = shareLinkQuery.isError || usersQuery.isError;
    const isLinkUnknown = isLoading || loadFailed;
    const refetchShareLink = shareLinkQuery.refetch;
    const refetchUsers = usersQuery.refetch;
    const hasLinkId = !!shareLink?.id;

    useEffect(() => {
        if (!isOpen) return;
        resetCopied();
        refetchShareLink();
    }, [isOpen, resetCopied, refetchShareLink]);

    useEffect(() => {
        if (isOpen && hasLinkId) refetchUsers();
    }, [isOpen, hasLinkId, refetchUsers]);

    const createPrivateLink = useCallback(() => createLink.mutateAsync({ sessionId, options: { generalAccess: DEFAULT_GENERAL_ACCESS } }), [createLink, sessionId]);

    const ensureLink = useCallback(async (): Promise<ShareLink | null> => {
        if (shareLink) return shareLink;
        try {
            return await createPrivateLink();
        } catch (error) {
            onNotify?.(`Couldn't create the share link: ${errorText(error, "unknown error")}`, "warning");
            return null;
        }
    }, [shareLink, createPrivateLink, onNotify]);

    const copyLink = useCallback(
        async (variant: ShareFooterVariant) => {
            if (isLinkUnknown) return;
            setIsCopying(true);
            try {
                const didCopy = shareLink ? await copyToClipboard(shareLink.shareUrl) : await copyWhenReady(createPrivateLink().then(link => link.shareUrl));
                if (!didCopy) {
                    onNotify?.("Couldn't copy the link to the clipboard", "warning");
                    return;
                }
                markCopied();
                const isPrivate = variant === "private";
                onNotify?.(isPrivate ? PRIVATE_LINK_COPIED_MESSAGE : "Link copied", isPrivate ? "info" : "success");
            } catch (error) {
                onNotify?.(`Couldn't create the share link: ${errorText(error, "unknown error")}`, "warning");
            } finally {
                setIsCopying(false);
            }
        },
        [shareLink, isLinkUnknown, createPrivateLink, markCopied, onNotify]
    );

    const changeGeneralAccess = useCallback(
        async (generalAccess: ShareGeneralAccess): Promise<boolean> => {
            if (isLinkUnknown) return false;
            if (!shareLink && generalAccess === DEFAULT_GENERAL_ACCESS) return true;
            try {
                if (shareLink) {
                    await updateGeneralAccess.mutateAsync({ shareId: shareLink.id, generalAccess });
                } else {
                    await createLink.mutateAsync({ sessionId, options: { generalAccess } });
                }
                onNotify?.(GENERAL_ACCESS_CHANGED_MESSAGE[generalAccess], "success");
                return true;
            } catch (error) {
                onNotify?.(`Couldn't change general access: ${errorText(error, "unknown error")}`, "warning");
                return false;
            }
        },
        [shareLink, isLinkUnknown, updateGeneralAccess, createLink, sessionId, onNotify]
    );

    const invitees = usersQuery.data?.users ?? NO_INVITEES;
    const generalAccess = shareLink?.generalAccess ?? DEFAULT_GENERAL_ACCESS;
    return {
        shareLink,
        generalAccess,
        invitees,
        inviteesOwnerEmail: usersQuery.data?.ownerEmail,
        isLoading,
        loadFailed,
        isAccessKnown: !isLinkUnknown,
        isCopying,
        copied,
        isUpdatingGeneralAccess: updateGeneralAccess.isPending || createLink.isPending,
        ensureLink,
        copyLink,
        changeGeneralAccess,
    };
}
