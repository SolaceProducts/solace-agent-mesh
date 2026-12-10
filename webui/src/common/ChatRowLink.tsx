// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { HTMLAttributes, KeyboardEvent, MouseEvent, ReactNode, Ref } from "react";
import { Link } from "react-router-dom";

import { clickableNodeProps } from "@/utils/nodeInteraction";

import { cn } from "@/utils";

const PRIMARY_BUTTON = 0;

type ChatRowLinkProps = Omit<HTMLAttributes<HTMLElement>, "children"> & {
    to?: string;
    onActivate?: () => void;
    onFollow?: () => void;
    children: ReactNode;
    ref?: Ref<HTMLElement>;
};

function isPlainLeftClick(event: MouseEvent) {
    return event.button === PRIMARY_BUTTON && !event.metaKey && !event.altKey && !event.ctrlKey && !event.shiftKey;
}

function startedOutsideRow(event: MouseEvent<HTMLElement>) {
    return !event.currentTarget.contains(event.target as Node);
}

export function ChatRowLink({ to, onActivate, onFollow, className, children, onClick, onKeyDown, ref, ...rest }: Readonly<ChatRowLinkProps>) {
    if (to) {
        const handleLinkClick = (event: MouseEvent<HTMLAnchorElement>) => {
            onClick?.(event);
            if (startedOutsideRow(event)) {
                event.preventDefault();
                return;
            }
            if (!event.defaultPrevented && isPlainLeftClick(event)) onFollow?.();
        };
        return (
            <Link {...rest} ref={ref as Ref<HTMLAnchorElement>} to={to} onClick={handleLinkClick} onKeyDown={onKeyDown} className={cn("block", className)}>
                {children}
            </Link>
        );
    }

    const buttonProps = clickableNodeProps(() => onActivate?.());
    return (
        <div
            {...rest}
            {...buttonProps}
            ref={ref as Ref<HTMLDivElement>}
            onClick={(event: MouseEvent<HTMLDivElement>) => {
                onClick?.(event);
                buttonProps.onClick(event);
            }}
            onKeyDown={(event: KeyboardEvent<HTMLDivElement>) => {
                onKeyDown?.(event);
                buttonProps.onKeyDown(event);
            }}
            className={className}
        >
            {children}
        </div>
    );
}
