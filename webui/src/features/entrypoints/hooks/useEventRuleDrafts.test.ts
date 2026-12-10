// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, renderHook } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import type { EventRule } from "@/types/models";

import { queueEventRule } from "@/testing/data";

import { useEventRuleDrafts } from "./useEventRuleDrafts";

const orders = queueEventRule("orders", "ops/orders");
const refunds = queueEventRule("refunds", "ops/refunds");

describe("useEventRuleDrafts starting state", () => {
    test("with no rules it offers one blank rule, selected, that is not yet valid", () => {
        const { result } = renderHook(() => useEventRuleDrafts([]));

        expect(result.current.drafts).toHaveLength(1);
        expect(result.current.selected?.id).toBe(result.current.drafts[0].id);
        expect(result.current.isDirty).toBe(false);
        expect(result.current.validate).toBeDefined();
    });

    test("with rules it lists them in order and selects the first", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));

        expect(result.current.drafts.map(draft => draft.values.name)).toEqual(["orders", "refunds"]);
        expect(result.current.selected?.values.name).toBe("orders");
        expect(result.current.toRules()).toEqual([orders, refunds]);
    });
});

describe("useEventRuleDrafts rules written in YAML", () => {
    const writtenInYaml = { name: "quick_build", promptTemplate: "{payload}", subscriptions: [{ topic: "acme/email/>" }], targetAgent: "EmailTriageAgent", messageFormat: "xml" } as unknown as EventRule;

    test("come back exactly as stored while nothing is edited, and are not counted as a change", () => {
        const { result } = renderHook(() => useEventRuleDrafts([writtenInYaml, orders]));

        act(() => {
            result.current.validate();
        });

        expect(JSON.stringify(result.current.toRules())).toBe(JSON.stringify([writtenInYaml, orders]));
        expect(result.current.isDirty).toBe(false);
    });

    test("an edit changes only the rule that was edited", () => {
        const { result } = renderHook(() => useEventRuleDrafts([writtenInYaml, orders]));
        const [first] = result.current.drafts;

        act(() => result.current.update(first.id, { values: { ...first.values, name: "renamed" } }));

        const [editedRule, untouchedRule] = result.current.toRules();
        expect(editedRule).toMatchObject({ name: "renamed", messageFormat: "xml", successOutput: { enabled: false } });
        expect(JSON.stringify(untouchedRule)).toBe(JSON.stringify(orders));
        expect(result.current.isDirty).toBe(true);
    });
});

describe("useEventRuleDrafts editing the list", () => {
    test("add puts a new rule first and selects it", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders]));

        act(() => result.current.add());

        expect(result.current.drafts).toHaveLength(2);
        expect(result.current.drafts[1].values.name).toBe("orders");
        expect(result.current.selected?.id).toBe(result.current.drafts[0].id);
        expect(result.current.selected?.values.name).toBe("");
    });

    test("clone puts a copy with a unique name first, selects it and clears its queue", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));

        act(() => result.current.clone(result.current.drafts[0].id));

        expect(result.current.drafts.map(draft => draft.values.name)).toEqual(["orders_copy", "orders", "refunds"]);
        expect(result.current.selected?.values.name).toBe("orders_copy");
        expect(result.current.selected?.values.existingQueueName).toBe("");
    });

    test("removing the selected rule selects its neighbour", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));
        const [first, second] = result.current.drafts;

        act(() => result.current.remove(first.id));

        expect(result.current.drafts.map(draft => draft.id)).toEqual([second.id]);
        expect(result.current.selected?.id).toBe(second.id);
    });

    test("removing a rule that is not selected keeps the selection", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));
        const [first, second] = result.current.drafts;

        act(() => result.current.remove(second.id));

        expect(result.current.selected?.id).toBe(first.id);
    });

    test("select changes the selected rule", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));

        act(() => result.current.select(result.current.drafts[1].id));

        expect(result.current.selected?.values.name).toBe("refunds");
    });

    test("an edit becomes dirty and returning the value makes it clean again", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders]));
        const { id, values } = result.current.drafts[0];

        act(() => result.current.update(id, { values: { ...values, name: "orders_v2" } }));
        expect(result.current.isDirty).toBe(true);
        expect(result.current.toRules()[0].name).toBe("orders_v2");

        act(() => result.current.update(id, { values }));
        expect(result.current.isDirty).toBe(false);
    });
});

