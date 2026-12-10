// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect, useId, useMemo, useState } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { ChevronRight, CircleCheckBig, CircleX, ExternalLink, Plus, X } from "lucide-react";
import { type Control, Controller, type FieldErrors, useFieldArray, type UseFieldArrayReturn, useForm, type UseFormRegister, type UseFormWatch, useWatch } from "react-hook-form";

import { JsonSchemaField, RadioOptions } from "@/common/form";
import { HelpPopover } from "@/common/HelpPopover";
import { FormFieldLayoutItem, PageLabel, PageLabelWithValue, PageSection } from "@/common/layout";
import { ErrorLabel } from "@/common/status";

import { cn } from "@/utils/cnTailwind";
import { EXTERNAL_DOC_LINKS } from "@/utils/docs";
import { isBlankValue } from "@/utils/isBlankValue";

import { Accordion, AccordionContent, AccordionItem, AccordionTrigger } from "@/ui/accordion";
import { Button } from "@/ui/button";
import { Checkbox } from "@/ui/checkbox";
import { Input } from "@/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Textarea } from "@/ui/textarea";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

import { hasNoRunAsChoice, MessageBanner, RunAsAccountBanners, RunAsSelect } from "@/common";

import { agentIsOptional, draftRunsAsServiceAccount, firstDeployedAgentName, type RuleDraft, runAsMustBeChosen, type TargetType } from "./eventRuleDraft";
import { createEventRuleSchema, eventRuleBlockedMessage, type EventRuleFormData, type EventSource } from "./eventRuleSchemas";
import { type AgentOption, isAgentNotDeployed, type SystemUserOptions } from "./hooks";
import type { DraftPatch } from "./hooks/useEventRuleDrafts";
import type { EventRuleRunAs } from "./hooks/useEventRuleRunAs";
import { runAsPlaceholder } from "./runAs";

const SCHEMAS_SECTION = "schemas";

const EVENT_RULE_RUN_AS_HINT = "Agent Mesh service account this rule runs as. Used for its events when the rule sets no user identity.";

const hasStructuredValues = (values: EventRuleFormData) => !!values.structuredInvocation?.inputSchema || !!values.structuredInvocation?.outputSchema;

interface EventRuleFormProps {
    draft: RuleDraft;
    agents: AgentOption[];
    existingNames: string[];
    queueOwners: Record<string, string>;
    readOnly?: boolean;
    validateSignal?: number;
    runAs?: EventRuleRunAs;
    onChange: (patch: DraftPatch) => void;
}

