// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type ReactNode, useId, useMemo, useState } from "react";
import { Trash2, TriangleAlert, Undo2 } from "lucide-react";

import { useScopeCatalog } from "@/api/rbac";

import { MessageBanner } from "@/common/banners";
import { NewTabLink } from "@/common/NewTabLink";

import { DOC_LINKS } from "@/utils/docs";

import { Badge } from "@/ui/badge";
import { Button } from "@/ui/button";
import { SuggestInput } from "@/ui/suggest-input";
import { Table, TableBody, TableCell, TableRow } from "@/ui/table";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";
import { TruncatedText } from "@/ui/truncated-text";

import { useIsFeedbackManagementEnabled } from "@/hooks";
import type { ScopeCatalogEntry } from "@/types";

import { type ComponentOption, ensureInvokeForCards, isAccessTabScope } from "./bundles";
import { LoadErrorBanner } from "./LoadErrorBanner";
import { describeScope, equivalentScope, type ScopeContext, type ScopeDescription, scopeInputError, scopeSuggestions, UNKNOWN_SCOPE } from "./scopeDescriptions";

interface ScopesTabProps {
    value: string[];
    onChange: (scopes: string[]) => void;
    saved?: readonly string[];
    typed: readonly string[];
    onTypedChange: (typed: string[]) => void;
    disabled?: boolean;
    scopeEditing: boolean;
    agents: readonly ComponentOption[];
    workflows: readonly ComponentOption[];
}

type PendingChange = "added" | "removed";

const CAUTION = "Add and remove scopes with care. A role without a required scope may not work. To give access to agents and workflows, use the Access tab.";

const SCOPES_INTRO = "Scopes are permissions that define what users with this role can do.";

const SCOPES_EDIT_INTRO = "Add or remove scopes to control exactly what the role allows.";

const SCOPE_FORMAT_HELP = "Enter a built-in or custom scope in the format category:resource:verb, such as connector:*:read, then press Enter.";

const OTHER_GROUP_INTRO = "Scopes for other features, broad scopes that cover many scopes, and custom scopes.";

const ACCESS_GROUP_INTRO = "These scopes come from the agents and workflows selected on the Access tab. Removing a scope here also updates the Access tab.";

const CATALOG_UNAVAILABLE = "Scope descriptions couldn't be loaded, so scopes aren't explained or marked as sensitive, elevated, unknown, or turned off.";

const SENSITIVE_SCOPE = "Lets holders read every user's conversations, activity or spend.";

const ELEVATED_SCOPE = "Lets holders change configuration or settings that apply to every user, such as entrypoints, web UI settings and spend limits.";

const ALWAYS_GRANTED = "Granted while this agent or workflow has feedback or trace access. Remove that access first, or remove the agent or workflow on the Access tab.";

const sorted = (scopes: readonly string[]) => [...scopes].sort((a, b) => a.localeCompare(b));

export function ScopesTab({ value, onChange, saved, typed, onTypedChange, disabled, scopeEditing, agents, workflows }: Readonly<ScopesTabProps>) {
    const feedbackGrants = useIsFeedbackManagementEnabled();
    if (!scopeEditing) return <PlainScopeList value={value} disabled={disabled} />;

    const toBeAdded = saved ? value.filter(scope => !saved.includes(scope)) : [];
    const toBeRemoved = saved ? saved.filter(scope => !value.includes(scope)) : [];

    const withImplied = (scopes: string[]) => (feedbackGrants ? ensureInvokeForCards(scopes) : scopes);
    const implied = (scope: string) => feedbackGrants && ensureInvokeForCards(value.filter(s => s !== scope)).includes(scope);
    const add = (scope: string) => {
        const held = toBeRemoved.find(s => equivalentScope(s, scope)) ?? scope;
        onChange(withImplied([...value, held]));
        onTypedChange([held, ...typed.filter(s => s !== held)]);
    };
    const remove = (scope: string) => onChange(withImplied(value.filter(s => s !== scope)));

    const recent = typed.filter(scope => value.includes(scope));
    const rest = sorted([...value.filter(scope => !recent.includes(scope)), ...toBeRemoved]);
    const changeOf = (scope: string): PendingChange | undefined => {
        if (toBeAdded.includes(scope)) return "added";
        return toBeRemoved.includes(scope) ? "removed" : undefined;
    };
    const rows = [...recent, ...rest].map(scope => ({ scope, change: changeOf(scope), locked: implied(scope), leavesOnRemove: !saved?.includes(scope) }));
    const fromAccess = (scope: string) => isAccessTabScope(scope, feedbackGrants);
    const otherRows = rows.filter(row => !fromAccess(row.scope));
    const accessRows = rows.filter(row => fromAccess(row.scope));
    const ctx = { agents, workflows };
    const onRemove = disabled ? undefined : remove;
    const onUndo = (scope: string) => onChange(withImplied([...value, scope]));

    return (
        <div className="flex flex-col gap-3">
            {!disabled && <MessageBanner variant="warning" role="note" aria-live="off" message={CAUTION} />}
            <div className="mb-2 text-(--secondary-text-wMain)">
                {disabled ? SCOPES_INTRO : `${SCOPES_INTRO} ${SCOPES_EDIT_INTRO}`} <NewTabLink to={DOC_LINKS.rbacReferenceScopes} label="Learn more about available scopes" className="inline-flex h-auto p-0 align-baseline has-[>svg]:px-0" />
            </div>
            <ScopeCatalogWarning />
            <ScopeGroup heading={`Other Scopes (${otherRows.length})`} description={OTHER_GROUP_INTRO}>
                {!disabled && <AddScopeField held={value} onAdd={add} />}
                {otherRows.length === 0 ? <EmptyGroup text="No other scopes." /> : <ExplainedScopeTable rows={otherRows} onRemove={onRemove} onUndo={onUndo} ctx={ctx} />}
            </ScopeGroup>
            <ScopeGroup heading={`Agent and Workflow Access (${accessRows.length})`} description={disabled ? undefined : ACCESS_GROUP_INTRO}>
                {accessRows.length === 0 ? <EmptyGroup text="No agent or workflow access." /> : <ExplainedScopeTable rows={accessRows} onRemove={onRemove} onUndo={onUndo} ctx={ctx} />}
            </ScopeGroup>
        </div>
    );
}

