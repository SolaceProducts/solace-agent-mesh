// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { RuleDraft } from "../eventRuleDraft";

import type { SystemUserOptions } from "./useSystemUserOptions";

const mocks = { choices: {} as SystemUserOptions };

const choicesWhen = (state: Partial<SystemUserOptions>): SystemUserOptions => ({ accounts: [], isError: false, isLoaded: false, isLoading: false, defaultAccountName: null, ...state });

describe("useEventRuleRunAs", () => {
    let useEventRuleRunAs: typeof import("./useEventRuleRunAs").useEventRuleRunAs;
    let draftFromRule: typeof import("../eventRuleDraft").draftFromRule;

    beforeEach(async () => {
        vi.resetModules();
        vi.doMock("@/hooks/useIsRunAsSelectorEnabled", () => ({ useIsRunAsSelectorEnabled: () => true }));
        vi.doMock("./useSystemUserOptions", () => ({ useSystemUserOptions: () => mocks.choices }));
        ({ useEventRuleRunAs } = await import("./useEventRuleRunAs"));
        ({ draftFromRule } = await import("../eventRuleDraft"));
    });

    const newRule = (): RuleDraft => draftFromRule(null, []);

    test.each([
        { when: "while the account list loads", choices: choicesWhen({ isLoading: true }), required: false },
        { when: "once the account list has loaded", choices: choicesWhen({ isLoaded: true }), required: true },
        { when: "once the account list has failed to load", choices: choicesWhen({ isError: true }), required: true },
    ])("a new rule needs a Run As choice $when: $required", ({ choices, required }) => {
        mocks.choices = choices;
        const { result } = renderHook(() => useEventRuleRunAs(true));

        expect(result.current.requiredFor(newRule())).toBe(required);
    });
});
