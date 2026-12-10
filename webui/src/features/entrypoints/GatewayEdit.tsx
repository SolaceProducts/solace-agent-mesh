// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type Ref, useCallback, useEffect, useImperativeHandle, useMemo, useRef, useState } from "react";
import { zodResolver } from "@hookform/resolvers/zod";
import { ExternalLink } from "lucide-react";
import { type FieldErrors, FormProvider, type Resolver, useForm, useWatch } from "react-hook-form";

import { gatewaysApi } from "@/api/gateways";

import { useSecretAwareSubmit } from "@/hooks/useSecretAwareSubmit";
import { StoredSecretsContext, useStoredSecrets, useTrackStoredSecrets } from "@/hooks/useStoredSecrets";

import { PAGE_COMMON_CLASSES, PageLabel, PageSection } from "@/common/layout";
import { trackFormErrors } from "@/common/product-analytics/trackFormErrors";

import { getErrorMessage } from "@/utils/api";
import { matchesConditionalDisplay } from "@/utils/conditionalDisplay";
import { processBackendValuesForForm } from "@/utils/formDefaults";
import { isBlankValue } from "@/utils/isBlankValue";
import { RUN_AS_CHOICE_REQUIRED_MESSAGE } from "@/utils/runAsMessages";

import { LoadingBlocker, MessageBanner, RunAsAccountBanners } from "@/common";
import type { EventRule, Gateway, GatewayConnectionTestRequest, GatewayFieldSchema, GatewaySchema } from "@/types";

import { supportsCustomEndpoint } from "./customEndpoint";
import { EntrypointStepHeading } from "./EntrypointStepHeading";
import { EntrypointSummary } from "./EntrypointSummary";
import { type EntrypointWizardStep, sectionTitleClasses, stepFillsPane, stepPageClasses } from "./entrypointWizard";
import { eventRuleProblems } from "./eventRuleSchemas";
import { EventRulesStep } from "./EventRulesStep";
import { GatewayFormField } from "./GatewayFormField";
import { useSystemUserOptions } from "./hooks";
import { useConnectionGatedSubmit } from "./hooks/useConnectionGatedSubmit";
import { useEventRuleDrafts } from "./hooks/useEventRuleDrafts";
import { useEventRuleRunAs } from "./hooks/useEventRuleRunAs";
import { createFullGatewaySchemaValidator } from "./hooks/useGatewaySchemas";
import { isRunAsField, runAsBlankMeansDefault, runAsChoiceIsMissing, runAsFieldIsHidden, runAsFieldsNeedingAChoice, runAsIsIgnored, runAsPlaceholder, withoutUnusedRunAs } from "./runAs";
import { ScrolledErrorBanner } from "./ScrolledErrorBanner";
import { connectionTestDestinationChanged, isConnectionTestCredential } from "./utils/connectionTestDestination";
import { type FieldEntry, groupFieldsIntoSections } from "./utils/fieldSections";
import { sortFieldsByOrder } from "./utils/sortFieldsByOrder";
import { WHATSAPP_PREREQUISITES_DOCS_URL } from "./utils/whatsapp";
import { WhatsAppTemplateDialog } from "./WhatsAppTemplateDialog";

export { useStoredSecrets };

const groupFieldsIntoRows = (fields: FieldEntry[]): FieldEntry[][] => {
    const rows: FieldEntry[][] = [];
    for (const entry of fields) {
        const previousRow = rows.at(-1);
        const rowGroup = entry[1].rowGroup;
        if (rowGroup && previousRow?.[0][1].rowGroup === rowGroup) {
            previousRow.push(entry);
        } else {
            rows.push([entry]);
        }
    }
    return rows;
};

const EVENT_MESH_TEST_CONNECTION_FIELD = "tls_skip_verify";
const EVENT_MESH_CREDENTIAL_FIELD = "broker_password";

const CONNECTION_GATE_MESSAGE = "Cannot save: the broker connection test failed.";

