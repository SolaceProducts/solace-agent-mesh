// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { NO_RUN_AS_ACCOUNTS_MESSAGE, RUN_AS_CHOICE_REQUIRED_MESSAGE, RUN_AS_LOAD_ERROR_MESSAGE } from "@/utils/runAsMessages";

import type { EventRule } from "@/types/models";

import { queueEventRule, topicsEventRule } from "@/testing/data";

import { draftFromRule, ruleFromDraft, runAsMustBeChosen } from "./eventRuleDraft";
import { EventRuleForm } from "./EventRuleForm";
import type { AgentOption } from "./hooks";
import type { DraftPatch } from "./hooks/useEventRuleDrafts";
import type { EventRuleRunAs } from "./hooks/useEventRuleRunAs";

expect.extend(matchers);

const agent: AgentOption = { name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" };

const topicsRule = topicsEventRule("payment_events", "commerce/payments/>", { targetAgent: agent.name });

const queueRule = queueEventRule("payment_queue", "ops/payments-ingest", { targetAgent: agent.name });

const inputSchema = { type: "object", properties: { orderId: { type: "string" } } };
const outputSchema = { type: "object", properties: { status: { type: "string" } } };

const USE_EXISTING_QUEUE = { name: "Use Existing Queue" };
const CREATE_NEW_QUEUE = { name: "Create New Queue" };

interface RenderOptions {
    rule?: EventRule | null;
    agents?: AgentOption[];
    existingNames?: string[];
    queueOwners?: Record<string, string>;
    readOnly?: boolean;
    cloning?: boolean;
    runAs?: EventRuleRunAs;
}

const renderForm = ({ rule = null, agents = [agent], existingNames = [], queueOwners = {}, readOnly = false, cloning = false, runAs }: RenderOptions = {}) => {
    const draft = draftFromRule(rule, agents, { cloning });
    const onChange = vi.fn<(patch: DraftPatch) => void>();
    const props = { draft, agents, existingNames, queueOwners, readOnly, runAs, onChange };
    let signal = 0;
    const view = render(<EventRuleForm {...props} validateSignal={signal} />);
    const validate = () => {
        signal += 1;
        view.rerender(<EventRuleForm {...props} validateSignal={signal} />);
    };
    const latestRule = () => ruleFromDraft({ ...draft, ...onChange.mock.calls.at(-1)![0] });
    const latestPatch = () => onChange.mock.calls.at(-1)![0];
    return { draft, onChange, validate, latestRule, latestPatch };
};

const topicInput = () => document.querySelector<HTMLInputElement>('input[name="subscriptions.0.topic"]');
const schemasToggle = () => screen.getByRole("button", { name: "Schemas" });
const schemaBoxes = () => screen.getAllByPlaceholderText('{"type": "object", "properties": {...}}');

const pasteIntoSchemaBox = async (user: ReturnType<typeof userEvent.setup>, boxIndex: number, text: string) => {
    await user.click(schemaBoxes()[boxIndex]);
    await user.paste(text);
    await user.tab();
};

describe("EventRuleForm event source", () => {
    test("a new rule starts on Use Existing Queue and asks for a queue name instead of topics", () => {
        renderForm();

        expect(screen.getByRole("radio", USE_EXISTING_QUEUE)).toBeChecked();
        expect(screen.getByRole("radio", CREATE_NEW_QUEUE)).not.toBeChecked();
        expect(screen.getByTestId("existingQueueName")).toBeInTheDocument();
        expect(topicInput()).not.toBeInTheDocument();
    });

    test("lists Use Existing Queue first, then Create New Queue, each with its own description", () => {
        renderForm();

        const [first, second] = screen.getAllByRole("radio").filter(radio => radio.closest("[role=radiogroup]")?.getAttribute("aria-label") === "Event Source");
        expect(first).toHaveAccessibleName("Use Existing Queue");
        expect(first).toHaveAccessibleDescription("Consume from a queue that an event broker administrator already set up. The administrator also manages its topic subscriptions.");
        expect(second).toHaveAccessibleName("Create New Queue");
        expect(second).toHaveAccessibleDescription("Agent Mesh creates a queue on the event broker and subscribes it to the listed topics.");
    });

    test("the help popover names the options the way the radio buttons do", async () => {
        const user = userEvent.setup();
        renderForm();

        await user.hover(screen.getAllByRole("button", { name: "Help" })[0]);

        await waitFor(() => expect(screen.getAllByText("Use Existing Queue")).toHaveLength(2));
        expect(screen.getAllByText("Create New Queue")).toHaveLength(2);
    });

    test("choosing Create New Queue shows the topic list", async () => {
        const user = userEvent.setup();
        renderForm();

        await user.click(screen.getByRole("radio", CREATE_NEW_QUEUE));

        expect(topicInput()).toBeInTheDocument();
        expect(screen.queryByTestId("existingQueueName")).not.toBeInTheDocument();
    });

    test("a saved topics rule opens on Create New Queue with its topics", () => {
        renderForm({ rule: topicsRule });

        expect(screen.getByRole("radio", CREATE_NEW_QUEUE)).toBeChecked();
        expect(topicInput()).toHaveValue("commerce/payments/>");
    });

    test("a saved queue rule opens on Use Existing Queue with its queue name", () => {
        renderForm({ rule: queueRule });

        expect(screen.getByRole("radio", USE_EXISTING_QUEUE)).toBeChecked();
        expect(screen.getByTestId("existingQueueName")).toHaveValue("ops/payments-ingest");
    });

    test("a clone of a queue rule shows an empty queue name, since a queue serves only one rule", () => {
        renderForm({ rule: queueRule, cloning: true });

        expect(screen.getByTestId("existingQueueName")).toHaveValue("");
    });

    test("switching a topics rule to an existing queue reports the queue and no topics", async () => {
        const user = userEvent.setup();
        const { latestRule, latestPatch } = renderForm({ rule: topicsRule });

        await user.click(screen.getByRole("radio", USE_EXISTING_QUEUE));
        await user.type(screen.getByTestId("existingQueueName"), "  ops/payments-ingest  ");

        expect(latestPatch().eventSource).toBe("queue");
        expect(latestRule().existingQueueName).toBe("ops/payments-ingest");
        expect(latestRule().subscriptions).toEqual([]);
    });

    test("switching a queue rule to topics reports the topic and drops the queue name", async () => {
        const user = userEvent.setup();
        const { latestRule, latestPatch } = renderForm({ rule: queueRule });

        await user.click(screen.getByRole("radio", CREATE_NEW_QUEUE));
        await user.type(topicInput()!, "commerce/refunds/>");

        expect(latestPatch().eventSource).toBe("topics");
        expect(latestRule()).not.toHaveProperty("existingQueueName");
        expect(latestRule().subscriptions).toEqual([{ topic: "commerce/refunds/>" }]);
    });

    test("typing in a field reports the new values to the list", async () => {
        const user = userEvent.setup();
        const { latestPatch } = renderForm({ rule: queueRule });

        await user.clear(screen.getByTestId("eventRuleName"));
        await user.type(screen.getByTestId("eventRuleName"), "refund_events");

        expect(latestPatch().values?.name).toBe("refund_events");
    });
});

describe("EventRuleForm validation", () => {
    test("asks for a queue name when the form is checked with the queue empty", async () => {
        const { validate } = renderForm();

        validate();

        expect(await screen.findByText("Existing Queue Name is required")).toBeInTheDocument();
    });

    test("refuses a queue another rule already uses and says which rule", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm({ queueOwners: { "ops/payments-ingest": "refund_events" } });

        await user.type(screen.getByTestId("existingQueueName"), "ops/payments-ingest");
        validate();

        expect(await screen.findByText(/Rule refund_events already uses this queue/)).toBeInTheDocument();
    });

    test("refuses a queue under the one Agent Mesh creates for rules", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm();

        await user.type(screen.getByTestId("existingQueueName"), "acme/q/eventmesh/orders/process");
        validate();

        expect(await screen.findByText(/This name is reserved for queues that Agent Mesh creates for event rules/)).toBeInTheDocument();
    });

    test("refuses a name another rule already has", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm({ rule: queueRule, existingNames: ["refund_events"] });

        await user.clear(screen.getByTestId("eventRuleName"));
        await user.type(screen.getByTestId("eventRuleName"), "Refund_Events");
        validate();

        expect(await screen.findByText("A rule with this name already exists")).toBeInTheDocument();
    });

    test.each(["process-orders", "2fast"])("accepts the rule name %s that the API accepts", async name => {
        const user = userEvent.setup();
        const { validate } = renderForm({ rule: queueRule });

        await user.clear(screen.getByTestId("eventRuleName"));
        await user.type(screen.getByTestId("eventRuleName"), name);
        validate();

        await waitFor(() => expect(screen.queryByText("Can contain only letters, numbers, underscores, and hyphens")).not.toBeInTheDocument());
    });

    test("refuses a rule name with a space", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm({ rule: queueRule });

        await user.clear(screen.getByTestId("eventRuleName"));
        await user.type(screen.getByTestId("eventRuleName"), "bad name");
        validate();

        expect(await screen.findByText("Can contain only letters, numbers, underscores, and hyphens")).toBeInTheDocument();
    });

    test("an error goes away as soon as the field is corrected", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm();
        validate();
        expect(await screen.findByText("Existing Queue Name is required")).toBeInTheDocument();

        await user.type(screen.getByTestId("existingQueueName"), "ops/payments-ingest");

        await waitFor(() => expect(screen.queryByText("Existing Queue Name is required")).not.toBeInTheDocument());
    });
});

