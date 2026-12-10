// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo } from "react";

import { useIsRunAsSelectorEnabled } from "@/hooks/useIsRunAsSelectorEnabled";

import { type RuleDraft, runAsMustBeChosen } from "../eventRuleDraft";

import { type SystemUserOptions, useSystemUserOptions } from "./useSystemUserOptions";

export interface EventRuleRunAs {
    enabled: boolean;
    choices: SystemUserOptions;
    requiredFor: (draft: RuleDraft) => boolean;
}

export const useEventRuleRunAs = (hasEventRules: boolean, { readOnly = false }: { readOnly?: boolean } = {}): EventRuleRunAs => {
    const enabled = useIsRunAsSelectorEnabled() && hasEventRules;
    const choices = useSystemUserOptions({ enabled: enabled && !readOnly });
    const settled = choices.isLoaded || choices.isError;
    const requiredFor = useCallback((draft: RuleDraft) => enabled && settled && runAsMustBeChosen(draft), [enabled, settled]);
    return useMemo(() => ({ enabled, choices, requiredFor }), [enabled, choices, requiredFor]);
};
