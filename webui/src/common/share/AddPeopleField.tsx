// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";

import { looksLikeEmail, UserMultiTypeahead } from "@/common/form/UserMultiTypeahead";

import { Button, Spinner } from "@/ui";

import { RoleSelect } from "./RoleSelect";
import type { ShareRoleOption } from "./types";

const ADD_PEOPLE_FIELD_ID = "share-add-people";
const ADD_PEOPLE_INPUT_ID = `user-multi-typeahead-${ADD_PEOPLE_FIELD_ID}-input`;
const ADD_PEOPLE_ERROR_ID = `${ADD_PEOPLE_FIELD_ID}-error`;
const NO_PEOPLE_ERROR = "Enter at least one email address.";

interface AddPeopleFieldProps {
    searchPeople: boolean;
    excludeEmails: string[];
    disabled?: boolean;
    autoFocus?: boolean;
    roles?: ShareRoleOption[];
    onAdd: (emails: string[], role?: string) => Promise<boolean>;
}

function draftError(draft: string, excluded: Set<string>): string {
    if (!looksLikeEmail(draft)) return `“${draft}” is not a valid email address.`;
    if (excluded.has(draft.toLowerCase())) return `${draft} already has access.`;
    return NO_PEOPLE_ERROR;
}

export function AddPeopleField({ searchPeople, excludeEmails, disabled = false, autoFocus = false, roles, onAdd }: Readonly<AddPeopleFieldProps>) {
    const [role, setRole] = useState(roles?.[0]?.value);
    const [pendingEmails, setPendingEmails] = useState<string[]>([]);
    const [isAdding, setIsAdding] = useState(false);
    const [draft, setDraft] = useState("");
    const [typeaheadKey, setTypeaheadKey] = useState(0);
    const [error, setError] = useState<string>();

    const excluded = new Set(excludeEmails.map(e => e.toLowerCase()));
    const isAddable = (email: string) => looksLikeEmail(email) && !excluded.has(email.toLowerCase());
    const withEmail = (emails: string[], email: string) => (isAddable(email) && !emails.some(e => e.toLowerCase() === email.toLowerCase()) ? [...emails, email] : emails);

    const changeDraft = (query: string) => {
        setDraft(query);
        setError(undefined);
    };
    const addPending = (email: string) => {
        setPendingEmails(prev => withEmail(prev, email.trim()));
        setError(undefined);
    };
    const removePending = (email: string) => setPendingEmails(prev => prev.filter(e => e !== email));

    const addPeople = async (emails: string[]) => {
        setIsAdding(true);
        try {
            const added = await onAdd(emails, role);
            setPendingEmails(added ? [] : emails);
            setDraft("");
            setTypeaheadKey(k => k + 1);
        } finally {
            setIsAdding(false);
        }
    };

    const submit = (picked?: string) => {
        if (disabled || isAdding) return;
        const typed = picked ?? draft.trim();
        if (typed !== "" && !isAddable(typed)) {
            setError(draftError(typed, excluded));
            return;
        }
        const emails = withEmail(pendingEmails, typed);
        if (emails.length === 0) {
            setError(NO_PEOPLE_ERROR);
            return;
        }
        void addPeople(emails);
    };

    return (
        <div className="flex flex-col gap-1">
            <label htmlFor={ADD_PEOPLE_INPUT_ID} className="text-sm font-medium text-(--secondary-text-wMain)">
                User Emails
            </label>
            <div className="flex items-start gap-2">
                <div className="min-w-0 flex-1">
                    <UserMultiTypeahead
                        key={typeaheadKey}
                        onQueryChange={changeDraft}
                        id={ADD_PEOPLE_FIELD_ID}
                        selectedEmails={pendingEmails}
                        onAdd={addPending}
                        onRemove={removePending}
                        onSubmit={submit}
                        searchPeople={searchPeople}
                        excludeEmails={[...excludeEmails, ...pendingEmails]}
                        autoFocus={autoFocus || typeaheadKey > 0}
                        placeholder=""
                        error={!!error}
                        describedBy={error ? ADD_PEOPLE_ERROR_ID : undefined}
                    />
                </div>
                {roles && role !== undefined && (
                    <div className="w-28 shrink-0">
                        <RoleSelect roles={roles} value={role} label="Role for people you add" disabled={disabled || isAdding} onChange={setRole} />
                    </div>
                )}
                <Button onClick={() => submit()} disabled={disabled || isAdding}>
                    {isAdding && <Spinner size="small" className="mr-1" />}
                    Add
                </Button>
            </div>
            {error && (
                <p id={ADD_PEOPLE_ERROR_ID} role="alert" className="text-xs text-(--error-wMain)">
                    {error}
                </p>
            )}
        </div>
    );
}
