// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useBooleanFlagValue } from "@openfeature/react-sdk";

export function useIsServiceAccountsEnabled(): boolean {
    return useBooleanFlagValue("service_accounts", false);
}