export const EventRuleForm = ({ draft, agents, existingNames, queueOwners, readOnly = false, validateSignal = 0, runAs, onChange }: EventRuleFormProps) => {
    const [targetType, setTargetType] = useState<TargetType>(draft.targetType);
    const [eventSource, setEventSource] = useState<EventSource>(draft.eventSource);
    const [schemasOpen, setSchemasOpen] = useState(() => hasStructuredValues(draft.values));
    const [deferredAckEnabled, setDeferredAckEnabled] = useState(draft.deferredAckEnabled);

    const agentOptional = agentIsOptional(draft);
    const showRunAs = !!runAs?.enabled && draftRunsAsServiceAccount(draft);
    const runAsRequired = runAs?.requiredFor(draft) ?? false;
    const defaultAccountName = runAs?.choices.defaultAccountName ?? null;

    const schema = useMemo(() => createEventRuleSchema(existingNames, false, targetType, eventSource, queueOwners, agentOptional, runAsRequired), [existingNames, targetType, eventSource, queueOwners, agentOptional, runAsRequired]);

    const {
        register,
        control,
        trigger,
        watch,
        setValue,
        getValues,
        clearErrors,
        formState: { errors },
    } = useForm<EventRuleFormData>({
        resolver: zodResolver(schema),
        defaultValues: draft.values,
        mode: "onChange",
    });

    const subscriptions = useFieldArray({
        control,
        name: "subscriptions",
    });

    const successOutputEnabled = watch("successOutput.enabled");
    const errorOutputEnabled = watch("errorOutput.enabled");
    const selectedAgent = watch("targetAgent");

    const selectableAgents = useMemo(() => {
        const deployed = agents.filter(agent => !isAgentNotDeployed(agent));
        if (!selectedAgent || deployed.some(agent => agent.name === selectedAgent)) return deployed;
        const pinned = agents.find(agent => agent.name === selectedAgent);
        return pinned ? [...deployed, pinned] : deployed;
    }, [agents, selectedAgent]);

    useEffect(() => {
        if (readOnly) return;
        const subscription = watch(() => onChange({ values: structuredClone(getValues()), eventSource, targetType, deferredAckEnabled }));
        return () => subscription.unsubscribe();
    }, [readOnly, watch, getValues, onChange, eventSource, targetType, deferredAckEnabled]);

    useEffect(() => {
        if (readOnly) return;
        onChange({ values: structuredClone(getValues()), eventSource, targetType, deferredAckEnabled });
    }, [readOnly, getValues, onChange, eventSource, targetType, deferredAckEnabled]);

    useEffect(() => {
        if (readOnly || draft.baseRule !== null || targetType !== "agent" || getValues("targetAgent")) return;
        const agentName = firstDeployedAgentName(agents);
        if (agentName) setValue("targetAgent", agentName);
    }, [agents, targetType, readOnly, draft.baseRule, getValues, setValue]);

    useEffect(() => {
        if (readOnly || !draft.isNew || !showRunAs || !defaultAccountName || !isBlankValue(getValues("runAs"))) return;
        setValue("runAs", defaultAccountName);
    }, [readOnly, draft.isNew, showRunAs, defaultAccountName, getValues, setValue]);

    useEffect(() => {
        if (validateSignal > 0) trigger();
    }, [validateSignal, trigger]);

    useEffect(() => {
        if (errors.structuredInvocation) setSchemasOpen(true);
    }, [errors.structuredInvocation]);

    const handleDeferredAckToggle = (enabled: boolean) => {
        setDeferredAckEnabled(enabled);
        if (enabled) {
            setValue("acknowledgmentPolicy.mode", "on_completion");
            if (!getValues("acknowledgmentPolicy.timeoutSeconds")) {
                setValue("acknowledgmentPolicy.timeoutSeconds", 300);
            }
        }
    };

    const handleEventSourceChange = (nextEventSource: EventSource) => {
        setEventSource(nextEventSource);
        clearErrors(nextEventSource === "queue" ? "subscriptions" : "existingQueueName");
    };

    const handleTargetTypeChange = (nextTargetType: TargetType) => {
        setTargetType(nextTargetType);
        const hiddenTargetField = nextTargetType === "workflow" ? "targetAgent" : "targetWorkflowName";
        setValue(hiddenTargetField, "");
        clearErrors(hiddenTargetField);
    };

    return (
        <div className="flex flex-col gap-6 pb-8" data-testid="eventRuleForm">
            {validateSignal > 0 && Object.keys(errors).length > 0 && <MessageBanner variant="error" message={eventRuleBlockedMessage(Object.keys(errors))} data-testid="eventRuleBlockedMessage" />}
            <PageLabelWithValue>
                <PageLabel required>Name</PageLabel>
                <Input data-testid="eventRuleName" {...register("name")} readOnly={readOnly} aria-invalid={!!errors?.name} />
                {errors.name && <ErrorLabel message={errors.name.message} />}
            </PageLabelWithValue>

            <PageSection>
                <div className="py-2 text-base font-semibold">Incoming Events</div>
                <div className="flex items-center gap-1 text-sm text-(--secondary-text-wMain)">
                    Define where this rule receives events from and how those events are formatted.
                    <HelpPopover
                        content={
                            <>
                                <div className="font-semibold">Event Source</div>
                                <div>
                                    With <b>Use Existing Queue</b>, the entrypoint consumes from a queue that your event broker administrator set up. The administrator manages the queue&apos;s topic subscriptions, and undeploying the entrypoint
                                    leaves the queue in place.
                                </div>
                                <div className="pt-1">
                                    With <b>Create New Queue</b>, Agent Mesh creates a durable queue for this rule on your event broker and subscribes it to the topics you list. Undeploying the entrypoint deletes the queue.
                                </div>
                                <div className="pt-4 font-semibold">Topic Addresses</div>
                                <div>{"You can use multi-level (>) and single-level (*) wildcards."}</div>
                                <Button variant="link" className="mt-1 h-3 p-0!" onClick={() => window.open(EXTERNAL_DOC_LINKS.topicWildcards)}>
                                    Learn more about topic wildcards.
                                    <ExternalLink size={3} />
                                </Button>
                                <div className="pt-4 font-semibold">Message Format</div>
                                <div>Select how incoming messages should be interpreted by the agent: JSON or plain text.</div>
                            </>
                        }
                    />
                </div>

                <EventSourceFields eventSource={eventSource} onEventSourceChange={handleEventSourceChange} register={register} watch={watch} errors={errors} subscriptions={subscriptions} readOnly={readOnly} />

                <PageLabel className="mt-4" required>
                    Message Format
                </PageLabel>
                <Controller
                    name="messageFormat"
                    control={control}
                    render={({ field }) => (
                        <RadioOptions
                            options={[
                                { value: "json", label: "JSON" },
                                { value: "text", label: "Text" },
                            ]}
                            value={field.value}
                            onChange={field.onChange}
                            disabled={readOnly}
                        />
                    )}
                />
            </PageSection>

            <PageSection>
                <div className="py-2 text-base font-semibold">Target</div>
                <div className="text-sm text-(--secondary-text-wMain)">Choose whether events are processed by an agent or routed to a workflow.</div>

                <PageLabel required>Target Type</PageLabel>
                <RadioOptions
                    options={[
                        { value: "agent", label: "Agent" },
                        { value: "workflow", label: "Workflow" },
                    ]}
                    value={targetType}
                    onChange={val => handleTargetTypeChange(val as TargetType)}
                    disabled={readOnly}
                />

                {targetType === "agent" ? (
                    <>
                        <PageLabelWithValue className="mt-4">
                            <PageLabel required>Agent</PageLabel>
                            <Controller
                                name="targetAgent"
                                control={control}
                                render={({ field }) => (
                                    <Select readonly={readOnly} value={field.value} onValueChange={field.onChange}>
                                        <SelectTrigger readonly={readOnly} className={cn("w-1/2", errors.targetAgent && "border-(--error-w100)")}>
                                            <SelectValue />
                                        </SelectTrigger>
                                        <SelectContent>
                                            {selectableAgents.map(agent => (
                                                <SelectItem key={agent.name} value={agent.name}>
                                                    {agent.displayName}
                                                </SelectItem>
                                            ))}
                                        </SelectContent>
                                    </Select>
                                )}
                            />
                            {errors.targetAgent && <ErrorLabel message={errors.targetAgent.message} />}
                        </PageLabelWithValue>

                        <PageLabelWithValue className="mt-4">
                            <PageLabel required>Additional Instructions</PageLabel>
                            <div className="flex items-center gap-1 text-sm text-(--secondary-text-wMain)">
                                Provide additional instructions to help the agent correctly handle this event. These instructions are combined with the agent&apos;s system prompt.
                                <HelpPopover
                                    content={
                                        <>
                                            <div className="font-semibold">Placeholders</div>
                                            <div>{"Placeholder terms: {payload} and {topic} can be used within these instructions to tell the agent how to process event data."}</div>
                                            <div className="pt-1">{"If the incoming message format is JSON, you can use the {payload.field} syntax to access individual properties."}</div>
                                            <div className="pt-1">{`For example, to access a "requestedBy" field in a JSON message, specify {payload.requestedBy}.`}</div>
                                        </>
                                    }
                                />
                            </div>
                            <Textarea id="promptTemplate" {...register("promptTemplate")} readOnly={readOnly} rows={4} className={cn("ml-0.5", errors.promptTemplate && "border-(--error-w100)")} />
                            {errors.promptTemplate && <ErrorLabel message={errors.promptTemplate.message} />}
                        </PageLabelWithValue>
                    </>
                ) : (
                    <WorkflowNameField register={register} errors={errors} readOnly={readOnly} />
                )}
            </PageSection>

            <SchemasSection control={control} errors={errors} open={schemasOpen} onOpenChange={setSchemasOpen} readOnly={readOnly} />

            <PageSection>
                <div className="py-2 text-base font-semibold">Event Acknowledgment</div>
                <div className="text-sm text-(--secondary-text-wMain)">Control when incoming events are acknowledged on the broker.</div>

                <div className="rounded-xs border p-4">
                    <div className="flex items-center gap-4">
                        <Tooltip>
                            <TooltipTrigger asChild>
                                <div>
                                    <Checkbox checked={deferredAckEnabled} onCheckedChange={val => handleDeferredAckToggle(!!val)} disabled={readOnly} />
                                </div>
                            </TooltipTrigger>
                            <TooltipContent>{deferredAckEnabled ? "Disable" : "Enable"}</TooltipContent>
                        </Tooltip>
                        <PageLabel className="font-semibold">Defer acknowledgment until processing completes</PageLabel>
                    </div>

                    {deferredAckEnabled && (
                        <div className="flex flex-col gap-4 pt-4">
                            <PageLabelWithValue>
                                <PageLabel>Timeout (seconds)</PageLabel>
                                <Input type="number" {...register("acknowledgmentPolicy.timeoutSeconds", { valueAsNumber: true })} readOnly={readOnly} className="w-32" />
                                {errors.acknowledgmentPolicy?.timeoutSeconds && <ErrorLabel message={errors.acknowledgmentPolicy.timeoutSeconds.message} />}
                            </PageLabelWithValue>

                            <div className="flex items-center gap-1">
                                <PageLabel>On Failure Action</PageLabel>
                                <HelpPopover
                                    content={
                                        <>
                                            <div className="font-semibold">NACK</div>
                                            <div>Sends a negative acknowledgment back to the broker, indicating the event was not successfully processed. The broker can then redeliver or move the event depending on the NACK outcome.</div>
                                            <div className="pt-2 font-semibold">ACK</div>
                                            <div>Acknowledges the event even though processing failed. The event will not be redelivered. Use this when failures should be silently discarded.</div>
                                        </>
                                    }
                                />
                            </div>
                            <Controller
                                name="acknowledgmentPolicy.onFailure.action"
                                control={control}
                                defaultValue="nack"
                                render={({ field }) => (
                                    <RadioOptions
                                        options={[
                                            { value: "nack", label: "NACK" },
                                            { value: "ack", label: "ACK" },
                                        ]}
                                        value={field.value ?? "nack"}
                                        onChange={field.onChange}
                                        disabled={readOnly}
                                    />
                                )}
                            />

                            {(watch("acknowledgmentPolicy.onFailure.action") ?? "nack") === "nack" && (
                                <>
                                    <div className="mt-2 flex items-center gap-1">
                                        <PageLabel>NACK Outcome</PageLabel>
                                        <HelpPopover
                                            content={
                                                <>
                                                    <div className="font-semibold">Rejected</div>
                                                    <div>The broker will attempt to redeliver the event. Use this for transient failures where retrying may succeed.</div>
                                                    <div className="pt-2 font-semibold">Failed</div>
                                                    <div>
                                                        The event is removed from the queue and will not be redelivered. If a Dead Message Queue (DMQ) is configured on the broker, the event will be placed there. Use this for permanent failures where
                                                        retrying would not help.
                                                    </div>
                                                </>
                                            }
                                        />
                                    </div>
                                    <Controller
                                        name="acknowledgmentPolicy.onFailure.nackOutcome"
                                        control={control}
                                        defaultValue="rejected"
                                        render={({ field }) => (
                                            <RadioOptions
                                                options={[
                                                    { value: "rejected", label: "Rejected" },
                                                    { value: "failed", label: "Failed" },
                                                ]}
                                                value={field.value ?? "rejected"}
                                                onChange={field.onChange}
                                                disabled={readOnly}
                                            />
                                        )}
                                    />
                                </>
                            )}
                        </div>
                    )}
                </div>
            </PageSection>

            <PageSection>
                <div className="py-2 text-base font-semibold">Outgoing Responses</div>
                <div className="text-sm text-(--secondary-text-wMain)">Responses can be published to existing topics.</div>
                <OutputConfigSection
                    label="Success Response"
                    topicLabel="Response Topic"
                    topicHelp="The topic where success responses are published."
                    prefix="successOutput"
                    register={register}
                    control={control}
                    enabled={successOutputEnabled}
                    errors={errors.successOutput}
                    readOnly={readOnly}
                />
                <OutputConfigSection
                    label="Error Response"
                    topicLabel="Error Topic"
                    topicHelp="The topic where error responses are published."
                    prefix="errorOutput"
                    register={register}
                    control={control}
                    enabled={errorOutputEnabled}
                    errors={errors.errorOutput}
                    readOnly={readOnly}
                />
            </PageSection>

            {showRunAs && runAs && <RunAsSection control={control} error={errors.runAs} readOnly={readOnly} isNew={draft.isNew} mustBeChosen={runAsMustBeChosen(draft)} choices={runAs.choices} />}
        </div>
    );
};

