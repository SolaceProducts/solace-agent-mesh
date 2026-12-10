// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Slot } from "@radix-ui/react-slot";
import { cva } from "class-variance-authority";
import type { ComponentProps } from "react";

import { cn } from "@/utils";

import { Tooltip, TooltipContent, TooltipTrigger } from "./tooltip";

type ChipVariant = "readOnly" | "action";

const chipVariants = cva("inline-flex h-6 max-w-full min-w-0 shrink items-center gap-1 overflow-hidden rounded-sm px-2 text-sm whitespace-nowrap transition-colors", {
    variants: {
        variant: {
            readOnly: "bg-(--chip-bg) text-(--chip-text) cursor-text",
            action: "bg-(--chip-bg) font-medium text-(--chip-actionText) cursor-pointer hover:bg-(--chip-bgHover) active:bg-(--chip-bgPressed)",
        },
    },
    defaultVariants: {
        variant: "readOnly",
    },
});

export interface ChipProps extends ComponentProps<"span"> {
    variant?: ChipVariant;
    asChild?: boolean;
    tooltip?: string;
    tooltipClassName?: string;
}

function Chip({ className, variant = "readOnly", asChild = false, tooltip, tooltipClassName, ...props }: Readonly<ChipProps>) {
    const Comp = asChild ? Slot : "span";

    const chip = <Comp data-slot="chip" data-variant={variant} className={cn(chipVariants({ variant }), className)} {...props} />;

    if (!tooltip) {
        return chip;
    }

    return (
        <Tooltip>
            <TooltipTrigger asChild>{chip}</TooltipTrigger>
            <TooltipContent className={tooltipClassName}>{tooltip}</TooltipContent>
        </Tooltip>
    );
}

export { Chip };
