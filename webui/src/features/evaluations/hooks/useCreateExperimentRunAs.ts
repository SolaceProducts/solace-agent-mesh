// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useRef, useState } from "react";

import { RUN_AS_CHOICE_REQUIRED_MESSAGE } from "@/utils/runAsMessages";

import { preferredRunAs, useExperimentRunAs } from "./useExperimentRunAs";

export function useCreateExperimentRunAs(isClone: boolean) {
    const choices = useExperimentRunAs();
    const [runAs, setRunAs] = useState("");
    const [clonedRunAs, setClonedRunAs] = useState<string | null | undefined>(isClone ? undefined : null);
    const prefilledRef = useRef(false);
    const [requiredShown, setRequiredShown] = useState(false);

    useEffect(() => {
        if (prefilledRef.current || !choices.enabled || !choices.isLoaded || clonedRunAs === undefined) return;
        prefilledRef.current = true;
        setRunAs(current => current || preferredRunAs(choices.accounts, choices.defaultSub, clonedRunAs));
    }, [choices, clonedRunAs]);

    const missing = choices.enabled && !runAs;

    const refuseIfMissing = () => {
        if (missing) setRequiredShown(true);
        return missing;
    };

    return {
        choices,
        runAs,
        setRunAs,
        setClonedRunAs,
        refuseIfMissing,
        error: requiredShown && missing ? RUN_AS_CHOICE_REQUIRED_MESSAGE : undefined,
        payload: choices.enabled && runAs ? { runAs } : {},
    };
}
