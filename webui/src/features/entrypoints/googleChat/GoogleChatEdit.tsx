// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useEffect, useMemo, useRef } from "react";
import { ExternalLink } from "lucide-react";
import { useWatch } from "react-hook-form";

import { useGateways } from "@/api/gateways";

import { useConfigContext } from "@/providers/contexts";

import { useIsRunAsSelectorEnabled } from "@/hooks/useIsRunAsSelectorEnabled";

import { PAGE_COMMON_CLASSES, PageLabel, PageSection } from "@/common/layout";

import { isBlankValue } from "@/utils/isBlankValue";
import { RUN_AS_CHOICE_REQUIRED_MESSAGE } from "@/utils/runAsMessages";

import { hasNoRunAsChoice, LoadingBlocker, MessageBanner, RunAsAccountBanners, RunAsSelect } from "@/common";
import { AppForm, CheckboxField, ChipListField, FieldShell, NumberField, SelectField, type SelectOption, TextAreaField, TextField, useAppForm } from "@/forms";
import type { Gateway } from "@/types";
import { DOC_LINKS } from "@/utils";

import type { GatewayEditProps } from "../GatewayEdit";
import { type AgentOption, findAgentOption, isAgentNotDeployed, type SystemUserOptions, useAgentOptions, useSystemUserOptions } from "../hooks";
import { runAsIsUnused, runAsPlaceholder } from "../runAs";

import { ConnectSection } from "./ConnectSection";
import { googleChatFormDefaults, hasStoredKey } from "./defaults";
import { parseDomainEntry } from "./domains";
import { addressSegment, endpointPrefix, googleChatExternalBase, isHttpsBase } from "./endpoint";
import { type GoogleChatDirty, type GoogleChatFormInput, type GoogleChatFormOutput, googleChatFormSchema, toGoogleChatValues } from "./schemas";

const NO_HTTPS_ADDRESS =
    "Google Chat can only send events to an https address, and this deployment's external web address (WEBUI_FRONTEND_SERVER_URL) is not set to one. Set it to the deployment's public https address, or create the entrypoint through YAML or the API with a webhook URL override (endpoint_url).";

const WEBHOOK_PATH_HELP = "Forms part of the address that Google Chat sends events to. It can't be changed after the entrypoint is created and it can't have a duplicated name.";

const NOT_DEPLOYED = "Not deployed";
const DESCRIPTION_MAX = 1000;

function agentItems(options: AgentOption[], value: string): SelectOption[] {
    const items = options.map(option => ({ value: option.name, label: isAgentNotDeployed(option) ? `${option.displayName} (${NOT_DEPLOYED})` : option.displayName }));
    if (!value || items.some(item => item.value === value)) return items;
    const known = findAgentOption(options, value);
    if (known) return items.map(item => (item.value === known.name ? { ...item, value } : item));
    return [...items, { value, label: `${value} (${NOT_DEPLOYED})` }];
}

function AgentField() {
    const options = useAgentOptions();
    const value = useWatch<GoogleChatFormInput, "values.default_agent_name">({ name: "values.default_agent_name" });
    const items = useMemo(() => agentItems(options, value ?? ""), [options, value]);
    return <SelectField name="values.default_agent_name" label="Assigned agent" description="The agent that handles messages when no specific agent is mentioned." required options={items} placeholder="Select an agent" />;
}

const RUN_AS_HINT = "Agent Mesh service account this entrypoint runs as. Used for messages in spaces; direct messages always run as the sender.";

