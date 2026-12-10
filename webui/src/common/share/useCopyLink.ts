// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect } from "react";

import { copyToClipboard } from "@/utils/clipboard";

import type { ShareNotify } from "./types";
import { useCopiedFeedback } from "./useCopiedFeedback";

export const LINK_COPIED_MESSAGE = "Link copied";
export const LINK_NOT_COPIED_MESSAGE = "Couldn't copy the link to the clipboard";

export function useCopyLink({ url, isOpen, onNotify }: Readonly<{ url: string; isOpen: boolean; onNotify?: ShareNotify }>) {
    const { copied, markCopied, reset } = useCopiedFeedback();

    useEffect(() => {
        if (isOpen) reset();
    }, [isOpen, reset]);

    const copy = useCallback(async () => {
        if (!(await copyToClipboard(url))) {
            onNotify?.(LINK_NOT_COPIED_MESSAGE, "warning");
            return;
        }
        markCopied();
        onNotify?.(LINK_COPIED_MESSAGE, "success");
    }, [url, markCopied, onNotify]);

    return { copied, copy };
}

export function buildAppUrl(path: string, currentHref: string = globalThis.location.href): string {
    return new URL(`#${path}`, currentHref).toString();
}
