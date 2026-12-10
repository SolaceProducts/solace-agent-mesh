// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { hasStrictScope, isValidScope, matchScope, partialGlob } from "@/utils/scopeMatcher";
import { anyInstanceScope, isSuperAdmin, LEGACY_COLLECTION_SEGMENT, SCOPES } from "@/utils/scopes";

import type { ScopeCatalogEntry } from "@/types";

const ACCESS_CATEGORIES: ReadonlySet<string> = new Set(["agent", "workflow"]);

const STRICT_SCOPES: readonly string[] = [SCOPES.activity.readAny, SCOPES.usage.readAll, SCOPES.agent.readFeedback, SCOPES.agent.readTrace, SCOPES.workflow.readFeedback];

const segmentsOf = (scope: string) => scope.split(":");

const SUPERADMIN = "*:*:*";

function canonical(scope: string): string {
    if (isSuperAdmin([scope])) return SUPERADMIN;
    const [category, resource, verb, ...rest] = segmentsOf(scope);
    if (rest.length > 0 || verb === undefined || resource !== LEGACY_COLLECTION_SEGMENT) return scope;
    return anyInstanceScope(category, verb);
}

export function equivalentScope(a: string, b: string): boolean {
    return canonical(a) === canonical(b);
}

const isStrict = (scope: string) => STRICT_SCOPES.some(s => equivalentScope(s, scope));

function grants(granted: string, required: string): boolean {
    return isStrict(required) ? hasStrictScope([granted], required) : matchScope(granted, required);
}

function partialResourceGrants(granted: string, entry: string): boolean {
    if (isStrict(entry)) return false;
    const [category, , ...rest] = segmentsOf(granted);
    const entryResource = segmentsOf(entry)[1];
    const anyInstance = entryResource === "*" || entryResource === LEGACY_COLLECTION_SEGMENT;
    return matchScope(anyInstance ? [category, "*", ...rest].join(":") : granted, entry);
}

function isHeld(scopes: readonly string[], scope: string): boolean {
    return scopes.some(s => equivalentScope(s, scope));
}

const LEGACY_RESOURCE = new RegExp(`:${LEGACY_COLLECTION_SEGMENT}(?=:|$)`, "g");

const suggestionKey = (scope: string) => scope.toLowerCase().replace(LEGACY_RESOURCE, ":*");

export function scopeSuggestions(query: string, catalog: readonly ScopeCatalogEntry[], held: readonly string[]): ScopeCatalogEntry[] {
    const typed = suggestionKey(query.trim());
    const matches = catalog.filter(e => !featureOff(e) && !isHeld(held, e.scope) && suggestionKey(e.scope).includes(typed));
    const startsWithTyped = (e: ScopeCatalogEntry) => suggestionKey(e.scope).startsWith(typed);
    return [...matches].sort((a, b) => Number(startsWithTyped(b)) - Number(startsWithTyped(a)) || a.scope.localeCompare(b.scope));
}

function plural(n: number, one: string, many: string) {
    return `${n} ${n === 1 ? one : many}`;
}

export interface ScopeDescription {
    name?: string;
    description: string;
    sensitive: boolean;
    elevated: boolean;
    warning?: string;
    unknown?: boolean;
}

export interface ScopeContext {
    catalog?: readonly ScopeCatalogEntry[];
    agents: readonly { id: string; name: string }[];
    workflows: readonly { id: string; name: string }[];
}

export const UNKNOWN_SCOPE = "This scope is not a built-in Solace Agent Mesh scope. If it is a custom scope, no change is needed. Otherwise, check its spelling and format.";
const FEATURE_OFF = "This scope belongs to a feature that is turned off, so it grants nothing until the feature is turned on.";

const INSTANCE_VERB_PHRASES: Record<string, (component: string) => string> = {
    invoke: component => `Invoke the ${component}`,
    read_feedback: component => `View feedback on the ${component}`,
    read_trace: component => `View traces of the ${component}`,
};

const UNTAGGED = { sensitive: false, elevated: false } as const;

const tagsOf = (entries: readonly ScopeCatalogEntry[]) => ({ sensitive: entries.some(e => e.sensitive), elevated: entries.some(e => e.elevated) });

const LIST_FORMAT = new Intl.ListFormat("en", { type: "conjunction" });

function listed(names: readonly string[]): string {
    return LIST_FORMAT.format(names);
}