describe("EventRuleForm agent dropdown filters non-deployed agents", () => {
    const deployed: AgentOption = { name: "deployed-agent", displayName: "Deployed Agent", deploymentStatus: "deployed" };
    const notDeployed: AgentOption = { name: "pending-agent", displayName: "Pending Agent", deploymentStatus: "not_deployed" };
    const failed: AgentOption = { name: "failed-agent", displayName: "Failed Agent", deploymentStatus: "deploy_failed" };
    const discovered: AgentOption = { name: "discovered-agent", displayName: "Discovered Agent" };

    const openAgentSelect = async (user: ReturnType<typeof userEvent.setup>) => {
        await user.click(screen.getAllByRole("combobox")[0]);
        return screen.findByRole("listbox");
    };

    test("offers only deployed agents, hiding not_deployed and deploy_failed", async () => {
        const user = userEvent.setup();
        renderForm({ agents: [deployed, notDeployed, failed] });

        const listbox = await openAgentSelect(user);

        expect(within(listbox).getByText("Deployed Agent")).toBeInTheDocument();
        expect(within(listbox).queryByText("Pending Agent")).not.toBeInTheDocument();
        expect(within(listbox).queryByText("Failed Agent")).not.toBeInTheDocument();
    });

    test("keeps discovered-only agents (no deploymentStatus) selectable", async () => {
        const user = userEvent.setup();
        renderForm({ agents: [discovered, notDeployed] });

        const listbox = await openAgentSelect(user);

        expect(within(listbox).getByText("Discovered Agent")).toBeInTheDocument();
        expect(within(listbox).queryByText("Pending Agent")).not.toBeInTheDocument();
    });

    test("defaults a new rule to the first deployed agent, skipping a leading non-deployed one", async () => {
        renderForm({ agents: [notDeployed, deployed] });

        const trigger = screen.getAllByRole("combobox")[0];
        await waitFor(() => expect(trigger).toHaveTextContent("Deployed Agent"));
        expect(trigger).not.toHaveTextContent("Pending Agent");
    });

    test("picks the first deployed agent once the agent list arrives after the form opened", async () => {
        const draft = draftFromRule(null, []);
        const props = { draft, existingNames: [], queueOwners: {}, onChange: vi.fn() };
        const view = render(<EventRuleForm {...props} agents={[]} />);

        view.rerender(<EventRuleForm {...props} agents={[deployed]} />);

        await waitFor(() => expect(screen.getAllByRole("combobox")[0]).toHaveTextContent("Deployed Agent"));
    });

    test("leaves the target empty when no agents are deployable", () => {
        renderForm({ agents: [notDeployed, failed] });

        const trigger = screen.getAllByRole("combobox")[0];
        expect(trigger).not.toHaveTextContent("Pending Agent");
        expect(trigger).not.toHaveTextContent("Failed Agent");
    });

    test("pins an existing rule's now-undeployed target so its name still shows", async () => {
        const user = userEvent.setup();
        renderForm({ agents: [deployed, notDeployed], rule: { ...queueRule, targetAgent: notDeployed.name } });

        expect(screen.getAllByRole("combobox")[0]).toHaveTextContent("Pending Agent");

        const listbox = await openAgentSelect(user);
        expect(within(listbox).getByText("Pending Agent")).toBeInTheDocument();
        expect(within(listbox).getByText("Deployed Agent")).toBeInTheDocument();
    });

    test("switching to a workflow target asks for a workflow name instead of an agent", async () => {
        const user = userEvent.setup();
        const { latestPatch } = renderForm({ rule: queueRule });

        await user.click(screen.getByRole("radio", { name: "Workflow" }));
        await user.type(screen.getByTestId("targetWorkflowName"), "FulfilOrder");

        expect(latestPatch().targetType).toBe("workflow");
        expect(latestPatch().values?.targetWorkflowName).toBe("FulfilOrder");
        expect(screen.queryByText("Additional Instructions")).not.toBeInTheDocument();
    });
});