interface RunAsSectionProps {
    control: Control<EventRuleFormData>;
    error?: { message?: string };
    readOnly: boolean;
    isNew: boolean;
    mustBeChosen: boolean;
    choices: SystemUserOptions;
}

const RunAsSection = ({ control, error, readOnly, isNew, mustBeChosen, choices }: Readonly<RunAsSectionProps>) => {
    const messageId = useId();
    const runAs = useWatch({ control, name: "runAs" });
    const nothingToChoose = hasNoRunAsChoice(choices.accounts, runAs ?? "", choices.isLoaded);
    const noAccounts = !readOnly && mustBeChosen && nothingToChoose;
    return (
        <PageSection>
            <div className="py-2 text-base font-semibold">Access</div>
            <RunAsAccountBanners loadFailed={choices.isError && !readOnly} noAccounts={noAccounts} className="mb-2" />
            <FormFieldLayoutItem label="Run As Service Account" required={isNew && !readOnly} error={error} helpText={EVENT_RULE_RUN_AS_HINT} messageId={messageId}>
                <Controller
                    name="runAs"
                    control={control}
                    render={({ field }) => (
                        <RunAsSelect
                            value={field.value ?? ""}
                            onValueChange={field.onChange}
                            accounts={choices.accounts}
                            placeholder={runAsPlaceholder(isNew)}
                            disabled={nothingToChoose}
                            readonly={readOnly}
                            invalid={!!error}
                            className="w-1/2"
                            ariaLabel="Run As Service Account"
                            triggerProps={{ "aria-describedby": messageId }}
                        />
                    )}
                />
            </FormFieldLayoutItem>
        </PageSection>
    );
};