function RunAsField({ choices, isNew, mustChoose }: Readonly<{ choices: SystemUserOptions; isNew: boolean; mustChoose: boolean }>) {
    const value = useWatch<GoogleChatFormInput, "values.run_as">({ name: "values.run_as" });
    const nothingToChoose = hasNoRunAsChoice(choices.accounts, value ?? "", choices.isLoaded);
    return (
        <div className="space-y-2">
            <RunAsAccountBanners loadFailed={choices.isError} noAccounts={mustChoose && nothingToChoose} />
            <div className="md:w-1/2">
                <FieldShell name="values.run_as" label="Run As Service Account" description={RUN_AS_HINT} required={isNew}>
                    {({ field, fieldState, controlProps }) => (
                        <RunAsSelect
                            value={field.value ?? ""}
                            onValueChange={field.onChange}
                            accounts={choices.accounts}
                            placeholder={runAsPlaceholder(isNew)}
                            disabled={nothingToChoose}
                            invalid={fieldState.invalid}
                            triggerProps={{ id: controlProps.id, "aria-describedby": controlProps["aria-describedby"], "aria-required": controlProps["aria-required"], ref: field.ref, onBlur: field.onBlur }}
                        />
                    )}
                </FieldShell>
            </div>
        </div>
    );
}

function runAsChoiceMessage(choices: SystemUserOptions, enabled: boolean, mustChoose: boolean): string | null {
    if (!enabled || !mustChoose || (!choices.isLoaded && !choices.isError)) return null;
    return RUN_AS_CHOICE_REQUIRED_MESSAGE;
}

function Section({ title, children }: Readonly<{ title: string; children: ReactNode }>) {
    return (
        <PageSection className="mt-14">
            <div className="pb-2.5 text-lg font-semibold">{title}</div>
            <div className="space-y-6">{children}</div>
        </PageSection>
    );
}

function PrerequisitesNote({ text }: Readonly<{ text?: string }>) {
    return (
        <p className="text-sm">
            {text}{" "}
            <a href={DOC_LINKS.buildingEntrypointsGoogleChatPrerequisites} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-semibold text-(--primary-wMain) hover:underline">
                Learn about Google Chat prerequisites <ExternalLink className="size-4" />
            </a>
        </p>
    );
}

function SlugField({ isNew, prefix, segment }: Readonly<{ isNew: boolean; prefix: string; segment: string }>) {
    if (isNew) return <TextField name="slug" label="Webhook path" description={WEBHOOK_PATH_HELP} required prefix={prefix} />;
    return (
        <div>
            <PageLabel className="mb-1">Webhook path</PageLabel>
            <div className="font-mono text-sm">{`${prefix}${segment}`}</div>
        </div>
    );
}

