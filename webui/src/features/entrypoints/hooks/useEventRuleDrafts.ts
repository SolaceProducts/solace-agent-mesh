// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo, useState } from "react";

import type { EventRule } from "@/types/models";

import { cloneDraft, draftFromRule, draftProblem, isDraftValid, namesOfDrafts, type RuleDraft, savedRuleFor } from "../eventRuleDraft";

export type DraftPatch = Partial<Pick<RuleDraft, "values" | "eventSource" | "targetType" | "deferredAckEnabled">>;

export interface EventRuleDrafts {
    drafts: RuleDraft[];
    selected: RuleDraft | null;
    isDirty: boolean;
    invalidIds: string[];
    problems: Record<string, string>;
    hasNoRulesError: boolean;
    validateSignal: number;
    select: (id: string) => void;
    add: () => void;
    clone: (id: string) => void;
    remove: (id: string) => void;
    update: (id: string, patch: DraftPatch) => void;
    validate: () => boolean;
    toRules: () => EventRule[];
}

const initialDrafts = (initialRules: EventRule[], seedBlankRule: boolean): RuleDraft[] => {
    if (initialRules.length > 0) return initialRules.map(rule => draftFromRule(rule, []));
    return seedBlankRule ? [draftFromRule(null, [])] : [];
};

type RunAsRequiredFor = (draft: RuleDraft) => boolean;

const runAsNeverRequired: RunAsRequiredFor = () => false;

const problemsOf = (drafts: RuleDraft[], runAsRequiredFor: RunAsRequiredFor): Record<string, string> =>
    Object.fromEntries(
        drafts.flatMap(draft => {
            const problem = draftProblem(draft, drafts, runAsRequiredFor(draft));
            return problem ? [[draft.id, problem]] : [];
        })
    );

export const useEventRuleDrafts = (initialRules: EventRule[], { seedBlankRule = true, runAsRequiredFor = runAsNeverRequired }: { seedBlankRule?: boolean; runAsRequiredFor?: RunAsRequiredFor } = {}): EventRuleDrafts => {
    const [drafts, setDrafts] = useState<RuleDraft[]>(() => initialDrafts(initialRules, seedBlankRule));
    const [baseline] = useState(() => JSON.stringify(drafts.map(savedRuleFor)));
    const [selectedId, setSelectedId] = useState<string | null>(() => drafts[0]?.id ?? null);
    const [attempted, setAttempted] = useState(false);
    const [validateSignal, setValidateSignal] = useState(0);

    const problems = useMemo(() => (attempted ? problemsOf(drafts, runAsRequiredFor) : {}), [attempted, drafts, runAsRequiredFor]);
    const invalidIds = useMemo(() => Object.keys(problems), [problems]);
    const hasNoRulesError = attempted && drafts.length === 0;

    const select = useCallback((id: string) => setSelectedId(id), []);

    const add = useCallback(() => {
        const draft = draftFromRule(null, []);
        setDrafts(previous => [draft, ...previous]);
        setSelectedId(draft.id);
    }, []);

    const clone = useCallback(
        (id: string) => {
            const source = drafts.find(draft => draft.id === id);
            if (!source) return;
            const copy = cloneDraft(source, namesOfDrafts(drafts));
            setDrafts(previous => [copy, ...previous]);
            setSelectedId(copy.id);
        },
        [drafts]
    );

    const remove = useCallback(
        (id: string) => {
            const index = drafts.findIndex(draft => draft.id === id);
            const remaining = drafts.filter(draft => draft.id !== id);
            setDrafts(remaining);
            if (selectedId === id) setSelectedId((remaining[index] ?? remaining[index - 1])?.id ?? null);
        },
        [drafts, selectedId]
    );

    const update = useCallback((id: string, patch: DraftPatch) => setDrafts(previous => previous.map(draft => (draft.id === id ? { ...draft, ...patch } : draft))), []);

    const validate = useCallback((): boolean => {
        const firstInvalid = drafts.find(draft => !isDraftValid(draft, drafts, runAsRequiredFor(draft)));
        if (drafts.length > 0 && !firstInvalid) {
            setAttempted(false);
            setValidateSignal(0);
            return true;
        }
        setAttempted(true);
        if (firstInvalid) {
            setSelectedId(firstInvalid.id);
            setValidateSignal(previous => previous + 1);
        }
        return false;
    }, [drafts, runAsRequiredFor]);

    const toRules = useCallback(() => drafts.map(savedRuleFor), [drafts]);

    const selected = drafts.find(draft => draft.id === selectedId) ?? null;
    const isDirty = useMemo(() => JSON.stringify(drafts.map(savedRuleFor)) !== baseline, [drafts, baseline]);

    return { drafts, selected, isDirty, invalidIds, problems, hasNoRulesError, validateSignal, select, add, clone, remove, update, validate, toRules };
};
