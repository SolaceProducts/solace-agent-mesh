// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { z } from "zod";

import { RUN_AS_CHOICE_REQUIRED_MESSAGE } from "@/utils/runAsMessages";

const isOptionalJsonObject = (value: unknown) => value === undefined || (typeof value === "object" && value !== null && !Array.isArray(value));

const optionalJsonObject = z.unknown().optional().refine(isOptionalJsonObject, "Must be a valid JSON object");

const structuredInvocationShape = { inputSchema: optionalJsonObject, outputSchema: optionalJsonObject };

export const structuredInvocationSchema = z.object(structuredInvocationShape).optional();

export const looseStructuredInvocationSchema = z.looseObject(structuredInvocationShape).optional();

const acknowledgmentFailureShape = { action: z.enum(["nack", "ack"]), nackOutcome: z.enum(["rejected", "failed"]).optional() };

const acknowledgmentPolicyShape = <Failure extends z.ZodTypeAny>(onFailure: Failure) => ({
    mode: z.enum(["on_receive", "on_completion"]),
    onFailure: onFailure.optional(),
    timeoutSeconds: z.number().positive("Timeout must be a positive number").optional(),
});

export const acknowledgmentPolicySchema = z.object(acknowledgmentPolicyShape(z.object(acknowledgmentFailureShape))).optional();

export const looseAcknowledgmentPolicySchema = z.looseObject(acknowledgmentPolicyShape(z.looseObject(acknowledgmentFailureShape))).optional();

const subscriptionShape = { topic: z.string() };

const subscriptionSchema = z.object(subscriptionShape);

export const looseSubscriptionSchema = z.looseObject(subscriptionShape);

const outputShape = { enabled: z.boolean(), topic: z.string(), topicType: z.enum(["static", "dynamic"]).optional() };

const outputSchema = z.object(outputShape);

export const looseOutputSchema = z.looseObject(outputShape);

export type EventSource = "topics" | "queue";

export const RESERVED_QUEUE_SEGMENT = "/q/eventmesh/";

const RULE_NAME_PATTERN = /^[a-zA-Z0-9_-]+$/;

const queueNameIssue = (queueName: string | undefined, queueOwners: Record<string, string>): string | null => {
    const queue = queueName?.trim() ?? "";
    if (!queue) return "Existing Queue Name is required";
    if (queue.includes(RESERVED_QUEUE_SEGMENT)) return "This name is reserved for queues that Agent Mesh creates for event rules. Enter the name of a queue that already exists on your event broker.";
    const owner = queueOwners[queue];
    if (owner) return `Rule ${owner} already uses this queue. A queue delivers each event to only one consumer, so each rule needs its own queue.`;
    return null;
};

export const createEventRuleSchema = (existingNames: string[], isEditing: boolean, targetType: "agent" | "workflow", eventSource: EventSource = "topics", queueOwners: Record<string, string> = {}, agentOptional = false, runAsRequired = false) =>
    z
        .object({
            name: z
                .string()
                .trim()
                .min(1, "Name is required")
                .regex(RULE_NAME_PATTERN, "Can contain only letters, numbers, underscores, and hyphens")
                .refine(val => isEditing || !existingNames.some(name => name.toLowerCase() === val.toLowerCase()), "A rule with this name already exists"),
            subscriptions: z.array(subscriptionSchema).refine(subs => eventSource === "queue" || subs.some(s => s.topic.trim().length > 0), "At least one topic is required"),
            existingQueueName: z
                .string()
                .optional()
                .superRefine((value, ctx) => {
                    if (eventSource !== "queue") return;
                    const issue = queueNameIssue(value, queueOwners);
                    if (issue) ctx.addIssue({ code: "custom", message: issue });
                }),
            messageFormat: z.string().min(1),
            targetAgent: z.string(),
            promptTemplate: z.string(),
            targetWorkflowName: z.string().optional(),
            runAs: z.string().optional(),
            structuredInvocation: structuredInvocationSchema,
            acknowledgmentPolicy: acknowledgmentPolicySchema,
            successOutput: outputSchema.refine(output => !output.enabled || output.topic.trim().length > 0, { message: "Topic is required when enabled", path: ["topic"] }),
            errorOutput: outputSchema.refine(output => !output.enabled || output.topic.trim().length > 0, { message: "Topic is required when enabled", path: ["topic"] }),
        })
        .superRefine((data, ctx) => {
            if (targetType === "agent") {
                if (!agentOptional && !data.targetAgent?.trim()) {
                    ctx.addIssue({ code: "custom", message: "Agent is required", path: ["targetAgent"] });
                }
                if (!data.promptTemplate?.trim()) {
                    ctx.addIssue({ code: "custom", message: "Additional Instructions are required", path: ["promptTemplate"] });
                }
            } else if (!data.targetWorkflowName?.trim()) {
                ctx.addIssue({ code: "custom", message: "Workflow Name is required", path: ["targetWorkflowName"] });
            }
            if (runAsRequired && !data.runAs?.trim()) {
                ctx.addIssue({ code: "custom", message: RUN_AS_CHOICE_REQUIRED_MESSAGE, path: ["runAs"] });
            }
        });

export type EventRuleFormData = z.infer<ReturnType<typeof createEventRuleSchema>>;

const EVENT_RULE_FIELD_LABELS: Record<string, string> = {
    name: "Name",
    subscriptions: "Topics",
    existingQueueName: "Existing Queue Name",
    messageFormat: "Message Format",
    targetAgent: "Agent",
    targetWorkflowName: "Workflow Name",
    runAs: "Run As Service Account",
    promptTemplate: "Additional Instructions",
    structuredInvocation: "Schemas",
    acknowledgmentPolicy: "Event Acknowledgment",
    successOutput: "Success Response",
    errorOutput: "Error Response",
};

export const eventRuleErrorLabels = (errorFields: string[]): string[] => errorFields.map(field => EVENT_RULE_FIELD_LABELS[field] ?? field).filter((label, index, all) => all.indexOf(label) === index);

const storedRuleName = (rules: unknown, index: number): string => {
    const name = Array.isArray(rules) ? (rules[index] as { name?: unknown } | undefined)?.name : undefined;
    return typeof name === "string" && name ? name : `#${index + 1}`;
};

export const eventRuleProblems = (ruleErrors: unknown, rules: unknown): string[] => {
    if (!Array.isArray(ruleErrors)) return [];
    return ruleErrors.flatMap((ruleError, index) => {
        if (!ruleError || typeof ruleError !== "object") return [];
        const ruleName = storedRuleName(rules, index);
        return eventRuleErrorLabels(Object.keys(ruleError)).map(label => `${label} (event rule ${ruleName})`);
    });
};

export const eventRuleCorrectionMessage = (errorFields: string[]): string => {
    const labels = eventRuleErrorLabels(errorFields);
    return labels.length > 0 ? `Please correct: ${labels.join(", ")}.` : "Please correct the highlighted fields.";
};

export const eventRuleBlockedMessage = (errorFields: string[]): string => `Cannot continue. ${eventRuleCorrectionMessage(errorFields)}`;
