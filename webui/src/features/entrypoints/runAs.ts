// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { matchesConditionalDisplay } from "@/utils/conditionalDisplay";
import { isBlankValue } from "@/utils/isBlankValue";

import type { GatewayFieldSchema } from "@/types";

export const RUN_AS_FIELD_TYPE = "system_user_select";

const DEFAULT_RUN_AS_ACCOUNT = "default";

export const DEFAULT_RUN_AS_LABEL = `${DEFAULT_RUN_AS_ACCOUNT} (not set)`;

const RUN_AS_ALWAYS_SHOWN_TYPES = new Set(["whatsapp"]);

export const isRunAsField = (field: Pick<GatewayFieldSchema, "type">): boolean => field.type === RUN_AS_FIELD_TYPE;

export const runAsFieldIsAlwaysShown = (gatewayType: string): boolean => RUN_AS_ALWAYS_SHOWN_TYPES.has(gatewayType);

export const runAsBlankMeansDefault = (gatewayType: string): boolean => !RUN_AS_ALWAYS_SHOWN_TYPES.has(gatewayType);

export const runAsPlaceholder = (isNew: boolean): string | undefined => (isNew ? undefined : DEFAULT_RUN_AS_LABEL);

interface RunAsChoiceCheck {
    gatewayType: string;
    schema: Record<string, GatewayFieldSchema>;
    values: Record<string, unknown> | undefined;
    initialValues: Record<string, unknown> | undefined;
    isNew: boolean;
}

const isTrue = (value: unknown): boolean => value === true || value === "true";

const KEEPS_REAL_USER_TYPES = new Set(["slack", "teams", "google_chat"]);

export const runAsIsIgnored = (gatewayType: string, values: Record<string, unknown> | undefined): boolean => {
    if (KEEPS_REAL_USER_TYPES.has(gatewayType)) return isTrue(values?.use_user_identity_in_channels);
    return gatewayType === "mcp" && !isBlankValue(values?.defaultUserIdentity);
};

const isSwitchedOn = (value: unknown): boolean => value === true || (typeof value === "string" && value.trim().toLowerCase() === "true");

const MCP_STDIO_TRANSPORT = "stdio";

export const runAsIsUnused = (gatewayType: string, values: Record<string, unknown> | undefined): boolean => {
    if (KEEPS_REAL_USER_TYPES.has(gatewayType)) return isSwitchedOn(values?.use_user_identity_in_channels);
    if (gatewayType !== "mcp") return false;
    if (isSwitchedOn(values?.enableAuth)) return values?.transport !== MCP_STDIO_TRANSPORT;
    return !isBlankValue(values?.defaultUserIdentity);
};

export const withoutUnusedRunAs = (gatewayType: string, schema: Record<string, GatewayFieldSchema>, values: Record<string, unknown>): Record<string, unknown> => {
    if (!runAsIsUnused(gatewayType, values)) return values;
    const cleared = { ...values };
    for (const [fieldName, field] of Object.entries(schema)) {
        if (isRunAsField(field) && !isBlankValue(cleared[fieldName])) cleared[fieldName] = "";
    }
    return cleared;
};

export const runAsFieldIsHidden = (gatewayType: string, field: Pick<GatewayFieldSchema, "type">, values: Record<string, unknown> | undefined): boolean => isRunAsField(field) && runAsIsIgnored(gatewayType, values);

export const runAsFieldsNeedingAChoice = ({ gatewayType, schema, values, initialValues, isNew }: RunAsChoiceCheck): string[] => {
    if (!runAsBlankMeansDefault(gatewayType) || runAsIsIgnored(gatewayType, values)) return [];
    return Object.entries(schema)
        .filter(
            ([fieldName, field]) =>
                isRunAsField(field) && matchesConditionalDisplay(field.conditionalDisplay, values) && isBlankValue(values?.[fieldName]) && (isNew || !isBlankValue(initialValues?.[fieldName]) || runAsIsUnused(gatewayType, initialValues))
        )
        .map(([fieldName]) => fieldName);
};

export const runAsChoiceIsMissing = (check: RunAsChoiceCheck): boolean => {
    if (runAsFieldIsAlwaysShown(check.gatewayType)) {
        return Object.entries(check.schema).some(([fieldName, field]) => isRunAsField(field) && matchesConditionalDisplay(field.conditionalDisplay, check.values) && isBlankValue(check.values?.[fieldName]));
    }
    return runAsFieldsNeedingAChoice(check).length > 0;
};
