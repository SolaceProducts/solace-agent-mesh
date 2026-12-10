// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { isBlankValue } from "@/utils/isBlankValue";
import { uuid } from "@/utils/uuid";

import type { AcknowledgmentPolicy, EventRule } from "@/types/models";
import { DEFAULT_EVENT_RULE } from "@/types/models";

import { createEventRuleSchema, eventRuleCorrectionMessage, type EventRuleFormData, type EventSource } from "./eventRuleSchemas";
import { type AgentOption, isAgentNotDeployed } from "./hooks";

export type TargetType = "agent" | "workflow";

export interface RuleDraft {
    id: string;
    values: EventRuleFormData;
    eventSource: EventSource;
    targetType: TargetType;
    deferredAckEnabled: boolean;
    baseRule: EventRule | null;
    isNew: boolean;
}

export const UNTITLED_RULE = "Untitled Event Rule";
export const NO_ADDRESS_YET = "Insert queue or topic address";

const isEmptyStructuredInvocation = (structuredInvocation: EventRule["structuredInvocation"]) => structuredInvocation?.inputSchema === undefined && structuredInvocation?.outputSchema === undefined;

export const hasStructuredSchema = (rule: EventRule | null) => !!rule?.structuredInvocation?.inputSchema || !!rule?.structuredInvocation?.outputSchema;

export const eventSourceOf = (rule: EventRule | null): EventSource => (!rule || rule.existingQueueName?.trim() ? "queue" : "topics");

export const firstDeployedAgentName = (agents: AgentOption[]): string => agents.find(agent => !isAgentNotDeployed(agent))?.name ?? "";

const DEFAULT_ACKNOWLEDGMENT_TIMEOUT_SECONDS = 300;

const outputFor = (output: EventRule["successOutput"] | undefined): EventRule["successOutput"] => ({ enabled: false, topic: "", topicType: "static", ...output });

const acknowledgmentFor = (policy: EventRule["acknowledgmentPolicy"]): EventRule["acknowledgmentPolicy"] => (policy?.mode === "on_completion" ? { ...policy, timeoutSeconds: policy.timeoutSeconds ?? DEFAULT_ACKNOWLEDGMENT_TIMEOUT_SECONDS } : policy);

const formValuesFor = (rule: EventRule | null, agents: AgentOption[], isCloning: boolean): EventRuleFormData => {
    if (!rule) return { ...DEFAULT_EVENT_RULE, existingQueueName: "", targetAgent: firstDeployedAgentName(agents) };
    return {
        ...rule,
        subscriptions: rule.subscriptions?.length ? rule.subscriptions : [{ topic: "" }],
        existingQueueName: isCloning ? "" : (rule.existingQueueName ?? ""),
        messageFormat: rule.messageFormat ?? "json",
        targetAgent: rule.targetAgent ?? "",
        promptTemplate: rule.promptTemplate ?? "",
        successOutput: outputFor(rule.successOutput),
        errorOutput: outputFor(rule.errorOutput),
        acknowledgmentPolicy: acknowledgmentFor(rule.acknowledgmentPolicy),
        runAs: rule.runAs ?? undefined,
    };
};

export const draftFromRule = (rule: EventRule | null, agents: AgentOption[], options: { cloning?: boolean } = {}): RuleDraft => ({
    id: uuid(),
    values: formValuesFor(rule, agents, options.cloning ?? false),
    eventSource: eventSourceOf(rule),
    targetType: rule?.targetWorkflowName ? "workflow" : "agent",
    deferredAckEnabled: rule?.acknowledgmentPolicy?.mode === "on_completion",
    baseRule: rule ? structuredClone(rule) : null,
    isNew: rule === null || (options.cloning ?? false),
});

const COPY_SUFFIX = "_copy";

export const uniqueCopyName = (name: string, takenNames: string[]): string => {
    const taken = new Set(takenNames.map(taken => taken.toLowerCase()));
    const copyName = (attempt: number): string => (attempt === 1 ? `${name}${COPY_SUFFIX}` : `${name}${COPY_SUFFIX}${attempt}`);
    let attempt = 1;
    while (taken.has(copyName(attempt).toLowerCase())) attempt += 1;
    return copyName(attempt);
};

export const cloneDraft = (draft: RuleDraft, takenNames: string[]): RuleDraft => {
    const name = uniqueCopyName(draft.values.name.trim(), takenNames);
    return { ...structuredClone(draft), id: uuid(), isNew: true, values: { ...structuredClone(draft.values), name, existingQueueName: "" } };
};

type PartialRule = Partial<EventRule> & Omit<EventRule, "targetAgent" | "promptTemplate" | "targetWorkflowName">;

const withEventSource = (rule: PartialRule, eventSource: EventSource): PartialRule => {
    const { existingQueueName, ...rest } = rule;
    if (eventSource === "queue") return { ...rest, subscriptions: [], existingQueueName: existingQueueName?.trim() };
    return { ...rest, subscriptions: rest.subscriptions.filter(s => s.topic.trim()) };
};

