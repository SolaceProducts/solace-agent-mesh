// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { PAGE_COMMON_CLASSES } from "@/common/layout";

import { cn } from "@/utils/cnTailwind";

import { defineStepper } from "@/ui/stepper";

export const ENTRYPOINT_WIZARD_STEPS = [
    { id: "broker" as const, title: "Event Broker Credentials" },
    { id: "rules" as const, title: "Event Rules" },
    { id: "summary" as const, title: "Summary" },
] as const;

export type EntrypointWizardStep = (typeof ENTRYPOINT_WIZARD_STEPS)[number]["id"];

export const ENTRYPOINT_WIZARD_STEP_ORDER: readonly EntrypointWizardStep[] = ENTRYPOINT_WIZARD_STEPS.map(step => step.id);

export const { Stepper: EntrypointStepper } = defineStepper(...ENTRYPOINT_WIZARD_STEPS);

export const stepFillsPane = (step: EntrypointWizardStep | undefined): boolean => step === "rules";

export const stepPageClasses = (step: EntrypointWizardStep | undefined): string => (stepFillsPane(step) ? "flex min-h-0 w-full flex-1 flex-col leading-5.25" : PAGE_COMMON_CLASSES);

const WIZARD_PANE_TOP_PADDING = "sm:pt-4";

export const wizardEditorPaneClasses = (step: EntrypointWizardStep | undefined): string | undefined => (step ? cn(WIZARD_PANE_TOP_PADDING, stepFillsPane(step) && "flex flex-col") : undefined);

export const wizardViewPaneClasses = (isWizardType: boolean, fillsPane: boolean): string => cn(fillsPane ? "flex min-h-0 flex-1 flex-col" : "flex min-h-full flex-col", isWizardType && WIZARD_PANE_TOP_PADDING);

export const sectionTitleClasses = (isWizard: boolean): string => cn("pb-2.5 font-semibold", isWizard ? "text-base" : "text-lg");

export const isEntrypointWizardType = (type: string | null | undefined): boolean => type === "event_mesh";

export const entrypointStepTitle = (step: EntrypointWizardStep): string => ENTRYPOINT_WIZARD_STEPS.find(candidate => candidate.id === step)?.title ?? step;

export const entrypointStepIndex = (step: EntrypointWizardStep): number => ENTRYPOINT_WIZARD_STEP_ORDER.indexOf(step);
