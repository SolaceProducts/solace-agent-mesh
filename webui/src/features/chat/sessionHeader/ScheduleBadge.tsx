// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { CalendarDays } from "lucide-react";

import { EntityChip } from "../file/EntityChip";

import { scheduledTaskPath } from "./scheduledTaskPath";

interface ScheduleBadgeProps {
    text?: string | null;
    scheduledTaskId: string;
    interactive?: boolean;
    className?: string;
}

export function ScheduleBadge({ text, scheduledTaskId, interactive = false, className }: Readonly<ScheduleBadgeProps>) {
    return <EntityChip icon={CalendarDays} kind="Schedule" name={text} to={interactive ? scheduledTaskPath(scheduledTaskId) : null} className={className} />;
}