function ScopeGroup({ heading, description, children }: Readonly<{ heading: string; description?: string; children: ReactNode }>) {
    const headingId = useId();
    return (
        <section aria-labelledby={headingId} className="mt-4 flex flex-col gap-2">
            <h3 id={headingId} className="text-sm font-semibold">
                {heading}
            </h3>
            {description && <p className="text-(--secondary-text-wMain)">{description}</p>}
            {children}
        </section>
    );
}

function EmptyGroup({ text }: Readonly<{ text: string }>) {
    return <div className="rounded-sm bg-(--secondary-w10) p-6 text-center text-(--secondary-text-wMain)">{text}</div>;
}

function ScopeCatalogWarning() {
    const catalog = useScopeCatalog();
    return catalog.isError ? <LoadErrorBanner message={CATALOG_UNAVAILABLE} onRetry={() => catalog.refetch()} /> : null;
}

function PlainScopeList({ value, disabled }: Readonly<{ value: readonly string[]; disabled?: boolean }>) {
    if (value.length === 0) return <EmptyScopes disabled={disabled} />;
    return (
        <div className="flex flex-col gap-3">
            <p className="mb-2">The complete set of scopes this role grants.</p>
            <ul className="flex flex-col gap-1">
                {sorted(value).map(scope => (
                    <li key={scope} className="rounded-sm bg-(--secondary-w10) px-3 py-1.5 font-mono text-xs">
                        {scope}
                    </li>
                ))}
            </ul>
        </div>
    );
}

function EmptyScopes({ disabled }: Readonly<{ disabled?: boolean }>) {
    return <div className="rounded-sm bg-(--secondary-w10) p-8 text-center text-(--secondary-text-wMain)">{disabled ? "No scopes granted." : "No scopes granted. Add agents or workflows in the Access tab to grant scopes with this role."}</div>;
}

function AddScopeField({ held, onAdd }: Readonly<{ held: readonly string[]; onAdd: (scope: string) => void }>) {
    const [text, setText] = useState("");
    const catalog = useScopeCatalog();
    const suggestions = useMemo(() => scopeSuggestions(text, catalog.data ?? [], held), [text, catalog.data, held]);
    return (
        <div className="mb-1">
            <SuggestInput
                value={text}
                onValueChange={setText}
                suggestions={suggestions}
                getSuggestionValue={entry => entry.scope}
                renderSuggestion={entry => <ScopeSuggestion entry={entry} />}
                onCommit={onAdd}
                validate={scope => scopeInputError(scope, held)}
                help={SCOPE_FORMAT_HELP}
                aria-label="Scope to add"
                listLabel="Matching scopes"
                optionClassName="flex h-13 flex-col justify-center"
            />
        </div>
    );
}

function ScopeSuggestion({ entry }: Readonly<{ entry: ScopeCatalogEntry }>) {
    return (
        <>
            <span className="flex h-6 min-w-0 items-center gap-2">
                <span className="truncate font-mono text-xs">{entry.scope}</span>
                {entry.sensitive && <Badge type="warning">Sensitive</Badge>}
                {entry.elevated && <Badge type="warning">Elevated</Badge>}
            </span>
            <span className="truncate text-sm text-(--secondary-text-wMain)">{entry.name}</span>
        </>
    );
}

interface ExplainedScopeTableProps {
    rows: readonly { scope: string; change?: PendingChange; locked: boolean; leavesOnRemove: boolean }[];
    onRemove?: (scope: string) => void;
    onUndo: (scope: string) => void;
    ctx: Omit<ScopeContext, "catalog">;
}

