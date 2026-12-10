// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef, useState } from "react";

const COPIED_FEEDBACK_MS = 2000;

export function useCopiedFeedback() {
    const [copied, setCopied] = useState(false);
    const timerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

    const clearTimer = useCallback(() => {
        if (timerRef.current) clearTimeout(timerRef.current);
        timerRef.current = null;
    }, []);

    useEffect(() => clearTimer, [clearTimer]);

    const markCopied = useCallback(() => {
        clearTimer();
        setCopied(true);
        timerRef.current = setTimeout(() => {
            timerRef.current = null;
            setCopied(false);
        }, COPIED_FEEDBACK_MS);
    }, [clearTimer]);

    const reset = useCallback(() => {
        clearTimer();
        setCopied(false);
    }, [clearTimer]);

    return { copied, markCopied, reset };
}