interface OutputConfigSectionProps {
    label: string;
    topicLabel: string;
    topicHelp: string;
    prefix: "successOutput" | "errorOutput";
    register: ReturnType<typeof useForm<EventRuleFormData>>["register"];
    control: ReturnType<typeof useForm<EventRuleFormData>>["control"];
    enabled: boolean;
    errors?: {
        topic?: { message?: string };
    };
    readOnly?: boolean;
}

const OutputConfigSection = ({ label, topicLabel, topicHelp, prefix, register, control, enabled, errors, readOnly = false }: OutputConfigSectionProps) => {
    const topicMessageId = useId();
    return (
        <div className="rounded-xs border p-4">
            <div className="flex items-center gap-4">
                <Controller
                    name={`${prefix}.enabled`}
                    control={control}
                    render={({ field }) => {
                        return (
                            <Tooltip>
                                <TooltipTrigger asChild>
                                    <div>
                                        <Checkbox checked={field.value} onCheckedChange={field.onChange} disabled={readOnly} />
                                    </div>
                                </TooltipTrigger>
                                <TooltipContent>{field.value ? "Disable" : "Enable"}</TooltipContent>
                            </Tooltip>
                        );
                    }}
                />
                <div className="flex gap-2">
                    <PageLabel className="font-semibold">{label}</PageLabel>
                    {prefix === "successOutput" && <CircleCheckBig className="size-5 text-(--success-w100)" />}
                    {prefix === "errorOutput" && <CircleX className="size-5 text-(--error-w100)" />}
                </div>
            </div>

            {enabled && (
                <div className="py-2">
                    <FormFieldLayoutItem label={topicLabel} required error={errors?.topic} helpText={topicHelp} messageId={topicMessageId}>
                        <Input {...register(`${prefix}.topic`)} readOnly={readOnly} aria-invalid={!!errors?.topic} aria-describedby={topicMessageId} />
                    </FormFieldLayoutItem>
                </div>
            )}
        </div>
    );
};