describe("EventRuleForm helper text", () => {
    const QUEUE_NAME_EXAMPLE = /commerce\/orders\/order-processing/;

    const isBelow = (helper: HTMLElement, input: HTMLElement) => !!(input.compareDocumentPosition(helper) & Node.DOCUMENT_POSITION_FOLLOWING);

    test("the queue name example is helper text under the input that describes it and stays while typing", async () => {
        const user = userEvent.setup();
        renderForm();
        const queueName = screen.getByTestId("existingQueueName");
        expect(isBelow(screen.getByText(QUEUE_NAME_EXAMPLE), queueName)).toBe(true);
        expect(queueName).toHaveAccessibleDescription(QUEUE_NAME_EXAMPLE);
        expect(queueName).not.toHaveAttribute("placeholder");

        await user.type(queueName, "ops/orders");

        expect(screen.getByText(QUEUE_NAME_EXAMPLE)).toBeInTheDocument();
    });

    test("the workflow name needs no helper text, because the label says it all", async () => {
        const user = userEvent.setup();
        renderForm({ rule: queueRule });

        await user.click(screen.getByRole("radio", { name: "Workflow" }));

        const workflowName = screen.getByTestId("targetWorkflowName");
        expect(screen.getByText("Workflow Name")).toBeInTheDocument();
        expect(workflowName).not.toHaveAttribute("placeholder");
        expect(workflowName).toHaveAccessibleDescription("");
        expect(screen.queryByText(/The name of the workflow/)).not.toBeInTheDocument();
    });

    test("the workflow name error is read out with the input", async () => {
        const user = userEvent.setup();
        const { validate } = renderForm({ rule: queueRule });
        await user.click(screen.getByRole("radio", { name: "Workflow" }));

        validate();

        expect(await screen.findByText("Workflow Name is required")).toBeInTheDocument();
        expect(screen.getByTestId("targetWorkflowName")).toHaveAccessibleDescription("Workflow Name is required");
    });

    test("the queue name example stays visible next to the error", async () => {
        const { validate } = renderForm();

        validate();

        expect(await screen.findByText("Existing Queue Name is required")).toBeInTheDocument();
        expect(screen.getByText(QUEUE_NAME_EXAMPLE)).toBeInTheDocument();
    });

    test("a response topic is labelled by its name, with what it is for as helper text under the input", async () => {
        const user = userEvent.setup();
        renderForm({ rule: { ...queueRule, successOutput: { enabled: true, topic: "commerce/out", topicType: "static" } } });
        const successTopic = screen.getByDisplayValue("commerce/out");
        expect(screen.getByText("Response Topic")).toBeInTheDocument();
        expect(isBelow(screen.getByText("The topic where success responses are published."), successTopic)).toBe(true);
        expect(successTopic).toHaveAccessibleDescription("The topic where success responses are published.");

        const checkboxes = screen.getAllByRole("checkbox");
        await user.click(checkboxes[checkboxes.length - 1]);

        expect(screen.getByText("Error Topic")).toBeInTheDocument();
        expect(screen.getByText("The topic where error responses are published.")).toBeInTheDocument();
    });
});

