// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { UsageKind, UsagePeriod, UsageSubjectRef } from "@/api/usage";

import { withoutPromptVariables } from "@/utils/activityMonitor";

import type { UsageRange } from "./usagePeriod";

export interface UsageAskAiSubject {
    kind: UsageKind;
    ref: UsageSubjectRef;
    name?: string;
}

const PERIOD_CLAUSE: Record<UsagePeriod, string> = {
    this_month: "this month",
    last_month: "last month",
    last_7_days: "in the last 7 days",
    last_30_days: "in the last 30 days",
    last_90_days: "in the last 90 days",
};

const KIND_NOUN: Record<UsageKind, string> = { agents: "agent", workflows: "workflow", users: "user", models: "model" };

export type UsageAskAiFocus = UsageKind | UsageAskAiSubject;

function periodClause(range: UsageRange): string {
    if (range.kind === "preset") return PERIOD_CLAUSE[range.preset];
    if (range.from === range.to) return `on ${range.from}`;
    return `from ${range.from} to ${range.to}`;
}

const ESCAPED_QUOTE = String.raw`\"`;

function quoted(name: string): string {
    return `"${withoutPromptVariables(name).replaceAll('"', ESCAPED_QUOTE)}"`;
}

function subjectClause({ kind, ref, name }: UsageAskAiSubject): string {
    const noun = KIND_NOUN[kind];
    if ("bookedName" in ref) return `the ${noun} ${quoted(ref.bookedName)}`;
    if (name) return `the ${noun} ${quoted(name)} (id ${ref.id})`;
    return `the ${noun} with id ${ref.id}`;
}

export function buildUsageAskAiPrefill(range: UsageRange, focus: UsageAskAiFocus): string {
    const period = periodClause(range);
    if (typeof focus === "string") return `Which ${focus} drove Agent Mesh's cost ${period}?`;
    return `What drove the cost of ${subjectClause(focus)} ${period}?`;
}
