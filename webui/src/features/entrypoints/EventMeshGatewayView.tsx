// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";
import { FileSliders } from "lucide-react";

import { getSectionTitle, PageSection } from "@/common/layout";

import { matchesConditionalDisplay, valuesWithSchemaDefaults } from "@/utils/conditionalDisplay";

import { Metadata } from "@/common";
import type { EventRule, Gateway, GatewayFieldSchema, GatewaySchema } from "@/types";
import { cn } from "@/utils";

import { GatewayConfigurationRenderer } from "./common";
import { EntrypointDetailsSection } from "./EntrypointDetailsSection";
import { EntrypointStepHeading } from "./EntrypointStepHeading";
import { EntrypointSummary } from "./EntrypointSummary";
import { type EntrypointWizardStep, stepPageClasses } from "./entrypointWizard";
import { EventRulesStep } from "./EventRulesStep";
import { useEventRuleDrafts } from "./hooks/useEventRuleDrafts";
import { useEventRuleRunAs } from "./hooks/useEventRuleRunAs";

interface EventMeshGatewayViewProps {
    gateway: Gateway;
    schemaInfo: GatewaySchema;
    step: EntrypointWizardStep;
}

const EventMeshGatewayViewContent = ({ gateway, schemaInfo, step }: EventMeshGatewayViewProps) => {
    const eventRuleRunAs = useEventRuleRunAs(true, { readOnly: true });
    const ruleDrafts = useEventRuleDrafts((Array.isArray(gateway.values.event_rules) ? gateway.values.event_rules : []) as EventRule[], { seedBlankRule: false });

    const effectiveValues = useMemo(() => valuesWithSchemaDefaults(gateway.values, schemaInfo.schema), [gateway.values, schemaInfo.schema]);
    const matchesDisplay = (fieldConfig: GatewayFieldSchema): boolean => matchesConditionalDisplay(fieldConfig.conditionalDisplay, effectiveValues);

    const renderStep = () => {
        if (step === "broker") {
            return (
                <>
                    <div className="mb-6">
                        <EntrypointStepHeading step="broker" />
                    </div>
                    <EntrypointDetailsSection gateway={gateway} />
                    {getSectionTitle(FileSliders, "Entrypoint Configuration")}
                    <PageSection className="mb-4 gap-4 py-4">
                        <GatewayConfigurationRenderer schemaInfo={schemaInfo} values={gateway.values} shouldDisplayField={fieldConfig => fieldConfig.type !== "event_rules" && matchesDisplay(fieldConfig)} />
                    </PageSection>
                    <Metadata className="mt-auto pt-8" metadata={{ id: gateway.id || "", createdBy: gateway.createdBy || "", createdAt: gateway.createdAt || "", updatedBy: gateway.updatedBy || "", updatedAt: gateway.updatedAt || "" }} />
                </>
            );
        }
        if (step === "rules") return <EventRulesStep rules={ruleDrafts} readOnly runAs={eventRuleRunAs} />;
        return <EntrypointSummary name={gateway.name} description={gateway.description ?? ""} schemaInfo={schemaInfo} values={effectiveValues} />;
    };

    return <div className={cn(stepPageClasses(step), "flex flex-1 flex-col")}>{renderStep()}</div>;
};

export const EventMeshGatewayView = (props: EventMeshGatewayViewProps) => <EventMeshGatewayViewContent key={props.gateway.id} {...props} />;
