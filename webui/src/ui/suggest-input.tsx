// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type KeyboardEvent, type ReactNode, useId, useRef, useState } from "react";

import { cn } from "@/utils";

import { useWheelScroll } from "./hooks/useWheelScroll";
import { Input } from "./input";
import { Popover, PopoverAnchor, PopoverContent } from "./popover";

export interface SuggestInputProps<T> {
    value: string;
    onValueChange: (value: string) => void;
    suggestions: readonly T[];
    getSuggestionValue: (suggestion: T) => string;
    renderSuggestion: (suggestion: T) => ReactNode;
    onCommit: (value: string) => void;
    validate?: (value: string) => string | undefined;
    help?: ReactNode;
    "aria-label": string;
    listLabel: string;
    optionClassName?: string;
    disabled?: boolean;
}

export function SuggestInput<T>({ value, onValueChange, suggestions, getSuggestionValue, renderSuggestion, onCommit, validate, help, "aria-label": ariaLabel, listLabel, optionClassName, disabled }: Readonly<SuggestInputProps<T>>) {
    const [error, setError] = useState<string>();
    const [listOpen, setListOpen] = useState(false);
    const [active, setActive] = useState(-1);

    const errorId = useId();
    const helpId = useId();
    const listId = useId();
    const input = useRef<HTMLInputElement>(null);
    const anchor = useRef<HTMLDivElement>(null);
    const list = useRef<HTMLDivElement>(null);

    const open = listOpen && suggestions.length > 0;
    const optionId = (index: number) => `${listId}-option-${index}`;
    useWheelScroll(list, open);

    const highlight = (index: number) => {
        setActive(index);
        if (index >= 0) document.getElementById(optionId(index))?.scrollIntoView({ block: "nearest" });
    };

    const commit = (raw: string) => {
        const next = raw.trim();
        if (!next) return;
        input.current?.focus();
        const problem = validate?.(next);
        if (problem) {
            setError(problem);
            return;
        }
        onCommit(next);
        onValueChange("");
        setError(undefined);
        setActive(-1);
        setListOpen(false);
    };

    const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
        switch (event.key) {
            case "ArrowDown":
                if (suggestions.length === 0) return;
                event.preventDefault();
                setListOpen(true);
                highlight(Math.min(active + 1, suggestions.length - 1));
                return;
            case "ArrowUp":
                if (!open) return;
                event.preventDefault();
                highlight(Math.max(active - 1, -1));
                return;
            case "Escape":
                if (!open) return;
                event.preventDefault();
                event.stopPropagation();
                setListOpen(false);
                setActive(-1);
                return;
            case "Enter":
                event.preventDefault();
                commit(open && suggestions[active] !== undefined ? getSuggestionValue(suggestions[active]) : value);
                return;
            default:
                return;
        }
    };

    let describedBy: string | undefined;
    if (error) describedBy = errorId;
    else if (help) describedBy = helpId;

    return (
        <div className="flex flex-col gap-1">
            <Popover
                open={open}
                onOpenChange={next => {
                    if (next) return;
                    setListOpen(false);
                    setActive(-1);
                }}
            >
                <PopoverAnchor asChild>
                    <div ref={anchor}>
                        <Input
                            value={value}
                            onChange={event => {
                                onValueChange(event.target.value);
                                setError(undefined);
                                setListOpen(true);
                                setActive(-1);
                            }}
                            onClick={() => setListOpen(true)}
                            onKeyDown={onKeyDown}
                            ref={input}
                            role="combobox"
                            aria-label={ariaLabel}
                            aria-autocomplete="list"
                            aria-expanded={open}
                            aria-controls={open ? listId : undefined}
                            aria-activedescendant={open && active >= 0 ? optionId(active) : undefined}
                            aria-invalid={Boolean(error)}
                            aria-describedby={describedBy}
                            autoComplete="off"
                            disabled={disabled}
                        />
                    </div>
                </PopoverAnchor>
                <PopoverContent
                    align="start"
                    className="w-(--radix-popover-trigger-width) p-1"
                    onOpenAutoFocus={event => event.preventDefault()}
                    onInteractOutside={event => {
                        if (anchor.current?.contains(event.target as Node)) event.preventDefault();
                    }}
                >
                    <div ref={list} id={listId} role="listbox" aria-label={listLabel} className="max-h-104 overflow-y-auto">
                        {suggestions.map((suggestion, index) => (
                            <div
                                key={getSuggestionValue(suggestion)}
                                id={optionId(index)}
                                role="option"
                                aria-selected={index === active}
                                tabIndex={-1}
                                onMouseDown={event => event.preventDefault()}
                                onClick={() => commit(getSuggestionValue(suggestion))}
                                onKeyDown={event => {
                                    if (event.key === "Enter") commit(getSuggestionValue(suggestion));
                                }}
                                onMouseEnter={() => setActive(index)}
                                className={cn("cursor-pointer rounded-xs px-2", index === active && "bg-(--primary-w10)", optionClassName)}
                            >
                                {renderSuggestion(suggestion)}
                            </div>
                        ))}
                    </div>
                </PopoverContent>
            </Popover>
            {error && (
                <span id={errorId} role="alert" className="text-xs text-(--error-wMain)">
                    {error}
                </span>
            )}
            {!error && help && (
                <span id={helpId} className="text-xs text-(--secondary-text-wMain)">
                    {help}
                </span>
            )}
        </div>
    );
}
