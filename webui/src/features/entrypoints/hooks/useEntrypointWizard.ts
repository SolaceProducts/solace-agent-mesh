// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useState } from "react";

import { ENTRYPOINT_WIZARD_STEP_ORDER, entrypointStepIndex, type EntrypointWizardStep } from "../entrypointWizard";

const LAST_STEP_INDEX = ENTRYPOINT_WIZARD_STEP_ORDER.length - 1;

export interface EntrypointWizard {
    step: EntrypointWizardStep;
    stepIndex: number;
    previousStep: EntrypointWizardStep | null;
    nextStep: EntrypointWizardStep | null;
    isReached: (target: EntrypointWizardStep) => boolean;
    moveTo: (target: EntrypointWizardStep) => void;
}

export const useEntrypointWizard = (allStepsReached: boolean): EntrypointWizard => {
    const [stepIndex, setStepIndex] = useState(0);
    const [furthestIndex, setFurthestIndex] = useState(0);
    const maxReachedIndex = allStepsReached ? LAST_STEP_INDEX : furthestIndex;

    const isReached = useCallback((target: EntrypointWizardStep) => entrypointStepIndex(target) <= maxReachedIndex, [maxReachedIndex]);

    const moveTo = useCallback((target: EntrypointWizardStep) => {
        const index = entrypointStepIndex(target);
        setStepIndex(index);
        setFurthestIndex(previous => Math.max(previous, index));
    }, []);

    return {
        step: ENTRYPOINT_WIZARD_STEP_ORDER[stepIndex],
        stepIndex,
        previousStep: ENTRYPOINT_WIZARD_STEP_ORDER[stepIndex - 1] ?? null,
        nextStep: ENTRYPOINT_WIZARD_STEP_ORDER[stepIndex + 1] ?? null,
        isReached,
        moveTo,
    };
};