interface SchemasSectionProps {
    control: Control<EventRuleFormData>;
    errors: FieldErrors<EventRuleFormData>;
    open: boolean;
    onOpenChange: (open: boolean) => void;
    readOnly: boolean;
}

const SchemasSection = ({ control, errors, open, onOpenChange, readOnly }: SchemasSectionProps) => (
    <PageSection>
        <Accordion type="single" collapsible value={open ? SCHEMAS_SECTION : ""} onValueChange={value => onOpenChange(value === SCHEMAS_SECTION)}>
            <AccordionItem value={SCHEMAS_SECTION} className="border-none">
                <AccordionTrigger className="items-center justify-start gap-2 py-2 text-base font-semibold hover:no-underline [&>svg:last-child]:hidden [&[data-state=open]>svg:first-child]:rotate-90">
                    <ChevronRight className="size-4 shrink-0 self-center text-(--secondary-text-wMain) transition-transform duration-200" />
                    Schemas
                </AccordionTrigger>
                <div className="flex items-center gap-1 text-sm text-(--secondary-text-wMain)">
                    Optionally define JSON schemas for structured request and response data.
                    <HelpPopover
                        content={
                            <>
                                <div>The incoming event data is validated against the input schema before being sent to the agent or workflow. The response is also constrained to conform to the output schema.</div>
                                <div className="pt-2">Both schemas should be valid JSON Schema objects. Either schema can be omitted if validation is only needed in one direction.</div>
                            </>
                        }
                    />
                </div>
                <AccordionContent className="flex flex-col gap-4 pt-4">
                    <div>
                        <Controller name="structuredInvocation.inputSchema" control={control} render={({ field }) => <JsonSchemaField label="Input Schema (JSON)" field={field} readOnly={readOnly} />} />
                        {errors.structuredInvocation?.inputSchema && <ErrorLabel message={errors.structuredInvocation.inputSchema.message} />}
                    </div>
                    <div>
                        <Controller name="structuredInvocation.outputSchema" control={control} render={({ field }) => <JsonSchemaField label="Output Schema (JSON)" field={field} readOnly={readOnly} />} />
                        {errors.structuredInvocation?.outputSchema && <ErrorLabel message={errors.structuredInvocation.outputSchema.message} />}
                    </div>
                </AccordionContent>
            </AccordionItem>
        </Accordion>
    </PageSection>
);