describe("useEventRuleDrafts validation", () => {
    test("all rules valid: validate passes and marks nothing", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));
        let passed = false;

        act(() => {
            passed = result.current.validate();
        });

        expect(passed).toBe(true);
        expect(result.current.invalidIds).toEqual([]);
        expect(result.current.validateSignal).toBe(0);
    });

    test("an invalid rule blocks, is selected, is marked and asks its form to show the errors", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, refunds]));
        const [first, second] = result.current.drafts;
        act(() => result.current.update(second.id, { values: { ...second.values, existingQueueName: "" } }));
        let passed = true;

        act(() => {
            passed = result.current.validate();
        });

        expect(passed).toBe(false);
        expect(result.current.selected?.id).toBe(second.id);
        expect(result.current.invalidIds).toEqual([second.id]);
        expect(result.current.problems).toEqual({ [second.id]: "Please correct: Existing Queue Name." });
        expect(result.current.validateSignal).toBe(1);
        expect(first.id).not.toBe(second.id);
    });

    test("the marks follow the edits and go away once the rule is fixed", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders]));
        const { id, values } = result.current.drafts[0];
        act(() => result.current.update(id, { values: { ...values, existingQueueName: "" } }));
        act(() => {
            result.current.validate();
        });
        expect(result.current.invalidIds).toEqual([id]);

        act(() => result.current.update(id, { values }));

        expect(result.current.invalidIds).toEqual([]);
        expect(result.current.problems).toEqual({});
    });

    test("two rules on the same queue are both refused until one changes", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders, { ...refunds, existingQueueName: "ops/orders" }]));
        let passed = true;

        act(() => {
            passed = result.current.validate();
        });

        expect(passed).toBe(false);
        expect(result.current.invalidIds).toHaveLength(2);
    });

    test("a blank new rule is invalid", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders]));
        act(() => result.current.add());
        let passed = true;

        act(() => {
            passed = result.current.validate();
        });

        expect(passed).toBe(false);
        expect(result.current.selected?.values.name).toBe("");
    });
});

describe("useEventRuleDrafts validation signal", () => {
    test("a passing check clears the signal, so a form opened later does not start with errors", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders]));
        act(() => result.current.add());
        act(() => {
            result.current.validate();
        });
        expect(result.current.validateSignal).toBe(1);

        act(() => result.current.remove(result.current.drafts[0].id));
        let passed = false;
        act(() => {
            passed = result.current.validate();
        });

        expect(passed).toBe(true);
        expect(result.current.validateSignal).toBe(0);
    });
});

describe("useEventRuleDrafts without a blank starting rule", () => {
    test("a read-only list with no rules stays empty", () => {
        const { result } = renderHook(() => useEventRuleDrafts([], { seedBlankRule: false }));

        expect(result.current.drafts).toEqual([]);
        expect(result.current.selected).toBeNull();
    });
});

describe("useEventRuleDrafts Run As", () => {
    test("a rule that still needs a Run As choice blocks saving and is named as the problem", () => {
        const { result } = renderHook(() => useEventRuleDrafts([orders], { runAsRequiredFor: () => true }));

        let valid = true;
        act(() => {
            valid = result.current.validate();
        });

        expect(valid).toBe(false);
        expect(Object.values(result.current.problems)[0]).toContain("Run As Service Account");
    });

    test("the same rule saves once it names an account", () => {
        const { result } = renderHook(() => useEventRuleDrafts([{ ...orders, runAs: "helpdesk" } as EventRule], { runAsRequiredFor: () => true }));

        let valid = false;
        act(() => {
            valid = result.current.validate();
        });

        expect(valid).toBe(true);
    });
});
