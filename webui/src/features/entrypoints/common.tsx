// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { PageLabel } from "@/common/layout";
import { SyncStatusTooltip as SharedSyncStatusTooltip } from "@/common/status";

import { valuesWithSchemaDefaults } from "@/utils/conditionalDisplay";

import type { EventRule, Gateway, GatewayApiPath, GatewayFieldSchema, GatewaySchema } from "@/types/models";

import { ToolCard } from "@/features/connectors/components/ToolCard";

import { EventRuleCardList } from "./EventRuleCard";
import { GatewayDisplayField } from "./GatewayDisplayField";
import { useAgentOptions, useWorkflowOptions } from "./hooks";
import { DEFAULT_RUN_AS_LABEL, isRunAsField, runAsBlankMeansDefault, runAsFieldIsHidden } from "./runAs";
import { sortFieldsByOrder } from "./utils/sortFieldsByOrder";
import { buildEndpointUrl } from "./utils/teams";

interface GatewayApiPathListProps {
    baseUrl: string;
    apiPaths: GatewayApiPath[];
}

export const GatewayApiPathList = ({ baseUrl, apiPaths }: GatewayApiPathListProps) => {
    if (apiPaths.length === 0) return null;
    return (
        <div className="flex flex-col gap-4">
            <PageLabel>API Paths</PageLabel>
            <div className="flex flex-col gap-[11px]">
                {apiPaths.map(({ path, description }) => (
                    <ToolCard
                        key={path}
                        tool={{
                            operationId: path,
                            name: path,
                            endpoint: buildEndpointUrl(baseUrl, path),
                            description,
                            method: "",
                        }}
                    />
                ))}
            </div>
        </div>
    );
};

export const SyncStatusTooltip = ({ gateway }: { gateway: Gateway }) => {
    return <SharedSyncStatusTooltip entity={gateway} />;
};

interface GatewayConfigurationRendererProps {
    schemaInfo: GatewaySchema;
    values: Record<string, any>;
    shouldDisplayField?: (fieldConfig: GatewayFieldSchema) => boolean;
}

export const GatewayConfigurationRenderer = ({ schemaInfo, values, shouldDisplayField }: GatewayConfigurationRendererProps) => {
    const agentOptions = useAgentOptions();
    const agentDisplayOptions = useMemo(() => agentOptions.map(o => ({ value: o.name, label: o.displayName })), [agentOptions]);
    const { options: workflowOptions } = useWorkflowOptions();
    const workflowDisplayOptions = useMemo(() => workflowOptions.map(o => ({ value: o.name, label: o.displayName })), [workflowOptions]);

    const displayOptionsFor = (fieldConfig: GatewayFieldSchema) => {
        if (fieldConfig.type === "agent_select") return agentDisplayOptions;
        if (fieldConfig.type === "workflow_select") return workflowDisplayOptions;
        return fieldConfig.options;
    };

    const effectiveValues = valuesWithSchemaDefaults(values, schemaInfo.schema);

    return (
        <>
            {sortFieldsByOrder(schemaInfo.schema)
                .filter(([_, fieldConfig]) => !runAsFieldIsHidden(schemaInfo.type, fieldConfig, effectiveValues) && (!shouldDisplayField || shouldDisplayField(fieldConfig)))
                .map(([fieldName, fieldConfig]) => {
                    if (fieldConfig.type === "event_rules") {
                        return (
                            <div key={fieldName} className="flex flex-col gap-3 pt-2">
                                <div>{fieldConfig.label}</div>
                                <EventRuleCardList rules={Array.isArray(values[fieldName]) ? (values[fieldName] as EventRule[]) : []} />
                            </div>
                        );
                    }
                    return (
                        <GatewayDisplayField
                            key={fieldName}
                            label={fieldConfig.label}
                            value={values[fieldName]}
                            fieldType={fieldConfig.type}
                            options={displayOptionsFor(fieldConfig)}
                            itemKey={fieldConfig.itemKey}
                            emptyLabel={isRunAsField(fieldConfig) && runAsBlankMeansDefault(schemaInfo.type) ? DEFAULT_RUN_AS_LABEL : undefined}
                        />
                    );
                })}
        </>
    );
};