const connectionGateMessage = (testMessage: string | null | undefined): string => (testMessage ? `${CONNECTION_GATE_MESSAGE} ${testMessage}` : CONNECTION_GATE_MESSAGE);

const PREREQUISITE_DOCS_LINKS: Partial<Record<string, { label: string; href: string }>> = {
    whatsapp: { label: "Learn more about WhatsApp prerequisites", href: WHATSAPP_PREREQUISITES_DOCS_URL },
};

export interface GatewayEditApi {
    validateStep: (step: EntrypointWizardStep) => Promise<boolean>;
}

export interface GatewayEditWizard {
    step: EntrypointWizardStep;
}

export interface GatewayEditProps {
    schemaInfo: GatewaySchema;
    initialGatewayToEdit?: Gateway;
    isNew?: boolean;
    onSubmit: (data: Gateway) => Promise<void> | void;
    onDirtyStateChange?: (isDirty: boolean) => void;
    onConnectionTestChange?: (isTesting: boolean) => void;
    footer?: React.ReactNode;
    wizard?: GatewayEditWizard;
    apiRef?: Ref<GatewayEditApi>;
}

const isRulesField = ([, fieldConfig]: FieldEntry): boolean => fieldConfig.type === "event_rules";

function buildNewGatewayValues(schemaInfo: GatewaySchema): Record<string, any> {
    const values: Record<string, any> = {};
    for (const [fieldName, fieldConfig] of Object.entries(schemaInfo.schema)) {
        if (fieldConfig.default !== undefined) {
            values[fieldName] = fieldConfig.default;
        }
        if ((fieldConfig.type === "string" || fieldConfig.type === "password") && values[fieldName] === undefined) {
            values[fieldName] = "";
        }
    }
    return values;
}

function buildGatewayDefaultValues(isNew: boolean | undefined, schemaInfo: GatewaySchema | null, initialGatewayToEdit: Gateway | undefined): any {
    if (isNew && schemaInfo) {
        const base: Record<string, any> = { name: "", description: "", values: buildNewGatewayValues(schemaInfo) };
        if (supportsCustomEndpoint(schemaInfo.type)) base.slug = "";
        return base;
    }
    if (initialGatewayToEdit?.values && schemaInfo?.schema) {
        return { ...initialGatewayToEdit, values: processBackendValuesForForm(initialGatewayToEdit.values, schemaInfo.schema) };
    }
    return initialGatewayToEdit;
}

