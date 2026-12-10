// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { Bot, Inbox, Workflow } from "lucide-react";
import type { ReactNode } from "react";

import { useChatContext } from "@/providers/contexts";

import { Badge } from "@/ui/badge";

import type { EventRule } from "@/types";

import { findAgentOption, useAgentOptions } from "./hooks";

const NOT_PUBLISHED = "Not published";
const NO_TOPICS = "(no topics)";

const topicsOf = (rule: EventRule) =>
    (Array.isArray(rule.subscriptions) ? rule.subscriptions : [])
        .map(s => s?.topic || "")
        .filter(Boolean)
        .join(", ") || NO_TOPICS;

const responseOutOf = (rule: EventRule) => (rule.successOutput?.enabled ? rule.successOutput.topic : NOT_PUBLISHED);

const errorsOutOf = (rule: EventRule) => {
    const { successOutput, errorOutput } = rule;
    if (!errorOutput?.enabled) return null;
    if (successOutput?.enabled && successOutput.topic === errorOutput.topic) return null;
    return errorOutput.topic;
};

interface RuleRowProps {
    label: string;
    testId: string;
    value: string;
    children?: ReactNode;
}

const RuleRow = ({ label, testId, value, children }: RuleRowProps) => (
    <div data-testid={testId} className="flex items-center gap-4 text-sm">
        <div className="w-32 shrink-0 text-xs text-(--secondary-text-wMain)">{label}</div>
        <div className="min-w-0 truncate" title={value}>
            {value}
        </div>
        {children}
    </div>
);

interface EventRuleCardProps {
    rule: EventRule;
}

export const EventRuleCard = ({ rule }: EventRuleCardProps) => {
    const { agentNameDisplayNameMap } = useChatContext();
    const agentOptions = useAgentOptions();
    const agentDisplayName = rule.targetAgent ? (findAgentOption(agentOptions, rule.targetAgent)?.displayName ?? agentNameDisplayNameMap[rule.targetAgent] ?? rule.targetAgent) : "Unknown";
    const targetName = rule.targetWorkflowName || agentDisplayName;
    const TargetIcon = rule.targetWorkflowName ? Workflow : Bot;
    const targetKind = rule.targetWorkflowName ? "Workflow" : "Agent";
    const ruleName = rule.name || "(unnamed rule)";
    const errorsOut = errorsOutOf(rule);

    return (
        <div className="rounded-sm border">
            <div className="flex items-start gap-3 border-b px-4 py-3">
                <div className="min-w-0 flex-1 text-sm font-semibold">{ruleName}</div>
                <div data-testid="eventRuleTarget" className="flex max-w-2/5 min-w-0 items-center gap-1.5 text-sm text-(--secondary-text-wMain)" title={targetName}>
                    <TargetIcon role="img" aria-label={targetKind} className="size-4 shrink-0" />
                    <span className="truncate">{targetName}</span>
                </div>
            </div>
            <div className="flex flex-col gap-2 px-4 py-3">
                <RuleRow label="Event in" testId="eventRuleEventIn" value={rule.existingQueueName || topicsOf(rule)}>
                    {!!rule.existingQueueName && (
                        <Badge data-testid="existingQueueBadge" type="info">
                            <Inbox />
                            Existing queue
                        </Badge>
                    )}
                </RuleRow>
                <RuleRow label="Response out" testId="eventRuleResponseOut" value={responseOutOf(rule)} />
                {errorsOut !== null && <RuleRow label="Errors out" testId="eventRuleErrorsOut" value={errorsOut} />}
            </div>
        </div>
    );
};

export const EventRuleCardList = ({ rules }: Readonly<{ rules: EventRule[] }>) => {
    if (rules.length === 0) return <div className="bg-(--secondary-w10) py-2 text-center text-sm text-(--secondary-text-wMain)">No event rules configured</div>;
    return (
        <div className="flex flex-col gap-4">
            {rules.map((rule, index) => (
                <EventRuleCard key={`${rule.name}-${index}`} rule={rule} />
            ))}
        </div>
    );
};
