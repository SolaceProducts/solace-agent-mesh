// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useEffect } from "react";

import { ENTRYPOINT_WIZARD_STEPS, EntrypointStepper, type EntrypointWizardStep } from "./entrypointWizard";

interface StepperSyncProps {
    methods: { goTo: (step: EntrypointWizardStep) => void; current: { id: string } };
    step: EntrypointWizardStep;
}

const StepperSync = ({ methods, step }: StepperSyncProps) => {
    useEffect(() => {
        if (methods.current.id !== step) methods.goTo(step);
    }, [methods, step]);
    return null;
};

interface EntrypointWizardFrameProps {
    step: EntrypointWizardStep;
    onSelectStep: (target: EntrypointWizardStep) => void;
    children: ReactNode;
}

export const EntrypointWizardFrame = ({ step, onSelectStep, children }: EntrypointWizardFrameProps) => (
    <EntrypointStepper.Provider variant="horizontal" labelOrientation="horizontal" defaultStep={step} className="flex min-h-0 flex-1 flex-col">
        {({ methods }) => (
            <>
                <StepperSync methods={methods} step={step} />
                <div className="shrink-0 px-8 pt-6" data-testid="entrypointWizardSteps">
                    <EntrypointStepper.Navigation>
                        {ENTRYPOINT_WIZARD_STEPS.map(wizardStep => (
                            <EntrypointStepper.Step key={wizardStep.id} of={wizardStep.id} onClick={() => onSelectStep(wizardStep.id)} data-testid={`wizardStep-${wizardStep.id}`}>
                                <EntrypointStepper.Title>{wizardStep.title}</EntrypointStepper.Title>
                            </EntrypointStepper.Step>
                        ))}
                    </EntrypointStepper.Navigation>
                </div>
                <EntrypointStepper.Panel className="flex min-h-0 flex-1 flex-col">{children}</EntrypointStepper.Panel>
            </>
        )}
    </EntrypointStepper.Provider>
);
