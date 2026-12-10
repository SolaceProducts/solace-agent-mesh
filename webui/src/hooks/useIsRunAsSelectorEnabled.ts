// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useBooleanFlagValue } from "@openfeature/react-sdk";

import { useConfigContext } from "@/providers/contexts";

import { useIsDesktop } from "@/hooks/useIsDesktop";

export function useIsRunAsSelectorEnabled(): boolean {
    const { configUseAuthorization } = useConfigContext();
    const rbacEnabled = useBooleanFlagValue("rbac", false);
    const serviceAccountsEnabled = useBooleanFlagValue("service_accounts", false);
    const isDesktop = useIsDesktop();
    return !isDesktop && configUseAuthorization && rbacEnabled && serviceAccountsEnabled;
}