describe("EventRuleForm event acknowledgment and responses", () => {
    test("turning on the deferred acknowledgment shows its timeout and reports a policy", async () => {
        const user = userEvent.setup();
        const { latestRule } = renderForm({ rule: queueRule });
        expect(screen.queryByText("Timeout (seconds)")).not.toBeInTheDocument();

        await user.click(screen.getAllByRole("checkbox")[0]);

        expect(screen.getByText("Timeout (seconds)")).toBeInTheDocument();
        expect(latestRule().acknowledgmentPolicy).toEqual({ mode: "on_completion", timeoutSeconds: 300, onFailure: { action: "nack", nackOutcome: "rejected" } });
    });

    test("a response topic field shows only while its checkbox is on", async () => {
        const user = userEvent.setup();
        renderForm({ rule: { ...queueRule, successOutput: { enabled: true, topic: "commerce/out", topicType: "static" } } });

        expect(screen.getByDisplayValue("commerce/out")).toBeInTheDocument();
        expect(screen.queryByText("The topic where error responses are published.")).not.toBeInTheDocument();

        const checkboxes = screen.getAllByRole("checkbox");
        await user.click(checkboxes[checkboxes.length - 1]);

        expect(screen.getByText("The topic where error responses are published.")).toBeInTheDocument();
    });
});

