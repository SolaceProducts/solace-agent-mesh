// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import { useExperimentRunAsAccounts } from "@/api/rbac";

import { useIsRunAsSelectorEnabled } from "@/hooks/useIsRunAsSelectorEnabled";

import { type RunAsChoice, toRunAsChoices } from "@/common";
import type { RunAsAccount } from "@/types";

import { EVAL_DEFAULT_RUN_AS } from "../constants";

export interface ExperimentRunAs {
    enabled: boolean;
    accounts: RunAsChoice[];
    isLoaded: boolean;
    isLoading: boolean;
    isError: boolean;
    defaultSub: string | null;
}

export const EVAL_RUN_AS_NOT_SET_LABEL = `${EVAL_DEFAULT_RUN_AS} (not set)`;

const EMPTY: RunAsAccount[] = [];

const storedSub = (account: RunAsAccount): string => account.sub;

export function preferredRunAs(accounts: readonly RunAsChoice[], defaultSub: string | null, preferred: string | null): string {
    if (preferred && accounts.some(account => account.value === preferred)) return preferred;
    return defaultSub ?? "";
}

export function useExperimentRunAs({ readOnly = false }: { readOnly?: boolean } = {}): ExperimentRunAs {
    const enabled = useIsRunAsSelectorEnabled();
    const { data, isError, isSuccess, isLoading: fetching, isFetched } = useExperimentRunAsAccounts({ enabled: enabled && !readOnly });
    const isLoading = fetching && !isFetched;
    const accounts = data ?? EMPTY;

    const choices = useMemo(() => toRunAsChoices(accounts, storedSub), [accounts]);
    const defaultSub = useMemo(() => accounts.find(account => account.isDefault)?.sub ?? null, [accounts]);

    return useMemo(() => ({ enabled, accounts: choices, isLoaded: isSuccess, isLoading, isError, defaultSub }), [enabled, choices, isSuccess, isLoading, isError, defaultSub]);
}
