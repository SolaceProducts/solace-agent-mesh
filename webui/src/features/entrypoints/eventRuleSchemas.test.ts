// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { createEventRuleSchema, eventRuleBlockedMessage, eventRuleCorrectionMessage, eventRuleErrorLabels, eventRuleProblems } from "./eventRuleSchemas";

function baseRule(overrides: Record<string, unknown> = {}) {
    return {
        name: "rule1",
        subscriptions: [{ topic: "acme/orders/v1/created" }],
        messageFormat: "json",
        targetAgent: "",
        promptTemplate: "",
        targetWorkflowName: undefined,
        successOutput: { enabled: false, topic: "" },
        errorOutput: { enabled: false, topic: "" },
        ...overrides,
    };
}

function issuePaths(rule: Record<string, unknown>, targetType: "agent" | "workflow") {
    const result = createEventRuleSchema([], false, targetType).safeParse(rule);
    if (result.success) return [];
    return result.error.issues.map(issue => issue.path.join("."));
}

describe("createEventRuleSchema promptTemplate requirement", () => {
    test("workflow target does not require promptTemplate (runtime never consumes it)", () => {
        const rule = baseRule({ targetWorkflowName: "AbnormalDetectionWorkflow" });
        expect(issuePaths(rule, "workflow")).toEqual([]);
    });

    test("workflow target with promptTemplate still passes", () => {
        const rule = baseRule({ targetWorkflowName: "AbnormalDetectionWorkflow", promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "workflow")).toEqual([]);
    });

    test("agent target without promptTemplate is rejected", () => {
        const rule = baseRule({ targetAgent: "OrderAgent" });
        expect(issuePaths(rule, "agent")).toContain("promptTemplate");
    });

    test("agent target with promptTemplate passes", () => {
        const rule = baseRule({ targetAgent: "OrderAgent", promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "agent")).toEqual([]);
    });
});

describe("createEventRuleSchema existing queue source", () => {
    const queueRule = (existingQueueName: string) => baseRule({ targetAgent: "OrderAgent", promptTemplate: "Process this event {payload}", subscriptions: [], existingQueueName });

    function queueIssues(rule: Record<string, unknown>, queueOwners: Record<string, string> = {}) {
        const result = createEventRuleSchema([], false, "agent", "queue", queueOwners).safeParse(rule);
        if (result.success) return [];
        return result.error.issues.map(issue => `${issue.path.join(".")}: ${issue.message}`);
    }

    test("needs no topics", () => {
        expect(queueIssues(queueRule("ops/payments-ingest"))).toEqual([]);
    });

    test("requires a queue name", () => {
        expect(queueIssues(queueRule("   "))).toEqual(["existingQueueName: Existing Queue Name is required"]);
    });

    test("rejects a queue that Agent Mesh creates for a rule", () => {
        expect(queueIssues(queueRule("ns/q/eventmesh/gw/rule1"))).toEqual(["existingQueueName: This name is reserved for queues that Agent Mesh creates for event rules. Enter the name of a queue that already exists on your event broker."]);
    });

    test("rejects a queue another rule in the entrypoint uses, after trimming", () => {
        expect(queueIssues(queueRule(" ops/payments-ingest "), { "ops/payments-ingest": "refund_events" })).toEqual([expect.stringMatching(/^existingQueueName: Rule refund_events already uses this queue/)]);
    });

    test("ignores the queue name when the rule uses topics", () => {
        const rule = baseRule({ targetAgent: "OrderAgent", promptTemplate: "Process this event {payload}", existingQueueName: "ns/q/eventmesh/gw/rule1" });
        expect(issuePaths(rule, "agent")).toEqual([]);
    });
});

describe("createEventRuleSchema rule names", () => {
    const nameIssues = (name: string) => {
        const result = createEventRuleSchema([], false, "agent").safeParse(baseRule({ name, targetAgent: "OrderAgent", promptTemplate: "Process this event {payload}" }));
        if (result.success) return [];
        return result.error.issues.filter(issue => issue.path[0] === "name").map(issue => issue.message);
    };

    test.each(["process_orders", "process-orders", "2fast", "-x", "Rule_1-b"])("accepts %s, which the API accepts", name => {
        expect(nameIssues(name)).toEqual([]);
    });

    test.each(["has space", "dotted.name", "slash/name", "dollar$"])("rejects %s and lists what the API allows", name => {
        expect(nameIssues(name)).toEqual(["Can contain only letters, numbers, underscores, and hyphens"]);
    });
});