describe("EventRuleForm schemas section", () => {
    test("starts collapsed with its description still visible", () => {
        renderForm({ rule: queueRule });

        expect(schemasToggle()).toHaveAttribute("aria-expanded", "false");
        expect(screen.getByText("Optionally define JSON schemas for structured request and response data.")).toBeVisible();
        expect(screen.queryByText("Input Schema (JSON)")).not.toBeInTheDocument();
        expect(screen.queryByText("Apply input and/or output schemas")).not.toBeInTheDocument();
    });

    test.each([
        ["input", { inputSchema }, 0, inputSchema],
        ["output", { outputSchema }, 1, outputSchema],
    ])("opens for a rule that already has an %s schema and shows it", (_kind, structuredInvocation, boxIndex, expected) => {
        renderForm({ rule: { ...queueRule, structuredInvocation } });

        expect(schemasToggle()).toHaveAttribute("aria-expanded", "true");
        expect(schemaBoxes()[boxIndex]).toHaveValue(JSON.stringify(expected, null, 2));
    });

    test("clicking the heading opens the section and clicking it again closes it", async () => {
        const user = userEvent.setup();
        renderForm({ rule: queueRule });

        await user.click(schemasToggle());
        expect(schemasToggle()).toHaveAttribute("aria-expanded", "true");
        expect(screen.getByText("Input Schema (JSON)")).toBeVisible();
        expect(screen.getByText("Output Schema (JSON)")).toBeVisible();

        await user.click(schemasToggle());
        expect(schemasToggle()).toHaveAttribute("aria-expanded", "false");
    });

    test("a schema typed into the section is reported as an object, and stays when the section is closed", async () => {
        const user = userEvent.setup();
        const { latestRule } = renderForm({ rule: queueRule });

        await user.click(schemasToggle());
        await pasteIntoSchemaBox(user, 0, JSON.stringify(inputSchema));
        await user.click(schemasToggle());

        expect(latestRule().structuredInvocation).toEqual({ inputSchema });
    });

    test("clearing both schemas removes them from the rule", async () => {
        const user = userEvent.setup();
        const { latestRule } = renderForm({ rule: { ...queueRule, structuredInvocation: { inputSchema, outputSchema } } });

        const [inputBox, outputBox] = schemaBoxes();
        await user.clear(inputBox);
        await user.clear(outputBox);
        await user.tab();

        expect(latestRule()).not.toHaveProperty("structuredInvocation");
    });

    test.each([
        ["input", 0],
        ["output", 1],
    ])("invalid JSON typed into the %s schema is reported as an error and the section stays open", async (_field, boxIndex) => {
        const user = userEvent.setup();
        const { validate } = renderForm({ rule: queueRule });

        await user.click(schemasToggle());
        await pasteIntoSchemaBox(user, boxIndex, '{"type": ');
        await user.click(schemasToggle());
        validate();

        expect(await screen.findByText("Must be a valid JSON object")).toBeInTheDocument();
        expect(schemasToggle()).toHaveAttribute("aria-expanded", "true");
        expect(schemaBoxes()[boxIndex]).toHaveValue('{"type": ');
    });
});

