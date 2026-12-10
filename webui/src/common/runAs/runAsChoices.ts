// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { isBlankValue } from "@/utils/isBlankValue";

export interface RunAsChoice {
    readonly value: string;
    readonly displayName?: string;
}

interface ListedRunAsAccount {
    readonly isDefault: boolean;
    readonly displayName?: string;
}

export function toRunAsChoices<Account extends ListedRunAsAccount>(accounts: readonly Account[], storedAs: (account: Account) => string): RunAsChoice[] {
    return [...accounts]
        .sort((a, b) => {
            if (a.isDefault !== b.isDefault) return a.isDefault ? -1 : 1;
            return storedAs(a).localeCompare(storedAs(b));
        })
        .map(account => ({ value: storedAs(account), displayName: account.displayName }));
}

export function withStoredAccount(accounts: readonly RunAsChoice[], stored: string): readonly RunAsChoice[] {
    if (isBlankValue(stored) || accounts.some(account => account.value === stored)) return accounts;
    return [...accounts, { value: stored }];
}

export function hasNoRunAsChoice(accounts: readonly RunAsChoice[], stored: string, isLoaded: boolean): boolean {
    return isLoaded && accounts.length === 0 && isBlankValue(stored);
}
