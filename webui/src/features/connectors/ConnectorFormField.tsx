// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React, { useMemo } from "react";
import { useController, useFormContext } from "react-hook-form";

import { PasswordInput } from "@/common/form";
import { PageLabel, PageLabelWithValue } from "@/common/layout";
import { ErrorLabel } from "@/common/status";

import { Input } from "@/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";
import { Textarea } from "@/ui/textarea";

import type { ConnectorFieldSchema } from "@/types";

import { useStoredSecrets } from "./ConnectorEdit";
import { useIsFieldHighlighted } from "./HighlightFieldsContext";

interface ConnectorFormFieldProps {
    name: string;
    fieldConfig: ConnectorFieldSchema;
    error?: any;
    className?: string;
    disabled?: boolean;
}

type FieldOption = NonNullable<ConnectorFieldSchema["options"]>[number];

interface Choice {
    value: string;
    label: string;
    description?: string;
}

const fieldTestId = (name: string) => `connector-field-${name.replaceAll(".", "-")}`;

const toChoice = (opt: FieldOption): Choice => (typeof opt === "string" ? { value: opt, label: opt } : { value: opt.value, label: opt.label, description: opt.description || undefined });

interface ChoiceInputProps {
    name: string;
    placeholder?: string;
    choices: Choice[];
    value: string | undefined;
    onChange: (value: string) => void;
    disabled?: boolean;
}

const renderChoiceInput = ({ name, placeholder, choices, value, onChange, disabled }: ChoiceInputProps) => {
    return (
        <Select value={value} onValueChange={onChange} disabled={disabled}>
            <SelectTrigger id={name} data-testid={fieldTestId(name)}>
                <SelectValue placeholder={placeholder ?? "Select an option from the list"} />
            </SelectTrigger>
            <SelectContent>
                {choices.map(choice => (
                    <SelectItem key={choice.value} value={choice.value} description={choice.description}>
                        {choice.label}
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );
};

const remainingCharsClass = (remaining: number) => (remaining < 0 ? "text-(--error-wMain)" : "text-(--secondary-text-wMain)");

export const ConnectorFormField: React.FC<ConnectorFormFieldProps> = ({ name, error, className, fieldConfig, disabled }) => {
    const { hint, type, required, placeholder, options, label, maxLength } = fieldConfig;
    const { register, control } = useFormContext();
    const { field } = useController({ name });
    const storedSecrets = useStoredSecrets();
    const isHighlighted = useIsFieldHighlighted(name);

    return useMemo(() => {
        const registerOptions = type === "number" ? { valueAsNumber: true } : {};

        let inputElement;
        if (options && options.length > 0) {
            inputElement = renderChoiceInput({ name, placeholder, choices: options.map(toChoice), value: field.value, onChange: field.onChange, disabled });
        } else if (type === "textarea") {
            const currentLength = typeof field.value === "string" ? field.value.length : 0;
            const remainingChars = maxLength ? maxLength - currentLength : 0;

            inputElement = (
                <>
                    <Textarea {...register(name, registerOptions)} className="resize-none" aria-invalid={!!error} placeholder={placeholder} rows={3} disabled={disabled} data-testid={fieldTestId(name)} />
                    {maxLength && (
                        <div className="mt-1 flex items-center justify-between text-xs">
                            {error && <ErrorLabel className="!mt-0" message={error.message} />}
                            <div className={`ml-auto ${remainingCharsClass(remainingChars)}`}>{remainingChars}</div>
                        </div>
                    )}
                </>
            );
        } else if (type === "password") {
            inputElement = <PasswordInput name={name} control={control} hasStoredValue={storedSecrets.has(name)} placeholder={placeholder} rules={{ required }} invalid={!!error} />;
        } else {
            inputElement = <Input {...register(name, registerOptions)} type={type} aria-invalid={!!error} placeholder={placeholder} disabled={disabled} autoComplete="off" data-testid={fieldTestId(name)} />;
        }

        const showErrorBelowInput = error && !(type === "textarea" && maxLength);

        const containerTestId = type === "password" ? fieldTestId(name) : undefined;

        return (
            <PageLabelWithValue className={className} data-testid={containerTestId}>
                <PageLabel required={required}>{label}</PageLabel>
                {hint && <div>{hint}</div>}
                {inputElement}
                {showErrorBelowInput && <ErrorLabel message={error.message} />}
            </PageLabelWithValue>
        );
    }, [className, hint, error, label, required, name, register, placeholder, type, field, maxLength, control, storedSecrets, isHighlighted, disabled, options]);
};