describe("EventRuleForm when viewing a rule", () => {
    test("shows every field read-only and reports nothing", () => {
        const { onChange } = renderForm({ rule: { ...queueRule, structuredInvocation: { inputSchema, outputSchema } }, readOnly: true });

        expect(screen.getByTestId("eventRuleName")).toHaveAttribute("readonly");
        expect(screen.getByTestId("existingQueueName")).toHaveAttribute("readonly");
        schemaBoxes().forEach(box => expect(box).toHaveAttribute("readonly"));
        expect(screen.getByRole("radio", USE_EXISTING_QUEUE)).toBeDisabled();
        expect(onChange).not.toHaveBeenCalled();
    });
});

describe("EventRuleForm for a saved rule", () => {
    test("does not choose an agent for a saved rule that has none", () => {
        const { latestPatch } = renderForm({ rule: { ...topicsRule, targetAgent: undefined } as unknown as EventRule });

        expect(latestPatch().values?.targetAgent).toBe("");
    });

    test("still chooses the first deployed agent for a new rule", () => {
        const { latestPatch } = renderForm({ rule: null });

        expect(latestPatch().values?.targetAgent).toBe(agent.name);
    });
});

describe("EventRuleForm when moving on is blocked", () => {
    test("names the fields that need correcting, including ones that are hidden", async () => {
        const { validate } = renderForm({ rule: { ...topicsRule, name: "", promptTemplate: "" } });
        expect(screen.queryByTestId("eventRuleBlockedMessage")).not.toBeInTheDocument();

        validate();

        expect(await screen.findByTestId("eventRuleBlockedMessage")).toHaveTextContent("Cannot continue. Please correct: Name, Additional Instructions.");
    });

    test("does not ask a rule that was saved without an agent for one, since the server sends it to the Orchestrator", async () => {
        const { validate } = renderForm({ rule: { ...topicsRule, targetAgent: undefined } as unknown as EventRule });

        validate();

        await waitFor(() => expect(screen.queryByTestId("eventRuleBlockedMessage")).not.toBeInTheDocument());
        expect(screen.queryByText("Agent is required")).not.toBeInTheDocument();
    });

    test("still asks a new rule for an agent", async () => {
        const { validate } = renderForm({ rule: null, agents: [] });

        validate();

        expect(await screen.findByText("Agent is required")).toBeInTheDocument();
    });

    test("shows nothing for a rule that is valid", async () => {
        const { validate } = renderForm({ rule: topicsRule });

        validate();

        await waitFor(() => expect(screen.queryByTestId("eventRuleBlockedMessage")).not.toBeInTheDocument());
    });
});