function ExplainedScopeTable({ rows, onRemove, onUndo, ctx }: Readonly<ExplainedScopeTableProps>) {
    const catalog = useScopeCatalog();
    const context: ScopeContext = { ...ctx, catalog: catalog.data };

    return (
        <div className="rounded-xs border">
            <Table className="table-fixed" containerClassName="overflow-x-visible">
                <TableBody>
                    {rows.map(({ scope, change, locked, leavesOnRemove }) => (
                        <ScopeRow
                            key={scope}
                            scope={scope}
                            info={describeScope(scope, context)}
                            change={change}
                            locked={locked}
                            leavesOnRemove={leavesOnRemove}
                            editable={Boolean(onRemove)}
                            onRemove={() => onRemove?.(scope)}
                            onUndo={() => onUndo(scope)}
                        />
                    ))}
                </TableBody>
            </Table>
        </div>
    );
}

interface ScopeRowProps {
    scope: string;
    info: ScopeDescription;
    change?: PendingChange;
    locked: boolean;
    leavesOnRemove: boolean;
    editable: boolean;
    onRemove: () => void;
    onUndo: () => void;
}

function focusNearestScopeAction(from: HTMLElement) {
    const actions = Array.from(from.closest("tbody")?.querySelectorAll<HTMLElement>("[data-scope-action]") ?? []);
    const index = actions.indexOf(from);
    const next = actions[index + 1] ?? actions[index - 1] ?? from.closest('[role="tabpanel"]')?.querySelector<HTMLElement>('[role="combobox"]');
    next?.focus();
}

function ScopeRow({ scope, info, change, locked, leavesOnRemove, editable, onRemove, onUndo }: Readonly<ScopeRowProps>) {
    const toBeRemoved = change === "removed";
    return (
        <TableRow className="h-15">
            <TableCell>
                <div className="flex min-w-0 items-center gap-3">
                    <div className="flex min-w-0 flex-1 flex-col">
                        <div className="flex h-6 min-w-0 items-center gap-2">
                            <TruncatedText text={scope} className={toBeRemoved ? "min-w-0 font-mono text-xs text-(--secondary-text-wMain) line-through" : "min-w-0 font-mono text-xs"} tooltipClassName="max-w-sm wrap-anywhere" />
                            {!toBeRemoved && info.sensitive && (
                                <Badge type="warning" tooltip={SENSITIVE_SCOPE} tooltipClassName="max-w-sm" tabIndex={0}>
                                    Sensitive
                                </Badge>
                            )}
                            {!toBeRemoved && info.elevated && (
                                <Badge type="warning" tooltip={ELEVATED_SCOPE} tooltipClassName="max-w-sm" tabIndex={0}>
                                    Elevated
                                </Badge>
                            )}
                            {!toBeRemoved && info.unknown && <UnknownBadge />}
                            {!toBeRemoved && info.warning && <WarningIcon warning={info.warning} />}
                        </div>
                        {info.description && <TruncatedText text={info.description} className="text-sm text-(--secondary-text-wMain)" tooltipClassName="max-w-sm" />}
                    </div>
                    {change === "added" && (
                        <Badge type="info" className="shrink-0">
                            To Be Added
                        </Badge>
                    )}
                    {toBeRemoved && (
                        <Badge type="warning" className="shrink-0">
                            To Be Removed
                        </Badge>
                    )}
                    {editable && locked && (
                        <Badge className="shrink-0" tooltip={ALWAYS_GRANTED} tooltipClassName="max-w-sm" tabIndex={0}>
                            Always Granted
                        </Badge>
                    )}
                </div>
            </TableCell>
            {editable && (
                <TableCell className="w-16 text-right">
                    {!locked && (
                        <Button
                            type="button"
                            variant="ghost"
                            size="icon"
                            tooltip={toBeRemoved ? "Undo" : "Remove"}
                            aria-label={toBeRemoved ? `Undo removing ${scope}` : `Remove ${scope}`}
                            data-scope-action
                            onClick={event => {
                                if (toBeRemoved) {
                                    onUndo();
                                    return;
                                }
                                if (leavesOnRemove) focusNearestScopeAction(event.currentTarget);
                                onRemove();
                            }}
                        >
                            {toBeRemoved ? <Undo2 /> : <Trash2 />}
                        </Button>
                    )}
                </TableCell>
            )}
        </TableRow>
    );
}

function UnknownBadge() {
    return (
        <Badge tooltip={UNKNOWN_SCOPE} tooltipClassName="max-w-sm" tabIndex={0}>
            Unknown
        </Badge>
    );
}

function WarningIcon({ warning }: Readonly<{ warning: string }>) {
    return (
        <Tooltip>
            <TooltipTrigger asChild>
                <Button type="button" variant="ghost" size="icon" aria-label={warning} className="size-6">
                    <TriangleAlert className="size-4 text-(--warning-wMain)" aria-hidden />
                </Button>
            </TooltipTrigger>
            <TooltipContent className="max-w-sm">{warning}</TooltipContent>
        </Tooltip>
    );
}