const acknowledgmentPolicyFrom = (policy: EventRuleFormData["acknowledgmentPolicy"]): AcknowledgmentPolicy => {
    const failureAction = policy?.onFailure?.action ?? "nack";
    return {
        mode: "on_completion",
        timeoutSeconds: policy?.timeoutSeconds ?? 300,
        onFailure: {
            action: failureAction,
            ...(failureAction === "nack" && {
                nackOutcome: policy?.onFailure?.nackOutcome ?? "rejected",
            }),
        },
    };
};

export const ruleFromDraft = (draft: RuleDraft): EventRule => {
    const { values, baseRule, eventSource, targetType, deferredAckEnabled } = draft;
    const rule = withEventSource(
        {
            ...baseRule,
            ...values,
            name: values.name.trim(),
            structuredInvocation: values.structuredInvocation as EventRule["structuredInvocation"],
            successOutput: { ...baseRule?.successOutput, ...values.successOutput } as EventRule["successOutput"],
            errorOutput: { ...baseRule?.errorOutput, ...values.errorOutput } as EventRule["errorOutput"],
        },
        eventSource
    );

    if (targetType === "workflow") {
        delete rule.targetAgent;
        if (!(baseRule?.targetWorkflowName && rule.promptTemplate?.trim())) delete rule.promptTemplate;
    } else {
        delete rule.targetWorkflowName;
    }
    if (isEmptyStructuredInvocation(rule.structuredInvocation)) delete rule.structuredInvocation;
    if (deferredAckEnabled) {
        rule.acknowledgmentPolicy = acknowledgmentPolicyFrom(values.acknowledgmentPolicy);
    } else {
        delete rule.acknowledgmentPolicy;
    }
    return rule as EventRule;
};

export const isDraftEdited = (draft: RuleDraft): boolean => draft.baseRule === null || JSON.stringify(ruleFromDraft(draft)) !== JSON.stringify(ruleFromDraft(draftFromRule(draft.baseRule, [])));

const withoutUnusedRunAs = (rule: EventRule): EventRule => {
    if (isBlankValue(rule.runAs) || (isBlankValue(rule.defaultUserIdentity) && isBlankValue(rule.userIdentityExpression))) return rule;
    const { runAs: _unused, ...rest } = rule;
    return rest as EventRule;
};

export const savedRuleFor = (draft: RuleDraft): EventRule => withoutUnusedRunAs(draft.baseRule && !isDraftEdited(draft) ? draft.baseRule : ruleFromDraft(draft));

export const agentIsOptional = (draft: RuleDraft): boolean => !!draft.baseRule && !draft.baseRule.targetWorkflowName && !draft.baseRule.targetAgent;

export const draftRunsAsServiceAccount = (draft: RuleDraft): boolean => !draft.baseRule?.defaultUserIdentity?.trim() && !draft.baseRule?.userIdentityExpression?.trim();

export const runAsMustBeChosen = (draft: RuleDraft): boolean => draftRunsAsServiceAccount(draft) && (draft.isNew || !isBlankValue(draft.baseRule?.runAs));

export const draftTitle = (draft: RuleDraft): string => draft.values.name?.trim() || UNTITLED_RULE;

export const draftAddress = (draft: RuleDraft): string => {
    const address =
        draft.eventSource === "queue"
            ? (draft.values.existingQueueName?.trim() ?? "")
            : (draft.values.subscriptions ?? [])
                  .map(subscription => subscription.topic.trim())
                  .filter(Boolean)
                  .join(", ");
    return address || NO_ADDRESS_YET;
};

const otherDrafts = (draft: RuleDraft, drafts: RuleDraft[]): RuleDraft[] => drafts.filter(candidate => candidate.id !== draft.id);

export const namesOfDrafts = (drafts: RuleDraft[]): string[] => drafts.map(draft => draft.values.name?.trim()).filter(Boolean);

export const queueOwnersOfDrafts = (drafts: RuleDraft[]): Record<string, string> =>
    Object.fromEntries(drafts.filter(draft => draft.eventSource === "queue" && draft.values.existingQueueName?.trim()).map(draft => [draft.values.existingQueueName!.trim(), draft.values.name?.trim() ?? ""]));

export const ruleSchemaFor = (draft: RuleDraft, drafts: RuleDraft[], runAsRequired = false) => {
    const others = otherDrafts(draft, drafts);
    return createEventRuleSchema(namesOfDrafts(others), false, draft.targetType, draft.eventSource, queueOwnersOfDrafts(others), agentIsOptional(draft), runAsRequired);
};

export const draftProblem = (draft: RuleDraft, drafts: RuleDraft[], runAsRequired = false): string | null => {
    const result = ruleSchemaFor(draft, drafts, runAsRequired).safeParse(draft.values);
    if (result.success) return null;
    return eventRuleCorrectionMessage(result.error.issues.flatMap(issue => issue.path.slice(0, 1).map(String)));
};

export const isDraftValid = (draft: RuleDraft, drafts: RuleDraft[], runAsRequired = false): boolean => draftProblem(draft, drafts, runAsRequired) === null;
