// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { entrypointStepTitle, type EntrypointWizardStep } from "./entrypointWizard";

interface EntrypointStepHeadingProps {
    step: EntrypointWizardStep;
    description?: string;
}

export const EntrypointStepHeading = ({ step, description }: EntrypointStepHeadingProps) => (
    <div data-testid="entrypointStepHeading">
        <div className="text-base font-semibold">{entrypointStepTitle(step)}</div>
        {description && <div className="mt-1 text-sm text-(--secondary-text-wMain)">{description}</div>}
    </div>
);
