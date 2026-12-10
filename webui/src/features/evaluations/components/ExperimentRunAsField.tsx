// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { AlertTriangle, XCircle } from "lucide-react";

import { PageInlineRow } from "@/common/layout";

import { hasNoRunAsChoice, RunAsAccountBanners, RunAsSelect } from "@/common";

import type { ExperimentRunAs } from "../hooks/useExperimentRunAs";

export const RUN_AS_FIELD_LABEL = "Run As Service Account";

export const RUN_AS_HINT = "Agent Mesh service account this experiment runs as. Used for every run and for its tool sign-ins.";

export const RUN_AS_CHANGED_NOTICE = "Tools signed in for the previous service account may need to be connected again under Connect Tools after saving.";

interface ExperimentRunAsFieldProps {
    runAs: ExperimentRunAs;
    value: string;
    onChange: (sub: string) => void;
    required: boolean;
    disabled: boolean;
    placeholder?: string;
    changed?: boolean;
    error?: string;
}

function RunAsFieldNote({ error, changed }: Readonly<{ error?: string; changed: boolean }>) {
    if (error) {
        return (
            <span data-testid="runAsError" className="inline-flex items-center gap-1.5 text-xs text-(--secondary-text-wMain)">
                <XCircle className="size-3.5 shrink-0 text-(--error-wMain)" />
                {error}
            </span>
        );
    }
    if (changed) {
        return (
            <span data-testid="runAsChangedNotice" className="inline-flex items-center gap-1.5 text-xs text-(--secondary-text-wMain)">
                <AlertTriangle className="size-3.5 shrink-0 text-(--warning-w100)" />
                {RUN_AS_CHANGED_NOTICE}
            </span>
        );
    }
    return <span className="text-xs text-(--secondary-text-wMain)">{RUN_AS_HINT}</span>;
}

export function ExperimentRunAsField({ runAs, value, onChange, required, disabled, placeholder, changed = false, error }: Readonly<ExperimentRunAsFieldProps>) {
    const nothingToChoose = hasNoRunAsChoice(runAs.accounts, value, runAs.isLoaded);
    return (
        <PageInlineRow label={RUN_AS_FIELD_LABEL} required={required}>
            <div className="flex flex-col gap-1">
                <RunAsAccountBanners loadFailed={runAs.isError} noAccounts={required && nothingToChoose} />
                <div className="flex items-center gap-3">
                    <div className="min-w-0 flex-1">
                        <RunAsSelect value={value} onValueChange={onChange} accounts={runAs.accounts} placeholder={placeholder} disabled={disabled || nothingToChoose} ariaLabel={RUN_AS_FIELD_LABEL} testid="experimentRunAs" />
                    </div>
                    <div className="w-36 shrink-0" />
                </div>
                <RunAsFieldNote error={error} changed={changed} />
            </div>
        </PageInlineRow>
    );
}
