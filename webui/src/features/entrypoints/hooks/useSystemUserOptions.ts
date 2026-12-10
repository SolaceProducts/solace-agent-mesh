// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useRunAsAccounts } from "@/api/rbac";

import { type RunAsChoice, toRunAsChoices } from "@/common";
import type { RunAsAccount } from "@/types";

export interface SystemUserOptions {
    accounts: RunAsChoice[];
    isError: boolean;
    isLoaded: boolean;
    isLoading: boolean;
    defaultAccountName: string | null;
}

const EMPTY: RunAsAccount[] = [];

const storedName = (account: RunAsAccount): string => account.name;

export const useSystemUserOptions = ({ enabled = true }: { enabled?: boolean } = {}): SystemUserOptions => {
    const { data, isError, isSuccess, isLoading, isFetched } = useRunAsAccounts({ enabled });
    const listed = data ?? EMPTY;

    const accounts = useMemo(() => toRunAsChoices(listed, storedName), [listed]);

    const defaultAccountName = useMemo(() => listed.find(account => account.isDefault)?.name ?? null, [listed]);

    return { accounts, isError, isLoaded: isSuccess, isLoading: isLoading && !isFetched, defaultAccountName };
};