interface EventSourceFieldsProps {
    eventSource: EventSource;
    onEventSourceChange: (eventSource: EventSource) => void;
    register: UseFormRegister<EventRuleFormData>;
    watch: UseFormWatch<EventRuleFormData>;
    errors: FieldErrors<EventRuleFormData>;
    subscriptions: UseFieldArrayReturn<EventRuleFormData, "subscriptions">;
    readOnly: boolean;
}

const EventSourceFields = ({ eventSource, onEventSourceChange, register, watch, errors, subscriptions, readOnly }: EventSourceFieldsProps) => (
    <>
        <PageLabel required>Event Source</PageLabel>
        <RadioOptions
            orientation="vertical"
            ariaLabel="Event Source"
            options={[
                {
                    value: "queue",
                    label: "Use Existing Queue",
                    description: "Consume from a queue that an event broker administrator already set up. The administrator also manages its topic subscriptions.",
                },
                { value: "topics", label: "Create New Queue", description: "Agent Mesh creates a queue on the event broker and subscribes it to the listed topics." },
            ]}
            value={eventSource}
            onChange={val => onEventSourceChange(val as EventSource)}
            disabled={readOnly}
        />

        {eventSource === "topics" ? <TopicFields register={register} watch={watch} errors={errors} subscriptions={subscriptions} readOnly={readOnly} /> : <QueueNameField register={register} errors={errors} readOnly={readOnly} />}
    </>
);

