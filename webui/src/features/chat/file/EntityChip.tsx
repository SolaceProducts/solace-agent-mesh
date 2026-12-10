// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { LucideIcon } from "lucide-react";
import { Link } from "react-router-dom";

import { Chip } from "@/ui/chip";

import { cn } from "@/utils";

const UNKNOWN = "Unknown";

interface EntityChipProps {
    icon: LucideIcon;
    kind: string;
    name?: string | null;
    to?: string | null;
    className?: string;
}

export function EntityChip({ icon: Icon, kind, name, to, className }: Readonly<EntityChipProps>) {
    const label = name || UNKNOWN;
    const chipClassName = cn("max-w-40 min-w-16 shrink-1000 sm:max-w-xs", className);
    const icon = <Icon aria-hidden className="size-4 shrink-0" />;

    if (!to) {
        return (
            <Chip tooltip={`${kind}: ${label}`} tooltipClassName="max-w-120" className={chipClassName}>
                {icon}
                <span className="sr-only">{kind}: </span>
                <span className="block truncate">{label}</span>
            </Chip>
        );
    }

    return (
        <Chip variant="action" asChild tooltip={`Go to ${kind}: ${label}`} tooltipClassName="max-w-120" className={chipClassName}>
            <Link to={to} aria-label={`Go to ${kind.toLowerCase()} ${label}`}>
                {icon}
                <span className="block truncate">{label}</span>
            </Link>
        </Chip>
    );
}