export function GoogleChatEdit({ schemaInfo, initialGatewayToEdit, isNew = false, onSubmit, onDirtyStateChange, footer }: Readonly<GatewayEditProps>) {
    const { googleChatEndpointBase } = useConfigContext();
    const storedKey = hasStoredKey(initialGatewayToEdit);
    const entrypointId = isNew ? undefined : initialGatewayToEdit?.id;
    const { data: gateways } = useGateways();
    const others = useMemo(() => (gateways ?? []).filter(gateway => gateway.id !== entrypointId), [gateways, entrypointId]);
    const takenSlugs = useMemo(() => new Set(others.flatMap(gateway => (gateway.slug ? [gateway.slug] : []))), [others]);
    const takenNames = useMemo(() => new Set(others.map(gateway => gateway.name)), [others]);
    const runAsSelectorEnabled = useIsRunAsSelectorEnabled();
    const runAsChoices = useSystemUserOptions({ enabled: runAsSelectorEnabled });
    const storedRunAs = typeof initialGatewayToEdit?.values?.run_as === "string" ? initialGatewayToEdit.values.run_as.trim() : "";
    const storedRunAsUnused = runAsIsUnused(schemaInfo.type, initialGatewayToEdit?.values);
    const runAsMustBeChosen = isNew || storedRunAs !== "" || storedRunAsUnused;
    const choiceMessage = runAsChoiceMessage(runAsChoices, runAsSelectorEnabled, runAsMustBeChosen);
    const schema = useMemo(() => googleChatFormSchema({ isNew, hasStoredKey: storedKey, takenSlugs, takenNames, runAsChoiceMessage: choiceMessage }), [isNew, storedKey, takenSlugs, takenNames, choiceMessage]);
    const initialValues = useMemo(() => googleChatFormDefaults(schemaInfo, initialGatewayToEdit, isNew), [schemaInfo, initialGatewayToEdit, isNew]);
    const prefix = endpointPrefix(googleChatExternalBase(googleChatEndpointBase));
    const form = useAppForm(schema, isNew ? { defaultValues: initialValues } : { values: initialValues });
    const { isDirty } = form.formState;
    const { defaultAccountName } = runAsChoices;
    const keepsRealUser = useWatch({ control: form.control, name: "values.use_user_identity_in_channels" });
    const prefilledRunAs = useRef(false);

    useEffect(() => {
        if (!isNew || !runAsSelectorEnabled || !defaultAccountName) return;
        const value = form.getValues("values.run_as");
        if (!keepsRealUser && isBlankValue(value)) {
            form.setValue("values.run_as", defaultAccountName);
            prefilledRunAs.current = true;
        } else if (keepsRealUser && prefilledRunAs.current && value === defaultAccountName) {
            form.setValue("values.run_as", "");
            prefilledRunAs.current = false;
        }
    }, [isNew, runAsSelectorEnabled, defaultAccountName, keepsRealUser, form]);

    useEffect(() => {
        onDirtyStateChange?.(isDirty);
    }, [isDirty, onDirtyStateChange]);

    const submit = (output: GoogleChatFormOutput) => {
        const dirty: GoogleChatDirty | null = isNew ? null : form.formState.dirtyFields;
        const gateway: Gateway = {
            ...(initialGatewayToEdit ?? { type: schemaInfo.type, values: {} }),
            name: output.name,
            description: output.description,
            slug: output.slug,
            values: isNew ? { ...toGoogleChatValues(output, dirty), endpoint_url: "" } : toGoogleChatValues(output, dirty),
        };
        return onSubmit(gateway);
    };

    if (runAsChoices.isLoading) return <LoadingBlocker isLoading />;

    return (
        <div className={PAGE_COMMON_CLASSES}>
            <AppForm form={form} onSubmit={submit} id="gateway-form" className="gap-0">
                <PageSection className="mt-8 space-y-6">
                    <div>
                        <PageLabel className="mb-1">Type</PageLabel>
                        <div data-testid="entrypointType">{schemaInfo.name}</div>
                    </div>
                    <TextField name="name" label="Name" required />
                    <TextAreaField name="description" label="Description" required maxLength={DESCRIPTION_MAX} />
                </PageSection>
                <Section title="Entrypoint Configuration">
                    {isNew && !isHttpsBase(googleChatEndpointBase) && <MessageBanner variant="warning" message={NO_HTTPS_ADDRESS} />}
                    <PrerequisitesNote text={schemaInfo.warning} />
                    <SlugField isNew={isNew} prefix={prefix} segment={addressSegment(initialGatewayToEdit?.slug, entrypointId)} />
                    <ConnectSection hasStoredKey={storedKey} />
                </Section>
                <Section title="Access">
                    <ChipListField name="values.allowed_email_domains" label="Allowed email domains" description="Only people at these domains can message the app. Leave empty to allow everyone." parseEntry={parseDomainEntry} />
                    <CheckboxField
                        name="values.use_user_identity_in_channels"
                        label="Use real user identity in spaces"
                        description="When not selected, messages in spaces run as an Agent Mesh service account. Direct messages always run as the sender."
                    />
                    {runAsSelectorEnabled && !keepsRealUser && <RunAsField choices={runAsChoices} isNew={isNew} mustChoose={runAsMustBeChosen} />}
                </Section>
                <Section title="Agent Settings">
                    <div className="md:w-1/2">
                        <AgentField />
                    </div>
                    <NumberField name="values.thread_history_limit" label="Thread history" description="The number of earlier thread messages that the agent reads. A value of 0 turns off thread history." min={0} max={100} />
                    <TextField
                        name="values.artifact_drive_folder_id"
                        label="Drive folder link"
                        description="Files that the agent creates go here and are shared with the person who asked for them. Use a shared drive only for these files, because anyone who can open the drive can open every file in it."
                    />
                </Section>
                {footer}
            </AppForm>
        </div>
    );
}