const GatewayEditForm = ({ schemaInfo, initialGatewayToEdit, isNew, onSubmit, onDirtyStateChange, onConnectionTestChange, footer, wizard, apiRef }: GatewayEditProps) => {
    const fieldsWithStoredSecrets = useTrackStoredSecrets(initialGatewayToEdit?.values);

    const [submitErrorMessage, setSubmitErrorMessage] = useState<string | null>(null);

    const [isTestingConnection, setIsTestingConnection] = useState(false);
    const [isTemplateLookupOpen, setIsTemplateLookupOpen] = useState(false);
    const [connectionTestResult, setConnectionTestResult] = useState<{
        success: boolean;
        message: string;
    } | null>(null);

    const defaultValues = useMemo(() => buildGatewayDefaultValues(isNew, schemaInfo, initialGatewayToEdit), [isNew, schemaInfo, initialGatewayToEdit]);

    const schemaValidator = useMemo(() => {
        if (!schemaInfo) return undefined;
        return createFullGatewaySchemaValidator(schemaInfo, !isNew);
    }, [schemaInfo, isNew]);

    const runAsErrorsFor = useRef<(values: Record<string, unknown> | undefined) => Record<string, { type: string; message: string }>>(() => ({}));
    const schemaResolver = useMemo(() => (schemaValidator ? zodResolver(schemaValidator) : undefined), [schemaValidator]);
    const resolver = useCallback<Resolver<Gateway>>(
        async (values, context, options) => {
            const result = schemaResolver ? await (schemaResolver as unknown as Resolver<Gateway>)(values, context, options) : { values, errors: {} };
            const runAsErrors = runAsErrorsFor.current(values.values as Record<string, unknown> | undefined);
            if (Object.keys(runAsErrors).length === 0) return result;
            const schemaErrors: FieldErrors<Gateway> = result.errors;
            return { values: {}, errors: { ...schemaErrors, values: { ...schemaErrors.values, ...runAsErrors } } };
        },
        [schemaResolver]
    );

    const methods = useForm<Gateway>({
        resolver,
        defaultValues: defaultValues as any,
        mode: "onSubmit",
    });

    const {
        register,
        control,
        formState: { errors, isDirty, dirtyFields, touchedFields },
        handleSubmit,
        reset,
        watch,
        setValue,
    } = methods;

    const formValues = watch("values");

    const runAsFieldNames = useMemo(
        () =>
            Object.entries(schemaInfo?.schema ?? {})
                .filter(([, field]) => isRunAsField(field))
                .map(([fieldName]) => fieldName),
        [schemaInfo]
    );
    const runAsChoices = useSystemUserOptions({ enabled: runAsFieldNames.length > 0 });
    const { defaultAccountName } = runAsChoices;

    useEffect(() => {
        runAsErrorsFor.current = values => {
            if (!runAsChoices.isLoaded && !runAsChoices.isError) return {};
            const unchosen = runAsFieldsNeedingAChoice({
                gatewayType: schemaInfo.type,
                schema: schemaInfo.schema,
                values,
                initialValues: initialGatewayToEdit?.values as Record<string, unknown> | undefined,
                isNew: !!isNew,
            });
            const message = RUN_AS_CHOICE_REQUIRED_MESSAGE;
            return Object.fromEntries(unchosen.map(fieldName => [fieldName, { type: "manual", message }]));
        };
    }, [runAsChoices.isLoaded, runAsChoices.isError, schemaInfo.type, schemaInfo.schema, initialGatewayToEdit?.values, isNew]);

    const runAsMissing = runAsChoiceIsMissing({
        gatewayType: schemaInfo.type,
        schema: schemaInfo.schema ?? {},
        values: formValues as Record<string, unknown> | undefined,
        initialValues: initialGatewayToEdit?.values as Record<string, unknown> | undefined,
        isNew: !!isNew,
    });
    const noRunAsAccounts = runAsMissing && runAsChoices.isLoaded && runAsChoices.accounts.length === 0;

    const initialRules = (defaultValues as { values?: { event_rules?: EventRule[] } } | undefined)?.values?.event_rules ?? [];
    const eventRuleRunAs = useEventRuleRunAs(Object.values(schemaInfo?.schema ?? {}).some(field => field.type === "event_rules"));
    const ruleDrafts = useEventRuleDrafts(initialRules, { runAsRequiredFor: eventRuleRunAs.requiredFor });
    const runAsAccountsLoading = runAsChoices.isLoading || eventRuleRunAs.choices.isLoading;

    useEffect(() => {
        reset(defaultValues, { keepDirtyValues: isNew, keepTouched: isNew });
    }, [reset, defaultValues, isNew]);

    const formValuesJson = JSON.stringify(formValues);

    const prefilledRunAs = useRef(new Set<string>());

    useEffect(() => {
        if (!isNew || !defaultAccountName || !runAsBlankMeansDefault(schemaInfo.type)) return;
        const currentValues = methods.getValues("values") as Record<string, unknown> | undefined;
        const ignored = runAsIsIgnored(schemaInfo.type, currentValues);
        for (const fieldName of runAsFieldNames) {
            const fieldPath = `values.${fieldName}` as const;
            const used = !ignored && matchesConditionalDisplay(schemaInfo.schema?.[fieldName]?.conditionalDisplay, currentValues);
            const value = methods.getValues(fieldPath as any);
            if (used && isBlankValue(value)) {
                setValue(fieldPath as any, defaultAccountName, { shouldDirty: false });
                prefilledRunAs.current.add(fieldName);
            } else if (!used && prefilledRunAs.current.has(fieldName) && value === defaultAccountName) {
                setValue(fieldPath as any, "", { shouldDirty: false });
                prefilledRunAs.current.delete(fieldName);
            }
        }
    }, [isNew, defaultAccountName, defaultValues, formValuesJson, runAsFieldNames, schemaInfo.type, schemaInfo.schema, methods, setValue]);

    useEffect(() => {
        onDirtyStateChange?.(isDirty || ruleDrafts.isDirty);
    }, [isDirty, ruleDrafts.isDirty, onDirtyStateChange]);

    const submitWithoutUnusedRunAs = useCallback((gateway: Gateway) => onSubmit(schemaInfo?.schema && gateway.values ? { ...gateway, values: withoutUnusedRunAs(schemaInfo.type, schemaInfo.schema, gateway.values) } : gateway), [onSubmit, schemaInfo]);

    const onSubmitWithDirtyTracking = useSecretAwareSubmit({
        onSubmit: submitWithoutUnusedRunAs,
        isNew,
        formState: { dirtyFields, touchedFields },
        fieldsWithStoredSecrets,
        getFieldSchema: (fieldName: string) => schemaInfo.schema?.[fieldName],
    });

    const handleInvalidSubmit = useCallback(
        (formErrors: FieldErrors<Gateway>) => {
            trackFormErrors(formErrors, "entrypoint");
            const unshownProblems: string[] = [];
            const valueErrors = formErrors.values as Record<string, unknown> | undefined;
            if (valueErrors) {
                const currentValues = methods.getValues("values");
                for (const fieldName of Object.keys(valueErrors)) {
                    const fieldConfig = schemaInfo.schema?.[fieldName];
                    if (fieldConfig && !matchesConditionalDisplay(fieldConfig.conditionalDisplay, currentValues)) {
                        unshownProblems.push(fieldConfig.label ?? fieldName);
                    } else if (fieldConfig?.type === "event_rules") {
                        unshownProblems.push(...eventRuleProblems(valueErrors[fieldName], currentValues?.[fieldName]));
                    }
                }
            }
            setSubmitErrorMessage(unshownProblems.length > 0 ? `Cannot save. Please correct: ${unshownProblems.join(", ")}.` : null);
        },
        [schemaInfo, methods]
    );

    const formRef = useRef<HTMLFormElement>(null);
    useEffect(() => {
        const form = formRef.current;
        if (!form) return;
        const blockEnterSubmit = (e: KeyboardEvent) => {
            if (e.key === "Enter" && (e.target as HTMLElement).tagName === "INPUT") {
                e.preventDefault();
            }
        };
        form.addEventListener("keydown", blockEnterSubmit);
        return () => form.removeEventListener("keydown", blockEnterSubmit);
    }, []);

    const autoFillPairs = useMemo(() => {
        if (!schemaInfo?.schema) return [] as Array<{ target: string; source: string }>;
        const pairs: Array<{ target: string; source: string }> = [];
        for (const [fieldName, fieldConfig] of Object.entries(schemaInfo.schema)) {
            if (fieldConfig.defaultFromField) {
                pairs.push({ target: fieldName, source: fieldConfig.defaultFromField });
            }
        }
        return pairs;
    }, [schemaInfo]);

    const autoFillSourcePaths = useMemo(() => autoFillPairs.map(p => `values.${p.source}` as const), [autoFillPairs]);

    const autoFillSourceValues = useWatch({
        control,
        name: autoFillSourcePaths,
    }) as Array<unknown>;

    useEffect(() => {
        autoFillPairs.forEach((pair, idx) => {
            const sourceValue = autoFillSourceValues[idx];
            if (typeof sourceValue !== "string" || sourceValue === "") return;
            const userTouchedTarget = !!(touchedFields as any)?.values?.[pair.target];
            if (userTouchedTarget) return;
            const targetPath = `values.${pair.target}` as const;
            if (methods.getValues(targetPath as any) !== sourceValue) {
                setValue(targetPath as any, sourceValue, { shouldDirty: false });
            }
        });
    }, [autoFillPairs, autoFillSourceValues, setValue, touchedFields, methods]);

    const clearWhenHiddenFields = useMemo(() => {
        if (!schemaInfo?.schema) return [] as Array<[string, GatewayFieldSchema]>;
        return Object.entries(schemaInfo.schema).filter(([, fieldConfig]) => fieldConfig.clearWhenHidden);
    }, [schemaInfo]);

    useEffect(() => {
        const currentValues = methods.getValues("values") as Record<string, unknown>;
        for (const [fieldName, fieldConfig] of clearWhenHiddenFields) {
            if (matchesConditionalDisplay(fieldConfig.conditionalDisplay, currentValues)) continue;
            const fieldPath = `values.${fieldName}` as const;
            if (methods.getValues(fieldPath as any)) {
                setValue(fieldPath as any, "", { shouldDirty: true });
            }
        }
    }, [clearWhenHiddenFields, formValuesJson, methods, setValue]);

    const showCustomEndpoint = supportsCustomEndpoint(schemaInfo?.type, formValues);

    useEffect(() => {
        if (!showCustomEndpoint && methods.getValues("slug")) {
            setValue("slug", "", { shouldDirty: true });
        }
    }, [showCustomEndpoint, methods, setValue]);

    const { validate: validateRules, toRules, isDirty: rulesEdited } = ruleDrafts;

    const validateStep = useCallback(
        async (step: EntrypointWizardStep): Promise<boolean> => {
            if (step === "rules") {
                if (!validateRules()) return false;
                const rules = toRules();
                if (JSON.stringify(rules) !== JSON.stringify(methods.getValues("values.event_rules" as any))) setValue("values.event_rules" as any, rules, { shouldDirty: rulesEdited });
                return true;
            }
            if (step !== "broker") return true;
            const currentValues = methods.getValues("values");
            const valueFieldPaths = Object.entries(schemaInfo.schema)
                .filter(entry => !isRulesField(entry) && matchesConditionalDisplay(entry[1].conditionalDisplay, currentValues))
                .map(([fieldName]) => `values.${fieldName}`);
            const identityFieldPaths = ["name", "description", ...(showCustomEndpoint && isNew ? ["slug"] : [])];
            return methods.trigger([...identityFieldPaths, ...valueFieldPaths] as any, { shouldFocus: true });
        },
        [methods, setValue, validateRules, toRules, rulesEdited, schemaInfo.schema, showCustomEndpoint, isNew]
    );

    useImperativeHandle(apiRef, () => ({ validateStep }), [validateStep]);

    useEffect(() => {
        setConnectionTestResult(null);
        setSubmitErrorMessage(null);
    }, [formValuesJson]);

    const handleTestConnection = useCallback(async () => {
        if (isTestingConnection) return;

        setIsTestingConnection(true);
        setConnectionTestResult(null);

        try {
            const testRequest: GatewayConnectionTestRequest = {
                type: schemaInfo.type,
                values: formValues,
            };
            if (!isNew && initialGatewayToEdit?.id) {
                testRequest.gatewayId = initialGatewayToEdit.id;
            }

            const result = await gatewaysApi.testConnection(testRequest);
            setConnectionTestResult(result);
        } catch (error) {
            const errorMessage = getErrorMessage(error, "Connection test failed");
            setConnectionTestResult({
                success: false,
                message: errorMessage,
            });
        } finally {
            setIsTestingConnection(false);
        }
    }, [schemaInfo.type, formValues, isTestingConnection, isNew, initialGatewayToEdit?.id]);

    const gatedSubmit = useConnectionGatedSubmit({
        gatewayType: schemaInfo.type,
        gatewayId: initialGatewayToEdit?.id,
        isNew,
        onSubmit: onSubmitWithDirtyTracking,
        onTestingChange: setIsTestingConnection,
        onResult: setConnectionTestResult,
        onSavingTestChange: onConnectionTestChange,
    });

    const submitWithConnectionGate = useCallback(
        (data: Gateway) => {
            setSubmitErrorMessage(null);
            return gatedSubmit(data);
        },
        [gatedSubmit]
    );

    const shouldShowTestConnection = useMemo(() => {
        return schemaInfo.type === "event_mesh" || schemaInfo.type === "email";
    }, [schemaInfo.type]);

    const connectionTestDestinationIsChanged = !isNew && connectionTestDestinationChanged(schemaInfo.type, initialGatewayToEdit?.values, formValues);

    const isTestConnectionEnabled = useMemo(() => {
        const secretSatisfied = (field: string, typedValue: unknown) => !!typedValue || (fieldsWithStoredSecrets.has(`values.${field}`) && !connectionTestDestinationIsChanged);
        if (schemaInfo.type === "email") {
            const mailbox = formValues?.mailbox;
            const imapHost = formValues?.imap_host;
            const authMode = formValues?.auth_mode;
            if (!mailbox || !imapHost) return false;
            if (authMode === "oauth2") {
                return !!formValues?.oauth2_tenant_id && !!formValues?.oauth2_client_id && secretSatisfied("oauth2_client_secret", formValues?.oauth2_client_secret);
            }
            return secretSatisfied("imap_password", formValues?.imap_password);
        }
        const brokerUrl = formValues?.broker_url;
        const brokerVpn = formValues?.broker_vpn;
        const brokerUsername = formValues?.broker_username;

        return !!brokerUrl && !!brokerVpn && !!brokerUsername && secretSatisfied("broker_password", formValues?.broker_password);
    }, [
        schemaInfo.type,
        fieldsWithStoredSecrets,
        connectionTestDestinationIsChanged,
        formValues?.broker_url,
        formValues?.broker_vpn,
        formValues?.broker_username,
        formValues?.broker_password,
        formValues?.mailbox,
        formValues?.imap_host,
        formValues?.auth_mode,
        formValues?.imap_password,
        formValues?.oauth2_tenant_id,
        formValues?.oauth2_client_id,
        formValues?.oauth2_client_secret,
    ]);

    const shouldDisplayField = (fieldConfig: GatewayFieldSchema): boolean => !runAsFieldIsHidden(schemaInfo.type, fieldConfig, formValues) && matchesConditionalDisplay(fieldConfig.conditionalDisplay, formValues);

    const runAsRequiredOnCreate = !!isNew && runAsBlankMeansDefault(schemaInfo.type);

    const isConditionalFieldActive = (fieldConfig: GatewayFieldSchema): boolean => {
        return !!fieldConfig.required || (isRunAsField(fieldConfig) && runAsRequiredOnCreate);
    };

    const renderValuesField = ([fieldName, fieldConfig]: [string, GatewayFieldSchema], sideBySide: boolean) => {
        const fieldPath = `values.${fieldName}`;
        const fieldError = errors.values && typeof errors.values === "object" ? (errors.values as Record<string, any>)[fieldName] : undefined;

        const isEventMesh = schemaInfo.type === "event_mesh";
        const fieldOptsIntoTestConnection = fieldName === EVENT_MESH_TEST_CONNECTION_FIELD || fieldConfig.showTestConnection === true;
        const showTestConnectionForField = fieldOptsIntoTestConnection && shouldShowTestConnection;
        const testConnectionCredentialField = isEventMesh ? EVENT_MESH_CREDENTIAL_FIELD : fieldName;

        const showTemplateLookupForField = fieldConfig.showTemplateLookup === true;

        const formField = (
            <GatewayFormField
                key={fieldPath}
                name={fieldPath}
                label={fieldConfig.label}
                type={fieldConfig.type as any}
                required={isConditionalFieldActive(fieldConfig)}
                hint={fieldConfig.hint}
                options={fieldConfig.options}
                itemKey={fieldConfig.itemKey}
                itemLabel={fieldConfig.itemLabel}
                placeholder={isRunAsField(fieldConfig) && runAsBlankMeansDefault(schemaInfo.type) ? (fieldConfig.placeholder ?? runAsPlaceholder(!!isNew)) : fieldConfig.placeholder}
                fillWidth={sideBySide}
                register={register as any}
                control={control as any}
                error={fieldError}
                showTestConnection={showTestConnectionForField}
                onTestConnection={fieldOptsIntoTestConnection ? handleTestConnection : undefined}
                isTestingConnection={isTestingConnection}
                connectionTestResult={connectionTestResult}
                onDismissConnectionTest={() => setConnectionTestResult(null)}
                isTestConnectionEnabled={isTestConnectionEnabled}
                storedSecretNeedsReentry={connectionTestDestinationIsChanged && isConnectionTestCredential(schemaInfo.type, fieldName)}
                testConnectionNeedsReentry={connectionTestDestinationIsChanged && isConnectionTestCredential(schemaInfo.type, testConnectionCredentialField)}
                testConnectionCredentialTyped={!!formValues?.[testConnectionCredentialField]}
                showTemplateLookup={showTemplateLookupForField}
                onTemplateLookup={showTemplateLookupForField ? () => setIsTemplateLookupOpen(true) : undefined}
            />
        );
        if (!isRunAsField(fieldConfig)) return formField;
        return (
            <div key={fieldPath} className="space-y-2">
                <RunAsAccountBanners loadFailed={runAsChoices.isError} noAccounts={noRunAsAccounts} />
                {formField}
            </div>
        );
    };

    const prerequisitesDocsLink = PREREQUISITE_DOCS_LINKS[schemaInfo.type];

    const renderInlinePrerequisites = () => {
        if (!prerequisitesDocsLink || !schemaInfo.warning) return null;
        return (
            <p className="mb-2 text-sm" data-testid="entrypointPrerequisitesWarning">
                {schemaInfo.warning}{" "}
                <a href={prerequisitesDocsLink.href} target="_blank" rel="noopener noreferrer" className="inline-flex items-center gap-1 font-semibold text-(--primary-wMain) hover:underline">
                    {prerequisitesDocsLink.label} <ExternalLink className="size-4" />
                </a>
            </p>
        );
    };

    const renderFieldRow = (row: FieldEntry[]) => {
        if (row.length === 1) return renderValuesField(row[0], false);
        return (
            <div key={row[0][0]} className="grid grid-cols-1 gap-4 md:grid-cols-2" data-testid={`fieldRow-${row[0][1].rowGroup}`}>
                {row.map(field => renderValuesField(field, true))}
            </div>
        );
    };

    const renderValuesFields = (include: (entry: FieldEntry) => boolean = () => true) => {
        const configFields = schemaInfo.schema;
        const visibleFields = sortFieldsByOrder(configFields).filter(entry => include(entry) && shouldDisplayField(entry[1]));

        return groupFieldsIntoSections(visibleFields).map((section, index) => (
            <PageSection key={`${index}-${section.title}`} className={index === 0 ? "mt-8" : "mt-14"}>
                <div className={sectionTitleClasses(!!wizard)}>{section.title}</div>
                {index === 0 && renderInlinePrerequisites()}
                <div className="space-y-6">{groupFieldsIntoRows(section.fields).map(renderFieldRow)}</div>
            </PageSection>
        ));
    };

    const renderStepFields = () => {
        if (!wizard || wizard.step === "broker") return renderValuesFields(entry => !isRulesField(entry));
        if (wizard.step === "rules") return <EventRulesStep rules={ruleDrafts} runAs={eventRuleRunAs} />;
        return <EntrypointSummary name={watch("name")} description={watch("description")} schemaInfo={schemaInfo} values={(formValues ?? {}) as Record<string, unknown>} />;
    };

    const showIdentityFields = !wizard || wizard.step === "broker";

    const formContent = (
        <div className={wizard ? stepPageClasses(wizard.step) : PAGE_COMMON_CLASSES}>
            <form ref={formRef} id="gateway-form" className={stepFillsPane(wizard?.step) ? "flex min-h-0 flex-1 flex-col" : undefined} onSubmit={handleSubmit(submitWithConnectionGate, handleInvalidSubmit)}>
                {wizard && showIdentityFields && (
                    <div className="mb-6">
                        <EntrypointStepHeading step="broker" />
                    </div>
                )}
                {schemaInfo.warning && !prerequisitesDocsLink && showIdentityFields && <MessageBanner variant="info" className="mb-6" message={schemaInfo.warning} role="note" aria-live="off" data-testid="entrypointPrerequisitesWarning" />}
                {showIdentityFields && (
                    <PageSection className="gap-6">
                        <div>
                            <PageLabel className="mb-1">Type</PageLabel>
                            <div>{schemaInfo.name}</div>
                        </div>
                        <GatewayFormField name="name" label={wizard ? "Entrypoint Name" : "Name"} type="string" required register={register as any} error={errors.name as any} />
                        <GatewayFormField name="description" label="Description" type="text" required register={register as any} error={errors.description as any} maxLength={1000} />
                        {showCustomEndpoint &&
                            (isNew ? (
                                <GatewayFormField
                                    name="slug"
                                    label="Custom endpoint (optional)"
                                    type="string"
                                    register={register as any}
                                    error={errors.slug as any}
                                    hint="Sets the client-facing URL path /gw/<endpoint>. Lowercase letters, digits, and dashes; 3–63 characters. Leave blank to use the entrypoint's generated id. Cannot be changed after creation."
                                />
                            ) : (
                                initialGatewayToEdit?.slug && (
                                    <div>
                                        <PageLabel className="mb-1">Custom endpoint</PageLabel>
                                        <div className="font-mono text-sm">{initialGatewayToEdit.slug}</div>
                                    </div>
                                )
                            ))}
                    </PageSection>
                )}
                {renderStepFields()}
                <WhatsAppTemplateDialog
                    open={isTemplateLookupOpen}
                    onOpenChange={setIsTemplateLookupOpen}
                    values={(formValues ?? {}) as Record<string, unknown>}
                    gatewayId={isNew ? undefined : initialGatewayToEdit?.id}
                    onSelect={(name, language) => {
                        setValue("values.contact_request_template" as any, name, { shouldDirty: true });
                        setValue("values.contact_request_template_language" as any, language, { shouldDirty: true });
                    }}
                />
                {wizard?.step === "summary" && connectionTestResult && !connectionTestResult.success && (
                    <ScrolledErrorBanner message={connectionGateMessage(connectionTestResult.message)} onDismiss={() => setConnectionTestResult(null)} testId="summaryConnectionTestFailed" />
                )}
                {submitErrorMessage && <MessageBanner variant="error" message={submitErrorMessage} dismissible onDismiss={() => setSubmitErrorMessage(null)} className="mt-4" />}
                {footer}
            </form>
        </div>
    );

    return (
        <StoredSecretsContext.Provider value={fieldsWithStoredSecrets}>
            <FormProvider {...methods}>{runAsAccountsLoading ? <LoadingBlocker isLoading /> : formContent}</FormProvider>
        </StoredSecretsContext.Provider>
    );
};

export const GatewayEdit = (props: GatewayEditProps) => <GatewayEditForm key={props.initialGatewayToEdit?.id ?? "new"} {...props} />;
