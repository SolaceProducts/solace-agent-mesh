// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { PageLabel, PageSection } from "@/common/layout";

import { matchesConditionalDisplay, valuesWithSchemaDefaults } from "@/utils/conditionalDisplay";

import type { EventRule, GatewayFieldSchema, GatewaySchema } from "@/types";

import { GatewayConfigurationRenderer } from "./common";
import { EntrypointStepHeading } from "./EntrypointStepHeading";
import { EventRuleCardList } from "./EventRuleCard";

interface EntrypointSummaryProps {
    name: string;
    description: string;
    schemaInfo: GatewaySchema;
    values: Record<string, unknown>;
}

export const EntrypointSummary = ({ name, description, schemaInfo, values }: EntrypointSummaryProps) => {
    const effectiveValues = useMemo(() => valuesWithSchemaDefaults(values, schemaInfo.schema), [values, schemaInfo.schema]);
    const rules = (Array.isArray(values.event_rules) ? values.event_rules : []) as EventRule[];
    const showConfigurationField = (fieldConfig: GatewayFieldSchema): boolean => fieldConfig.type !== "event_rules" && matchesConditionalDisplay(fieldConfig.conditionalDisplay, effectiveValues);

    return (
        <div className="flex flex-col gap-8" data-testid="entrypointSummary">
            <EntrypointStepHeading step="summary" />
            <PageSection className="gap-6">
                <div>
                    <PageLabel className="mb-1">Entrypoint Name</PageLabel>
                    <div data-testid="summaryName">{name}</div>
                </div>
                <div>
                    <PageLabel className="mb-1">Description</PageLabel>
                    <div data-testid="summaryDescription">{description}</div>
                </div>
            </PageSection>
            <PageSection className="gap-4">
                <div className="text-base font-semibold">Entrypoint Configuration</div>
                <GatewayConfigurationRenderer schemaInfo={schemaInfo} values={effectiveValues} shouldDisplayField={showConfigurationField} />
            </PageSection>
            <PageSection className="gap-3">
                <div>
                    <div className="text-base font-semibold">Event Rules</div>
                    <div className="mt-1 text-sm text-(--secondary-text-wMain)">Each event rule defines what happens when an event arrives.</div>
                </div>
                <div data-testid="summaryRules">
                    <EventRuleCardList rules={rules} />
                </div>
            </PageSection>
        </div>
    );
};
