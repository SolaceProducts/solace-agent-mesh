// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type RefObject, useCallback } from "react";

import { ENTRYPOINT_WIZARD_STEP_ORDER, entrypointStepIndex, type EntrypointWizardStep } from "../entrypointWizard";

import type { EntrypointWizard } from "./useEntrypointWizard";

export interface StepValidator {
    validateStep: (step: EntrypointWizardStep) => Promise<boolean>;
}

export const useWizardNavigation = (wizard: EntrypointWizard, validator: RefObject<StepValidator | null>) => {
    const goToNextStep = useCallback(async () => {
        if (wizard.nextStep && (await validator.current?.validateStep(wizard.step))) wizard.moveTo(wizard.nextStep);
    }, [wizard, validator]);

    const selectStep = useCallback(
        async (target: EntrypointWizardStep) => {
            const targetIndex = entrypointStepIndex(target);
            if (targetIndex === wizard.stepIndex || !wizard.isReached(target)) return;
            for (const step of ENTRYPOINT_WIZARD_STEP_ORDER.slice(wizard.stepIndex, targetIndex)) {
                if (!(await validator.current?.validateStep(step))) {
                    wizard.moveTo(step);
                    return;
                }
            }
            wizard.moveTo(target);
        },
        [wizard, validator]
    );

    return { goToNextStep, selectStep };
};