describe("EventRuleForm Run As", () => {
    const DEFAULT_ACCOUNT = { value: "default", displayName: "Default" };
    const HELPDESK = { value: "helpdesk", displayName: "Helpdesk" };
    const runAsWith = (accounts: { value: string; displayName: string }[], extra: { isError?: boolean } = {}): EventRuleRunAs => ({
        enabled: true,
        choices: { accounts, isError: extra.isError ?? false, isLoaded: !extra.isError, isLoading: false, defaultAccountName: accounts.includes(DEFAULT_ACCOUNT) ? DEFAULT_ACCOUNT.value : null },
        requiredFor: draft => runAsMustBeChosen(draft),
    });
    const runAsSelect = () => screen.queryByRole("combobox", { name: "Run As Service Account" });

    test("a new rule is pre-filled with the default when it is offered", async () => {
        const { latestPatch } = renderForm({ runAs: runAsWith([DEFAULT_ACCOUNT, HELPDESK]) });

        await waitFor(() => expect(latestPatch().values?.runAs).toBe("default"));
        expect(runAsSelect()).toHaveTextContent(/^default$/);
    });

    test("a new rule with no choice is refused under the input when the default is not offered", async () => {
        const { validate } = renderForm({ runAs: runAsWith([HELPDESK]) });
        expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument();

        validate();

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(runAsSelect()).toHaveAttribute("aria-invalid", "true");
    });

    test("with no account available, a new rule warns and the selector is disabled", () => {
        renderForm({ runAs: runAsWith([]) });

        expect(screen.getByTestId("noRunAsAccountsWarning")).toHaveTextContent(NO_RUN_AS_ACCOUNTS_MESSAGE);
        expect(runAsSelect()).toBeDisabled();
    });

    test("a saved rule that runs as the default shows it, needs no choice and gets no warning", async () => {
        const { validate } = renderForm({ rule: topicsRule, runAs: runAsWith([]) });

        expect(runAsSelect()).toHaveTextContent("default (not set)");
        expect(screen.queryByTestId("noRunAsAccountsWarning")).not.toBeInTheDocument();
        validate();
        await waitFor(() => expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument());
    });

    test("a failed account list shows a banner above the field, not an error on it", () => {
        renderForm({ runAs: runAsWith([], { isError: true }) });

        expect(screen.getByTestId("runAsLoadError")).toHaveTextContent(RUN_AS_LOAD_ERROR_MESSAGE);
        expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument();
    });

    test("viewing a rule never shows the load error, since the view cannot fetch the list", () => {
        renderForm({ rule: topicsRule, readOnly: true, runAs: runAsWith([], { isError: true }) });

        expect(runAsSelect()).toHaveTextContent("default (not set)");
        expect(runAsSelect()).toHaveAttribute("aria-readonly", "true");
        expect(runAsSelect()).toBeDisabled();
        expect(screen.queryByText(RUN_AS_LOAD_ERROR_MESSAGE)).not.toBeInTheDocument();
    });

    test("a clone of a saved rule that runs as the default is pre-filled like a new rule", async () => {
        const { latestPatch } = renderForm({ rule: topicsRule, cloning: true, runAs: runAsWith([DEFAULT_ACCOUNT, HELPDESK]) });

        await waitFor(() => expect(latestPatch().values?.runAs).toBe("default"));
    });

    test("a rule that identifies its own events has no Run As field", () => {
        renderForm({ rule: { ...topicsRule, userIdentityExpression: "input.user_properties.requester" } as EventRule, runAs: runAsWith([HELPDESK]) });

        expect(runAsSelect()).not.toBeInTheDocument();
    });

    test("with the selector off there is no Run As field", () => {
        renderForm({ runAs: { ...runAsWith([HELPDESK]), enabled: false } });

        expect(runAsSelect()).not.toBeInTheDocument();
    });
});
