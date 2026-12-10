// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef, useState } from "react";

import { useArtifactShares, useArtifactShareUsers, useCreateArtifactShare, useUpdateArtifactShare } from "@/api/artifactShare";

import { DEFAULT_GENERAL_ACCESS, PRIVATE_LINK_COPIED_MESSAGE, type ShareFooterVariant } from "@/common/share/generalAccess";
import type { ShareNotify } from "@/common/share/types";
import { useCopiedFeedback } from "@/common/share/useCopiedFeedback";
import { LINK_COPIED_MESSAGE, LINK_NOT_COPIED_MESSAGE } from "@/common/share/useCopyLink";

import { copyDeferredToClipboard, copyToClipboard } from "@/utils/clipboard";

import type { ArtifactShare, ArtifactShareUser } from "@/types/artifactShare";
import type { ShareGeneralAccess } from "@/types/share";

interface UseArtifactShareLinkOptions {
    sessionId: string;
    filename: string;
    isOpen: boolean;
    onNotify?: ShareNotify;
}

export interface UseArtifactShareLinkResult {
    shareLink: ArtifactShare | null;
    generalAccess: ShareGeneralAccess;
    invitees: ArtifactShareUser[];
    isLoading: boolean;
    loadFailed: boolean;
    isAccessKnown: boolean;
    isCopying: boolean;
    copied: boolean;
    isUpdatingGeneralAccess: boolean;
    ensureLink: () => Promise<ArtifactShare | null>;
    copyLink: (variant: ShareFooterVariant) => Promise<void>;
    changeGeneralAccess: (generalAccess: ShareGeneralAccess) => Promise<boolean>;
}

const GENERAL_ACCESS_CHANGED_MESSAGE: Record<ShareGeneralAccess, string> = {
    invited: "Only people invited can open this link now",
    organization: "Anyone in your organization with the link can view now",
};

const NO_INVITEES: ArtifactShareUser[] = [];

export const errorText = (error: unknown, fallback = "unknown error") => (error instanceof Error && error.message ? error.message : fallback);

async function copyWhenReady(urlPromise: Promise<string>): Promise<boolean> {
    const deferredCopy = copyDeferredToClipboard(urlPromise).catch(() => false);
    const url = await urlPromise;
    return (await deferredCopy) || copyToClipboard(url);
}

export function useArtifactShareLink({ sessionId, filename, isOpen, onNotify }: UseArtifactShareLinkOptions): UseArtifactShareLinkResult {
    const sharesQuery = useArtifactShares({ sessionId, filename }, { enabled: isOpen });
    const shareLink = sharesQuery.data?.data[0] ?? null;
    const usersQuery = useArtifactShareUsers(isOpen ? shareLink?.id : undefined);
    const createShare = useCreateArtifactShare();
    const updateShare = useUpdateArtifactShare();
    const { copied, markCopied, reset: resetCopied } = useCopiedFeedback();
    const isLoading = sharesQuery.isLoading || (!!shareLink && usersQuery.isLoading);
    const loadFailed = sharesQuery.isError || usersQuery.isError;
    const isLinkUnknown = isLoading || loadFailed;
    const [isCopying, setIsCopying] = useState(false);

    useEffect(() => {
        if (isOpen) resetCopied();
    }, [isOpen, resetCopied]);

    const inFlightCreate = useRef<{ key: string; pending: Promise<ArtifactShare> } | null>(null);

    const createLink = useCallback(
        (generalAccess?: ShareGeneralAccess): Promise<ArtifactShare> => {
            const key = `${sessionId}\u0000${filename}`;
            if (inFlightCreate.current?.key === key) return inFlightCreate.current.pending;
            const pending = createShare.mutateAsync(generalAccess ? { sessionId, filename, generalAccess } : { sessionId, filename }).finally(() => {
                if (inFlightCreate.current?.pending === pending) inFlightCreate.current = null;
            });
            inFlightCreate.current = { key, pending };
            return pending;
        },
        [createShare, sessionId, filename]
    );

    const ensureLink = useCallback(async (): Promise<ArtifactShare | null> => {
        if (shareLink) return shareLink;
        try {
            return await createLink();
        } catch (error) {
            onNotify?.(`Couldn't create the link: ${errorText(error)}`, "warning");
            return null;
        }
    }, [shareLink, createLink, onNotify]);

    const copyLink = useCallback(
        async (variant: ShareFooterVariant) => {
            if (isLinkUnknown) return;
            setIsCopying(true);
            try {
                const urlPromise = shareLink ? Promise.resolve(shareLink.shareUrl) : createLink().then(link => link.shareUrl);
                if (await copyWhenReady(urlPromise)) {
                    markCopied();
                    const isPrivate = variant === "private";
                    onNotify?.(isPrivate ? PRIVATE_LINK_COPIED_MESSAGE : LINK_COPIED_MESSAGE, isPrivate ? "info" : "success");
                } else {
                    onNotify?.(LINK_NOT_COPIED_MESSAGE, "warning");
                }
            } catch (error) {
                onNotify?.(`Couldn't create the link: ${errorText(error)}`, "warning");
            } finally {
                setIsCopying(false);
            }
        },
        [shareLink, isLinkUnknown, createLink, markCopied, onNotify]
    );

    const changeGeneralAccess = useCallback(
        async (generalAccess: ShareGeneralAccess): Promise<boolean> => {
            if (isLinkUnknown) return false;
            if (!shareLink && generalAccess === DEFAULT_GENERAL_ACCESS) return true;
            try {
                const link = shareLink ?? (await createLink(generalAccess));
                if (shareLink || link.generalAccess !== generalAccess) {
                    await updateShare.mutateAsync({ shareId: link.id, patch: { generalAccess } });
                }
                onNotify?.(GENERAL_ACCESS_CHANGED_MESSAGE[generalAccess], "success");
                return true;
            } catch (error) {
                onNotify?.(`Couldn't change general access: ${errorText(error)}`, "warning");
                return false;
            }
        },
        [shareLink, isLinkUnknown, updateShare, createLink, onNotify]
    );

    return {
        shareLink,
        generalAccess: shareLink?.generalAccess ?? DEFAULT_GENERAL_ACCESS,
        invitees: usersQuery.data?.data ?? NO_INVITEES,
        isLoading,
        loadFailed,
        isAccessKnown: !isLinkUnknown,
        isCopying,
        copied,
        isUpdatingGeneralAccess: updateShare.isPending || createShare.isPending,
        ensureLink,
        copyLink,
        changeGeneralAccess,
    };
}
