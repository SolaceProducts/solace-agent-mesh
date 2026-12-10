// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { ChevronLeft, ChevronRight } from "lucide-react";
import type { MouseEvent } from "react";

import { PageFooter } from "@/common/layout";

import { Button } from "@/ui/button";

import { entrypointStepTitle, type EntrypointWizardStep } from "./entrypointWizard";
import type { EntrypointWizard } from "./hooks";

const ignoringRepeatClicks = (handler: () => void) => (event: MouseEvent) => {
    if (event.detail > 1) {
        event.preventDefault();
        return;
    }
    handler();
};

const WizardBackButton = ({ wizard, disabled = false }: Readonly<{ wizard: EntrypointWizard; disabled?: boolean }>) => {
    const { previousStep, moveTo } = wizard;
    if (!previousStep) return null;
    return (
        <Button data-testid="wizardBack" variant="ghost" onClick={() => moveTo(previousStep)} disabled={disabled} className="gap-1">
            <ChevronLeft className="size-4" />
            Back: {entrypointStepTitle(previousStep)}
        </Button>
    );
};

const WizardNextButton = ({ step, onClick }: Readonly<{ step: EntrypointWizardStep; onClick: () => void }>) => (
    <Button data-testid="wizardNext" onClick={ignoringRepeatClicks(onClick)} className="gap-1">
        Next: {entrypointStepTitle(step)}
        <ChevronRight className="size-4" />
    </Button>
);

interface EntrypointWizardFooterProps {
    isNew: boolean;
    wizard: EntrypointWizard;
    canDeploy: boolean;
    isSubmitDisabled: boolean;
    isBusy: boolean;
    onNext: () => void;
    onCancel: () => void;
    onChooseDeploy: (deploy: boolean) => void;
}

export const EntrypointWizardFooter = ({ isNew, wizard, canDeploy, isSubmitDisabled, isBusy, onNext, onCancel, onChooseDeploy }: EntrypointWizardFooterProps) => (
    <PageFooter className={wizard.previousStep ? "!justify-between" : ""}>
        <WizardBackButton wizard={wizard} disabled={isBusy} />
        <div className="flex items-center gap-2 sm:gap-4">
            <Button data-testid="gatewayCancel" title="Cancel" variant="ghost" onClick={onCancel} disabled={isBusy}>
                Cancel
            </Button>
            {wizard.nextStep ? (
                <WizardNextButton step={wizard.nextStep} onClick={onNext} />
            ) : (
                <>
                    <Button data-testid="saveGatewayButton" type="submit" form="gateway-form" variant={canDeploy ? "outline" : "default"} onClick={ignoringRepeatClicks(() => onChooseDeploy(false))} disabled={isSubmitDisabled}>
                        {isNew ? "Create Entrypoint" : "Save"}
                    </Button>
                    {canDeploy && (
                        <Button data-testid={isNew ? "createAndDeployGatewayButton" : "saveAndDeployGatewayButton"} type="submit" form="gateway-form" onClick={ignoringRepeatClicks(() => onChooseDeploy(true))} disabled={isSubmitDisabled}>
                            {isNew ? "Create and Deploy" : "Save and Deploy"}
                        </Button>
                    )}
                </>
            )}
        </div>
    </PageFooter>
);

interface EntrypointViewFooterProps {
    wizard: EntrypointWizard;
    onClose: () => void;
}

export const EntrypointViewFooter = ({ wizard, onClose }: EntrypointViewFooterProps) => {
    const { nextStep, moveTo } = wizard;
    return (
        <PageFooter className={wizard.previousStep ? "!justify-between" : ""}>
            <WizardBackButton wizard={wizard} />
            <div className="flex items-center gap-2 sm:gap-4">
                <Button variant="outline" testid="closeButton" title="Close" onClick={onClose}>
                    Close
                </Button>
                {nextStep && <WizardNextButton step={nextStep} onClick={() => moveTo(nextStep)} />}
            </div>
        </PageFooter>
    );
};