describe("createEventRuleSchema target selection", () => {
    test("workflow target without a workflow name is rejected", () => {
        const rule = baseRule({ promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "workflow")).toContain("targetWorkflowName");
    });

    test("agent target without an agent is rejected", () => {
        const rule = baseRule({ promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "agent")).toContain("targetAgent");
    });

    test("workflow target does not require an agent", () => {
        const rule = baseRule({ targetAgent: "", targetWorkflowName: "AbnormalDetectionWorkflow", promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "workflow")).not.toContain("targetAgent");
    });

    test("agent target does not require a workflow name", () => {
        const rule = baseRule({ targetAgent: "OrderAgent", targetWorkflowName: "", promptTemplate: "Process this event {payload}" });
        expect(issuePaths(rule, "agent")).not.toContain("targetWorkflowName");
    });

    test("whitespace-only promptTemplate does not satisfy the agent requirement", () => {
        const rule = baseRule({ targetAgent: "OrderAgent", promptTemplate: "   " });
        expect(issuePaths(rule, "agent")).toContain("promptTemplate");
    });
});

describe("eventRuleErrorLabels", () => {
    test("maps known error fields to human-facing labels", () => {
        expect(eventRuleErrorLabels(["promptTemplate", "targetWorkflowName"])).toEqual(["Additional Instructions", "Workflow Name"]);
    });

    test("falls back to the raw field name for unknown fields", () => {
        expect(eventRuleErrorLabels(["somethingNew"])).toEqual(["somethingNew"]);
    });

    test("deduplicates labels that map from multiple fields", () => {
        expect(eventRuleErrorLabels(["successOutput", "successOutput"])).toEqual(["Success Response"]);
    });

    test("returns an empty array for no errors", () => {
        expect(eventRuleErrorLabels([])).toEqual([]);
    });
});

describe("eventRuleBlockedMessage", () => {
    test("names the offending fields so a blocked Next is explained", () => {
        expect(eventRuleBlockedMessage(["promptTemplate"])).toBe("Cannot continue. Please correct: Additional Instructions.");
    });

    test("joins multiple fields", () => {
        expect(eventRuleBlockedMessage(["name", "subscriptions"])).toBe("Cannot continue. Please correct: Name, Topics.");
    });

    test("names the existing queue field the way the form labels it", () => {
        expect(eventRuleBlockedMessage(["existingQueueName"])).toBe("Cannot continue. Please correct: Existing Queue Name.");
    });

    test("falls back to a generic message when no fields are named", () => {
        expect(eventRuleBlockedMessage([])).toBe("Cannot continue. Please correct the highlighted fields.");
    });
});

describe("eventRuleCorrectionMessage", () => {
    test("names each field once as the form labels it", () => {
        expect(eventRuleCorrectionMessage(["name", "existingQueueName", "name"])).toBe("Please correct: Name, Existing Queue Name.");
    });

    test("falls back to a generic message when no fields are named", () => {
        expect(eventRuleCorrectionMessage([])).toBe("Please correct the highlighted fields.");
    });
});

describe("eventRuleProblems", () => {
    test("names each failing rule by its stored name, skipping rules without errors", () => {
        const rules = [{ name: "first_rule" }, { name: "second_rule" }];

        expect(eventRuleProblems([undefined, { messageFormat: {} }], rules)).toEqual(["Message Format (event rule second_rule)"]);
    });

    test("falls back to the rule's position when it has no name or the rules are missing", () => {
        expect(eventRuleProblems([{ name: {} }], [{ name: "" }])).toEqual(["Name (event rule #1)"]);
        expect(eventRuleProblems([null, { name: {} }], undefined)).toEqual(["Name (event rule #2)"]);
    });

    test("reports nothing for an error that is not a list of rule errors", () => {
        expect(eventRuleProblems({ message: "At least one event rule is required" }, [])).toEqual([]);
        expect(eventRuleProblems(["not an object"], [{ name: "rule" }])).toEqual([]);
    });
});
