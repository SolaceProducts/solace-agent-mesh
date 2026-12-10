// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo, useState } from "react";

import { ConfirmationDialog } from "@/common";

import { EntrypointStepHeading } from "./EntrypointStepHeading";
import { draftTitle, namesOfDrafts, queueOwnersOfDrafts } from "./eventRuleDraft";
import { EventRuleForm } from "./EventRuleForm";
import { EventRuleRail } from "./EventRuleRail";
import { useAgentOptions } from "./hooks";
import type { DraftPatch, EventRuleDrafts } from "./hooks/useEventRuleDrafts";
import type { EventRuleRunAs } from "./hooks/useEventRuleRunAs";

interface EventRulesStepProps {
    rules: EventRuleDrafts;
    readOnly?: boolean;
    runAs?: EventRuleRunAs;
}

export const EventRulesStep = ({ rules, readOnly = false, runAs }: EventRulesStepProps) => {
    const agents = useAgentOptions();
    const { drafts, selected, problems, validateSignal, select, add, clone, remove, update } = rules;
    const [pendingDeleteId, setPendingDeleteId] = useState<string | null>(null);

    const selectedId = selected?.id ?? null;
    const others = useMemo(() => drafts.filter(draft => draft.id !== selectedId), [drafts, selectedId]);
    const existingNames = useMemo(() => namesOfDrafts(others), [others]);
    const queueOwners = useMemo(() => queueOwnersOfDrafts(others), [others]);

    const handleChange = useCallback((patch: DraftPatch) => update(selectedId ?? "", patch), [update, selectedId]);

    const pendingDelete = drafts.find(draft => draft.id === pendingDeleteId) ?? null;

    const confirmDelete = () => {
        if (pendingDelete) remove(pendingDelete.id);
        setPendingDeleteId(null);
    };

    return (
        <div className="flex min-h-0 flex-1 flex-col gap-4" data-testid="eventRulesStep">
            <EntrypointStepHeading step="rules" description="Event rules define how agents process incoming events and where they publish responses." />
            <div className="-mx-4 -mb-4 flex min-h-120 flex-1 items-stretch overflow-hidden border-t sm:-mx-8 sm:-mb-8">
                <EventRuleRail drafts={drafts} selectedId={selectedId} problems={problems} readOnly={readOnly} onSelect={select} onAdd={add} onClone={clone} onRequestDelete={setPendingDeleteId} />
                <main className="min-w-0 flex-1 overflow-y-auto p-5 pl-8 xl:p-6 xl:pl-8">
                    <div className="w-full max-w-5xl">
                        {selected && (
                            <EventRuleForm key={selected.id} draft={selected} agents={agents} existingNames={existingNames} queueOwners={queueOwners} readOnly={readOnly} validateSignal={validateSignal} runAs={runAs} onChange={handleChange} />
                        )}
                    </div>
                </main>
            </div>
            <ConfirmationDialog
                open={pendingDelete !== null}
                title="Delete Event Rule"
                content={pendingDelete ? `Are you sure you want to delete the rule "${draftTitle(pendingDelete)}"?` : ""}
                onConfirm={confirmDelete}
                onCancel={() => setPendingDeleteId(null)}
                onOpenChange={open => !open && setPendingDeleteId(null)}
            />
        </div>
    );
};
