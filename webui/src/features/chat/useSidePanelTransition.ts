// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef, useState } from "react";

export function useSidePanelTransition(durationMs: number) {
    const [isTransitioning, setIsTransitioning] = useState(false);
    const isTransitioningRef = useRef(false);
    const endTimerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);

    const startTransition = useCallback(() => {
        isTransitioningRef.current = true;
        setIsTransitioning(true);
        clearTimeout(endTimerRef.current);
        endTimerRef.current = setTimeout(() => {
            isTransitioningRef.current = false;
            setIsTransitioning(false);
        }, durationMs);
    }, [durationMs]);

    useEffect(() => () => clearTimeout(endTimerRef.current), []);

    return { isTransitioning, isTransitioningRef, startTransition };
}
