// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

import { cn } from "@/utils";

interface ExplainedProps {
    readonly text: string;
    readonly reason?: string;
    readonly testId?: string;
    readonly standIn?: boolean;
}

export function Explained({ text, reason, testId, standIn = false }: ExplainedProps) {
    const className = cn(standIn && "text-(--secondary-text-wMain)", standIn && reason && "underline decoration-dotted underline-offset-4");
    if (!reason)
        return (
            <span data-testid={testId} className={className || undefined}>
                {text}
            </span>
        );
    return (
        <Tooltip>
            <TooltipTrigger type="button" data-testid={testId} className={cn("font-inherit cursor-help border-0 bg-transparent p-0 text-inherit", className)}>
                {text}
            </TooltipTrigger>
            <TooltipContent className="max-w-xs">{reason}</TooltipContent>
        </Tooltip>
    );
}