type TopicFieldsProps = Pick<EventSourceFieldsProps, "register" | "watch" | "errors" | "subscriptions" | "readOnly">;

const TopicFields = ({ register, watch, errors, subscriptions, readOnly }: TopicFieldsProps) => (
    <>
        <div className="mt-2 flex items-baseline justify-between">
            <PageLabel required>Topics</PageLabel>
            {!readOnly && (
                <Button testid="addTopic" type="button" variant="ghost" onClick={() => subscriptions.prepend({ topic: "" })}>
                    <Plus />
                    Add Topic
                </Button>
            )}
        </div>
        <div className="flex flex-col gap-2">
            {subscriptions.fields.map((field, index) => {
                const topicValue = watch(`subscriptions.${index}.topic`);
                const hasTopicError = errors.subscriptions?.root && (!topicValue || topicValue.trim() === "");

                return (
                    <div key={field.id} className="flex gap-2">
                        <Input {...register(`subscriptions.${index}.topic`)} readOnly={readOnly} aria-invalid={hasTopicError} />
                        {!readOnly && (
                            <Button type="button" variant="ghost" onClick={() => subscriptions.remove(index)} disabled={subscriptions.fields.length === 1}>
                                <X />
                            </Button>
                        )}
                    </div>
                );
            })}
        </div>
        {errors.subscriptions?.root && <ErrorLabel message={errors.subscriptions.root.message} />}
    </>
);

type RuleTextFieldProps = Pick<EventSourceFieldsProps, "register" | "errors" | "readOnly">;

const QueueNameField = ({ register, errors, readOnly }: RuleTextFieldProps) => {
    const messageId = useId();
    return (
        <div className="mt-2">
            <FormFieldLayoutItem label="Existing Queue Name" required error={errors.existingQueueName} helpText="The name of the queue on the event broker (e.g., commerce/orders/order-processing)." messageId={messageId}>
                <Input data-testid="existingQueueName" {...register("existingQueueName")} readOnly={readOnly} aria-invalid={!!errors.existingQueueName} aria-describedby={messageId} />
            </FormFieldLayoutItem>
        </div>
    );
};

const WorkflowNameField = ({ register, errors, readOnly }: RuleTextFieldProps) => {
    const messageId = useId();
    return (
        <div className="mt-4">
            <FormFieldLayoutItem label="Workflow Name" required error={errors.targetWorkflowName} messageId={messageId}>
                <Input data-testid="targetWorkflowName" {...register("targetWorkflowName")} readOnly={readOnly} aria-invalid={!!errors.targetWorkflowName} aria-describedby={messageId} />
            </FormFieldLayoutItem>
        </div>
    );
};