function describeComponentScope(category: string, resource: string, verb: string, ctx: ScopeContext): ScopeDescription {
    const options = category === "agent" ? ctx.agents : ctx.workflows;
    const component = `${category} ${options.find(o => o.id === resource)?.name ?? resource}`;
    if (verb.includes("*")) return describeComponentAccess(category, component, verb, ctx);
    const entry = ctx.catalog?.find(e => equivalentScope(e.scope, anyInstanceScope(category, verb)));
    if (ctx.catalog && !entry) return { description: "", ...UNTAGGED, unknown: true };
    const phrase = INSTANCE_VERB_PHRASES[verb];
    const name = phrase ? phrase(component) : `${entry?.name ?? verb}: ${component}`;
    return { name, description: name, ...tagsOf(entry ? [entry] : []), warning: entry && featureOff(entry) ? FEATURE_OFF : undefined };
}

function describeComponentAccess(category: string, component: string, verb: string, ctx: ScopeContext): ScopeDescription {
    if (!ctx.catalog) return { description: "", ...UNTAGGED };
    const covered = ctx.catalog.filter(e => !featureOff(e) && segmentsOf(e.scope)[0] === category && segmentsOf(e.scope)[1] === "*" && matchScope(anyInstanceScope(category, verb), e.scope));
    if (covered.length === 0) return { description: "", ...UNTAGGED, unknown: true };
    const actions = covered.map(e => INSTANCE_VERB_PHRASES[segmentsOf(e.scope)[2]]?.(component) ?? `${e.name}: ${component}`);
    const name = verb === "*" ? `All access to the ${component}` : `Grants ${plural(covered.length, "scope", "scopes")}`;
    return { name, description: `Grants: ${listed(actions)}.`, ...tagsOf(covered) };
}

const featureOff = (entry: ScopeCatalogEntry) => entry.featureEnabled === false;

function describeBroadGrant(covered: readonly ScopeCatalogEntry[]): ScopeDescription {
    const sensitive = covered.filter(e => e.sensitive);
    const elevated = covered.filter(e => e.elevated);
    const sentences = [`Grants ${plural(covered.length, "scope", "scopes")}: ${listed(covered.map(e => e.name))}.`];
    if (sensitive.length > 0) sentences.push(`Includes sensitive scopes: ${listed(sensitive.map(e => e.name))}.`);
    if (elevated.length > 0) sentences.push(`Includes elevated scopes: ${listed(elevated.map(e => e.name))}.`);
    return { name: `Grants ${plural(covered.length, "scope", "scopes")}`, description: sentences.join(" "), ...tagsOf(covered) };
}

const SUPERADMIN_DESCRIPTION = "Grants super administrator access: every scope, including all sensitive and elevated scopes.";

export function describeScope(scope: string, ctx: ScopeContext): ScopeDescription {
    if (isSuperAdmin([scope])) return { description: SUPERADMIN_DESCRIPTION, sensitive: true, elevated: true };
    const [category, resource, verb, ...rest] = segmentsOf(scope);
    const isInstance = verb !== undefined && rest.length === 0 && resource !== "*" && resource !== LEGACY_COLLECTION_SEGMENT && !resource.includes("*");
    if (isInstance && ACCESS_CATEGORIES.has(category)) return describeComponentScope(category, resource, verb, ctx);
    if (!ctx.catalog) return { description: "", ...UNTAGGED };

    const entry = ctx.catalog.find(e => equivalentScope(e.scope, scope));
    if (entry) return { name: entry.name, description: entry.description || entry.name, ...tagsOf([entry]), warning: featureOff(entry) ? FEATURE_OFF : undefined };

    const covers = resource !== undefined && partialGlob(resource) ? partialResourceGrants : grants;
    const matched = ctx.catalog.filter(e => covers(scope, e.scope));
    const covered = matched.filter(e => !featureOff(e));
    if (covered.length > 0) return describeBroadGrant(covered);
    if (matched.length > 0) return { description: "", ...UNTAGGED, warning: FEATURE_OFF };

    if (category === "tool") {
        const name = toolScopeName(scope, resource, verb, isInstance);
        return { name, description: name, ...UNTAGGED };
    }
    return { description: "", ...UNTAGGED, unknown: true };
}

function toolScopeName(scope: string, resource: string, verb: string | undefined, isInstance: boolean): string {
    if (isInstance) return "Run the tools that require this scope";
    const anyTool = resource === "*" || resource === LEGACY_COLLECTION_SEGMENT;
    if (!anyTool || verb === undefined || (verb !== "*" && verb.includes("*"))) return `Run the tools whose scope matches ${scope}`;
    if (verb === "*") return "Run every tool that requires a tool scope, and read the tool catalog.";
    if (verb === "read") return "Read the tool catalog";
    return `Run every tool whose scope uses ${verb}`;
}

export function scopeInputError(scope: string, held: readonly string[]): string | undefined {
    if (scope !== "*" && (!isValidScope(scope) || segmentsOf(scope).length !== 3)) return "Invalid format. Enter a scope using the format: category:resource:verb";
    if (isHeld(held, scope)) return "This role already has this scope.";
    return undefined;
}
