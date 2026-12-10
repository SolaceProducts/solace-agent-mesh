// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import type { EventRule } from "@/types/models";

import { queueEventRule, topicsEventRule } from "@/testing/data";

import { cloneDraft, draftAddress, draftFromRule, draftProblem, draftTitle, isDraftEdited, isDraftValid, NO_ADDRESS_YET, type RuleDraft, ruleFromDraft, runAsMustBeChosen, savedRuleFor, uniqueCopyName, UNTITLED_RULE } from "./eventRuleDraft";
import type { AgentOption } from "./hooks";

const deployedAgent: AgentOption = { name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" };
const idleAgent: AgentOption = { name: "idle-agent", displayName: "Idle Agent", deploymentStatus: "not_deployed" };

const publishingOutputs = {
    successOutput: { enabled: true, topic: "commerce/payments/out", topicType: "static" },
    errorOutput: { enabled: true, topic: "commerce/payments/err", topicType: "static" },
} satisfies Partial<EventRule>;

const topicsRule = topicsEventRule("payment_events", "commerce/payments/>", { targetAgent: deployedAgent.name, ...publishingOutputs });

const queueRule = queueEventRule("payment_queue", "ops/payments-ingest", { targetAgent: deployedAgent.name, ...publishingOutputs });

const withValues = (draft: RuleDraft, values: Partial<RuleDraft["values"]>): RuleDraft => ({ ...draft, values: { ...draft.values, ...values } });

describe("draftFromRule", () => {
    test("a new draft starts on an existing queue with the first deployed agent", () => {
        const draft = draftFromRule(null, [idleAgent, deployedAgent]);

        expect(draft.eventSource).toBe("queue");
        expect(draft.targetType).toBe("agent");
        expect(draft.values.targetAgent).toBe(deployedAgent.name);
        expect(draft.baseRule).toBeNull();
    });

    test("a saved topics rule opens on topics and a saved queue rule on its queue", () => {
        expect(draftFromRule(topicsRule, []).eventSource).toBe("topics");
        expect(draftFromRule(queueRule, []).eventSource).toBe("queue");
        expect(draftFromRule(queueRule, []).values.existingQueueName).toBe("ops/payments-ingest");
    });

    test("a workflow rule opens on the workflow target and a deferred acknowledgment turns the option on", () => {
        const workflowRule: EventRule = { ...topicsRule, targetAgent: "", targetWorkflowName: "Fulfil", acknowledgmentPolicy: { mode: "on_completion", timeoutSeconds: 60 } };
        const draft = draftFromRule(workflowRule, []);

        expect(draft.targetType).toBe("workflow");
        expect(draft.deferredAckEnabled).toBe(true);
    });

    test("each draft gets its own id", () => {
        expect(draftFromRule(null, []).id).not.toBe(draftFromRule(null, []).id);
    });
});

describe("ruleFromDraft", () => {
    test("saves only the trimmed queue name for a queue rule and no topics", () => {
        const draft = withValues(draftFromRule(topicsRule, []), { existingQueueName: "  ops/payments-ingest  " });

        const rule = ruleFromDraft({ ...draft, eventSource: "queue" });

        expect(rule.existingQueueName).toBe("ops/payments-ingest");
        expect(rule.subscriptions).toEqual([]);
    });

    test("drops the queue name and blank topics for a topics rule", () => {
        const draft = withValues(draftFromRule(queueRule, []), { subscriptions: [{ topic: "  " }, { topic: "commerce/payments/>" }] });

        const rule = ruleFromDraft({ ...draft, eventSource: "topics" });

        expect(rule).not.toHaveProperty("existingQueueName");
        expect(rule.subscriptions).toEqual([{ topic: "commerce/payments/>" }]);
    });

    test("keeps fields the form has no controls for", () => {
        const rule = ruleFromDraft(draftFromRule({ ...topicsRule, forwardContext: { marker: "input.payload:marker" }, successOutput: { ...topicsRule.successOutput, topicType: "dynamic" } }, []));

        expect(rule.forwardContext).toEqual({ marker: "input.payload:marker" });
        expect(rule.successOutput.topicType).toBe("dynamic");
    });

    test("a workflow rule carries no agent or instructions and an agent rule carries no workflow", () => {
        const workflow = ruleFromDraft({ ...withValues(draftFromRule(topicsRule, []), { targetWorkflowName: "Fulfil" }), targetType: "workflow" });
        const agent = ruleFromDraft(withValues(draftFromRule(topicsRule, []), { targetWorkflowName: "Fulfil" }));

        expect(workflow).not.toHaveProperty("targetAgent");
        expect(workflow).not.toHaveProperty("promptTemplate");
        expect(agent).not.toHaveProperty("targetWorkflowName");
    });

    test("drops empty schemas and keeps the ones that are set", () => {
        const schema = { type: "object" };

        expect(ruleFromDraft(draftFromRule(topicsRule, []))).not.toHaveProperty("structuredInvocation");
        expect(ruleFromDraft(withValues(draftFromRule(topicsRule, []), { structuredInvocation: { inputSchema: schema } })).structuredInvocation).toEqual({ inputSchema: schema });
    });

    test("writes an acknowledgment policy only when the deferred option is on", () => {
        const plain = ruleFromDraft(draftFromRule(topicsRule, []));
        const deferred = ruleFromDraft({ ...withValues(draftFromRule(topicsRule, []), { acknowledgmentPolicy: { mode: "on_completion", timeoutSeconds: 120 } }), deferredAckEnabled: true });

        expect(plain).not.toHaveProperty("acknowledgmentPolicy");
        expect(deferred.acknowledgmentPolicy).toEqual({ mode: "on_completion", timeoutSeconds: 120, onFailure: { action: "nack", nackOutcome: "rejected" } });
    });

    test("a rule that was not edited comes back the way it went in", () => {
        expect(ruleFromDraft(draftFromRule(topicsRule, []))).toEqual(topicsRule);
        expect(ruleFromDraft(draftFromRule(queueRule, []))).toEqual(queueRule);
    });
});

describe("cloneDraft", () => {
    test("a clone gets a new id and a unique name, and keeps the event source", () => {
        const original = draftFromRule(topicsRule, []);

        const clone = cloneDraft(original, ["payment_events"]);

        expect(clone.id).not.toBe(original.id);
        expect(clone.values.name).toBe("payment_events_copy");
        expect(clone.eventSource).toBe("topics");
        expect(clone.values.subscriptions).toEqual(original.values.subscriptions);
    });

    test("a clone of a queue rule starts with an empty queue name, since a queue serves only one rule", () => {
        const clone = cloneDraft(draftFromRule(queueRule, []), ["payment_queue"]);

        expect(clone.eventSource).toBe("queue");
        expect(clone.values.existingQueueName).toBe("");
    });

    test("uniqueCopyName counts up when the copy name is taken", () => {
        expect(uniqueCopyName("orders", ["orders", "orders_copy"])).toBe("orders_copy2");
        expect(uniqueCopyName("orders", ["ORDERS_COPY"])).toBe("orders_copy2");
    });
});

describe("isDraftValid", () => {
    test("a saved rule is valid", () => {
        const draft = draftFromRule(queueRule, []);

        expect(isDraftValid(draft, [draft])).toBe(true);
    });

    test("a new rule is not valid until it has a name and a queue", () => {
        const draft = draftFromRule(null, [deployedAgent]);

        expect(isDraftValid(draft, [draft])).toBe(false);
        expect(isDraftValid(withValues(draft, { name: "orders", existingQueueName: "ops/orders", successOutput: { enabled: false, topic: "" }, errorOutput: { enabled: false, topic: "" } }), [])).toBe(true);
    });

    test("two rules cannot share a name, ignoring case", () => {
        const first = draftFromRule(queueRule, []);
        const second = withValues(draftFromRule({ ...queueRule, existingQueueName: "ops/other" }, []), { name: "PAYMENT_QUEUE" });

        expect(isDraftValid(second, [first, second])).toBe(false);
    });

    test("two rules cannot share a queue", () => {
        const first = draftFromRule(queueRule, []);
        const second = withValues(draftFromRule({ ...queueRule, name: "other" }, []), { existingQueueName: "ops/payments-ingest" });

        expect(isDraftValid(second, [first, second])).toBe(false);
    });

    test("a queue under the one Agent Mesh creates for rules is refused", () => {
        const draft = withValues(draftFromRule(queueRule, []), { existingQueueName: "acme/q/eventmesh/orders/process" });

        expect(isDraftValid(draft, [draft])).toBe(false);
    });

    test.each(["process-orders", "2fast", "order_events"])("accepts the rule name %s that the API accepts", name => {
        const draft = withValues(draftFromRule(queueRule, []), { name });

        expect(isDraftValid(draft, [draft])).toBe(true);
    });

    test("refuses a rule name with a space", () => {
        const draft = withValues(draftFromRule(queueRule, []), { name: "bad name" });

        expect(isDraftValid(draft, [draft])).toBe(false);
    });

    test("refuses a schema that is not a JSON object", () => {
        const draft = withValues(draftFromRule(queueRule, []), { structuredInvocation: { inputSchema: '{"type": ' } });

        expect(isDraftValid(draft, [draft])).toBe(false);
    });
});

describe("draftProblem", () => {
    test("is null for a rule that is valid", () => {
        const draft = draftFromRule(queueRule, []);

        expect(draftProblem(draft, [draft])).toBeNull();
    });

    test("names the field to correct", () => {
        const draft = withValues(draftFromRule(queueRule, []), { name: "" });

        expect(draftProblem(draft, [draft])).toBe("Please correct: Name.");
    });

    test("lists each field to correct once, in the order the form shows them", () => {
        const draft = withValues(draftFromRule(queueRule, []), { name: "", existingQueueName: "acme/q/eventmesh/orders/process", targetAgent: "" });

        expect(draftProblem(draft, [draft])).toBe("Please correct: Name, Existing Queue Name, Agent.");
    });
});

describe("the rail text", () => {
    test("an unnamed rule reads Untitled Event Rule and an empty one asks for an address", () => {
        const draft = draftFromRule(null, []);

        expect(draftTitle(draft)).toBe(UNTITLED_RULE);
        expect(draftAddress(draft)).toBe(NO_ADDRESS_YET);
    });

    test("shows the queue for a queue rule and the joined topics for a topics rule", () => {
        expect(draftAddress(draftFromRule(queueRule, []))).toBe("ops/payments-ingest");
        expect(draftAddress(draftFromRule({ ...topicsRule, subscriptions: [{ topic: "a/b" }, { topic: " c/d " }] }, []))).toBe("a/b, c/d");
        expect(draftTitle(draftFromRule(topicsRule, []))).toBe("payment_events");
    });
});

describe("a saved rule that lacks keys the form needs", () => {
    const workflowRuleAsSaved = { ...ruleFromDraft(withValues(draftFromRule(topicsRule, []), { targetWorkflowName: "CompleteOrder" })), targetWorkflowName: "CompleteOrder" } as EventRule;
    delete (workflowRuleAsSaved as Partial<EventRule>).targetAgent;
    delete (workflowRuleAsSaved as Partial<EventRule>).promptTemplate;

    test("a workflow rule, saved without an agent or instructions, opens as a valid draft", () => {
        const draft = draftFromRule(workflowRuleAsSaved, []);

        expect(draft.targetType).toBe("workflow");
        expect(isDraftValid(draft, [draft])).toBe(true);
    });

    test("a rule saved without response outputs opens with both outputs off", () => {
        const rule = { ...topicsRule } as Partial<EventRule>;
        delete rule.successOutput;
        delete rule.errorOutput;

        const draft = draftFromRule(rule as EventRule, []);

        expect(draft.values.successOutput.enabled).toBe(false);
        expect(draft.values.errorOutput.enabled).toBe(false);
        expect(isDraftValid(draft, [draft])).toBe(true);
    });

    test("deferred acknowledgment saved without a timeout opens with the default timeout", () => {
        const draft = draftFromRule({ ...topicsRule, acknowledgmentPolicy: { mode: "on_completion" } }, []);

        expect(draft.values.acknowledgmentPolicy?.timeoutSeconds).toBe(300);
        expect(isDraftValid(draft, [draft])).toBe(true);
    });

    test("a message format the form has no radio for stays valid and is kept", () => {
        const draft = draftFromRule({ ...topicsRule, messageFormat: "xml" }, []);

        expect(isDraftValid(draft, [draft])).toBe(true);
        expect(ruleFromDraft(draft).messageFormat).toBe("xml");
    });

    test("an unreadable message format is still refused", () => {
        const draft = draftFromRule({ ...topicsRule, messageFormat: 7 } as unknown as EventRule, []);

        expect(isDraftValid(draft, [draft])).toBe(false);
    });
});

describe("a rule saved without what the form asks of a new one", () => {
    const quickBuildRule = { name: "inbound_email_handler", promptTemplate: "{payload}", subscriptions: [{ topic: "acme/email/inbound/>" }], targetAgent: "EmailTriageAgent" } as unknown as EventRule;
    const withoutTarget = { name: "orchestrated", promptTemplate: "Handle {payload}", subscriptions: [{ topic: "acme/orders/>" }] } as unknown as EventRule;

    test("opens as JSON with both responses off when it stored no format or outputs", () => {
        const { values } = draftFromRule(quickBuildRule, []);

        expect(values.messageFormat).toBe("json");
        expect(values.successOutput).toMatchObject({ enabled: false });
        expect(values.errorOutput).toMatchObject({ enabled: false });
    });

    test("is valid without an agent, since the server sends it to the Orchestrator, where a new rule needs one", () => {
        const saved = draftFromRule(withoutTarget, []);
        const fresh = withValues(draftFromRule(null, []), { name: "fresh", existingQueueName: "ops/fresh" });

        expect(isDraftValid(saved, [saved])).toBe(true);
        expect(draftProblem(fresh, [fresh])).toContain("Agent");
    });

    test("a saved workflow rule has no agent to ask for either", () => {
        const draft = draftFromRule({ ...withoutTarget, targetWorkflowName: "Fulfil" }, []);

        expect(isDraftValid(draft, [draft])).toBe(true);
    });
});

describe("a workflow rule's prompt template", () => {
    const workflowRule = { ...topicsRule, targetAgent: "", targetWorkflowName: "Fulfil", promptTemplate: "Order {payload.id}" };

    test("is kept when the stored workflow rule has one, since it is the workflow input without an input expression", () => {
        expect(ruleFromDraft(draftFromRule(workflowRule, [])).promptTemplate).toBe("Order {payload.id}");
    });

    test("is not invented for a stored workflow rule that has none", () => {
        const { promptTemplate: _promptTemplate, ...withoutPrompt } = workflowRule;

        expect(ruleFromDraft(draftFromRule(withoutPrompt as unknown as EventRule, []))).not.toHaveProperty("promptTemplate");
    });

    test("is dropped when an agent rule is switched to a workflow, because it was written for the agent", () => {
        const switched = { ...withValues(draftFromRule(topicsRule, []), { targetWorkflowName: "Fulfil" }), targetType: "workflow" as const };

        expect(ruleFromDraft(switched)).not.toHaveProperty("promptTemplate");
    });
});

describe("savedRuleFor", () => {
    const storedAsYamlWrote = {
        name: "orders",
        subscriptions: [{ topic: "ops/orders/>", qos: 0 }],
        targetAgent: "order-agent",
        promptTemplate: "Handle {payload}",
        messageFormat: "xml",
        successOutput: { enabled: true, topic: "ops/out", deliveryMode: "persistent" },
    } as unknown as EventRule;

    test("returns the stored rule untouched when the form left it alone, even where the form would have written it differently", () => {
        const draft = draftFromRule(storedAsYamlWrote, []);

        expect(isDraftEdited(draft)).toBe(false);
        expect(JSON.stringify(savedRuleFor(draft))).toBe(JSON.stringify(storedAsYamlWrote));
    });

    test("writes the rule the way the form does once it was edited, and keeps the keys the form has no controls for", () => {
        const draft = withValues(draftFromRule(storedAsYamlWrote, []), { name: "orders_v2" });

        expect(isDraftEdited(draft)).toBe(true);
        expect(savedRuleFor(draft)).toMatchObject({ name: "orders_v2", subscriptions: [{ topic: "ops/orders/>", qos: 0 }], successOutput: { deliveryMode: "persistent" }, errorOutput: { enabled: false } });
    });

    test("drops a Run As the rule does not use because a user identity takes its place, edited or not", () => {
        const withIdentity = { ...storedAsYamlWrote, defaultUserIdentity: "billing-bot", runAs: "helpdesk" } as EventRule;
        const withExpression = { ...storedAsYamlWrote, userIdentityExpression: "input.user", runAs: "helpdesk" } as EventRule;

        expect(savedRuleFor(draftFromRule(withIdentity, []))).not.toHaveProperty("runAs");
        expect(savedRuleFor(withValues(draftFromRule(withIdentity, []), { name: "orders_v2" }))).not.toHaveProperty("runAs");
        expect(savedRuleFor(draftFromRule(withExpression, []))).not.toHaveProperty("runAs");
        expect(savedRuleFor(draftFromRule({ ...storedAsYamlWrote, runAs: "helpdesk" } as EventRule, []))).toHaveProperty("runAs", "helpdesk");
    });

    test("returns the stored rule again when an edit is undone", () => {
        const draft = draftFromRule(storedAsYamlWrote, []);
        const edited = withValues(draft, { name: "orders_v2" });

        expect(savedRuleFor(withValues(edited, { name: "orders" }))).toEqual(storedAsYamlWrote);
    });

    test("a new rule and a clone are always written by the form", () => {
        const fresh = withValues(draftFromRule(null, []), { name: "fresh", existingQueueName: "ops/fresh" });
        const clone = cloneDraft(draftFromRule(storedAsYamlWrote, []), ["orders"]);

        expect(isDraftEdited(fresh)).toBe(true);
        expect(savedRuleFor(fresh)).toEqual(ruleFromDraft(fresh));
        expect(isDraftEdited(clone)).toBe(true);
        expect(savedRuleFor(clone).name).toBe("orders_copy");
    });
});

describe("runAsMustBeChosen", () => {
    const saved = topicsEventRule("orders", "shop/orders/>");
    test.each([
        { name: "a new rule must choose", rule: null, want: true },
        { name: "a saved rule that runs as the default keeps working without a choice", rule: saved, want: false },
        { name: "a saved rule that names an account must keep one", rule: { ...saved, runAs: "helpdesk" }, want: true },
        { name: "a rule with a default user identity does not use Run As", rule: { ...saved, runAs: "helpdesk", defaultUserIdentity: "ops@example.com" }, want: false },
        { name: "a rule stored with a null Run As keeps working without a choice", rule: { ...saved, runAs: null }, want: false },
        { name: "a rule with a user identity expression does not use Run As", rule: { ...saved, runAs: "helpdesk", userIdentityExpression: "input.user_properties.requester" }, want: false },
    ])("$name", ({ rule, want }) => {
        expect(runAsMustBeChosen(draftFromRule(rule as EventRule | null, []))).toBe(want);
    });
});

describe("Run As on clones and stored nulls", () => {
    const saved = topicsEventRule("orders", "shop/orders/>");

    test("a clone of a saved rule that runs as the default counts as new and must choose", () => {
        expect(runAsMustBeChosen(cloneDraft(draftFromRule(saved, []), ["orders"]))).toBe(true);
    });

    test("a rule stored with a null Run As is valid and saved unchanged", () => {
        const stored = { ...saved, runAs: null } as unknown as EventRule;
        const draft = draftFromRule(stored, []);

        expect(draftProblem(draft, [draft])).toBeNull();
        expect(savedRuleFor(draft)).toEqual(stored);
    });
});
