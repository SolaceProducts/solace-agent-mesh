// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ComponentProps, useMemo } from "react";

import { isBlankValue } from "@/utils/isBlankValue";

import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/ui/select";

import { cn } from "@/utils";

import { type RunAsChoice, withStoredAccount } from "./runAsChoices";

const NO_DISPLAY_NAME = "—";

type RunAsTriggerProps = Pick<ComponentProps<typeof SelectTrigger>, "id" | "ref" | "onBlur" | "aria-describedby" | "aria-required">;

interface RunAsSelectProps {
    readonly value: string;
    readonly onValueChange: (account: string) => void;
    readonly accounts: readonly RunAsChoice[];
    readonly placeholder?: string;
    readonly disabled?: boolean;
    readonly readonly?: boolean;
    readonly invalid?: boolean;
    readonly className?: string;
    readonly triggerProps?: RunAsTriggerProps;
    readonly ariaLabel?: string;
    readonly testid?: string;
}

export function RunAsSelect({ value, onValueChange, accounts, placeholder, disabled = false, readonly, invalid, className, triggerProps, ariaLabel, testid }: RunAsSelectProps) {
    const shown = useMemo(() => withStoredAccount(accounts, value), [accounts, value]);
    return (
        <Select value={isBlankValue(value) ? "" : value} onValueChange={onValueChange} disabled={disabled} readonly={readonly}>
            <SelectTrigger aria-label={ariaLabel} data-testid={testid} invalid={invalid} readonly={readonly} className={cn("w-full", className)} {...triggerProps}>
                <SelectValue placeholder={placeholder} />
            </SelectTrigger>
            <SelectContent className="max-w-(--radix-select-trigger-width)">
                {shown.map(account => (
                    <SelectItem key={account.value} value={account.value} description={account.displayName || NO_DISPLAY_NAME} className="wrap-anywhere">
                        {account.value}
                    </SelectItem>
                ))}
            </SelectContent>
        </Select>
    );
}
