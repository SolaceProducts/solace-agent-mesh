// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, within } from "@testing-library/react";
import type { ComponentProps } from "react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { topicsEventRule } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { EventRule } from "@/types";

import { EventRuleCard } from "./EventRuleCard";
import type { AgentOption } from "./hooks";

let mockAgentOptions: AgentOption[] = [];

vi.mock("./hooks", async () => {
    const actual = await vi.importActual<typeof import("./hooks")>("./hooks");
    return { ...actual, useAgentOptions: () => mockAgentOptions };
});

const rule = (targetAgent: string): EventRule => ({ name: "r", targetAgent, subscriptions: [{ topic: "a/b" }], messageFormat: "json" }) as unknown as EventRule;

const RESPONSE_TOPIC = "acme/payment/response";
const ERRORS_TOPIC = "acme/payment/errors";

const output = (enabled: boolean, topic: string): EventRule["successOutput"] => ({ enabled, topic, topicType: "static" });

const fullRule = (overrides: Partial<EventRule> = {}): EventRule =>
    topicsEventRule("payment_processed", "acme/payments/>", { targetAgent: "orchestrator", successOutput: output(true, RESPONSE_TOPIC), errorOutput: output(true, ERRORS_TOPIC), ...overrides });

const renderCard = (props: Partial<ComponentProps<typeof EventRuleCard>> = {}) =>
    renderWithProviders(<EventRuleCard rule={fullRule()} {...props} />, {
        chatContextValues: { agentNameDisplayNameMap: {} },
    });

const row = (testId: string) => within(screen.getByTestId(testId));

describe("EventRuleCard agent name resolution", () => {
    beforeEach(() => {
        mockAgentOptions = [];
    });

    test("prefers the useAgentOptions display name for a not-deployed target the discovery map misses", () => {
        mockAgentOptions = [{ name: "agent_019e", displayName: "My Custom Agent", deploymentStatus: "not_deployed" }];

        renderWithProviders(<EventRuleCard rule={rule("agent_019e")} />, {
            chatContextValues: { agentNameDisplayNameMap: {} },
        });

        expect(row("eventRuleTarget").getByText("My Custom Agent")).toBeInTheDocument();
        expect(screen.queryByText(/agent_019e/)).not.toBeInTheDocument();
    });

    test("falls back to the discovery map when the option list has no match", () => {
        renderWithProviders(<EventRuleCard rule={rule("broker-name")} />, {
            chatContextValues: { agentNameDisplayNameMap: { "broker-name": "Discovered Name" } },
        });

        expect(row("eventRuleTarget").getByText("Discovered Name")).toBeInTheDocument();
    });

    test("falls back to the raw target when neither source knows it", () => {
        renderWithProviders(<EventRuleCard rule={rule("unknown-agent")} />, {
            chatContextValues: { agentNameDisplayNameMap: {} },
        });

        expect(row("eventRuleTarget").getByText("unknown-agent")).toBeInTheDocument();
    });
});

describe("EventRuleCard target", () => {
    beforeEach(() => {
        mockAgentOptions = [];
    });

    test("shows the agent icon beside an agent target", () => {
        renderCard();

        expect(row("eventRuleTarget").getByRole("img", { name: "Agent" })).toHaveClass("lucide-bot");
        expect(row("eventRuleTarget").queryByRole("img", { name: "Workflow" })).not.toBeInTheDocument();
    });

    test("shows the workflow icon and name beside a workflow target", () => {
        renderCard({ rule: fullRule({ targetAgent: "", targetWorkflowName: "CompleteOrderWorkflow" }) });

        expect(row("eventRuleTarget").getByRole("img", { name: "Workflow" })).toHaveClass("lucide-workflow");
        expect(row("eventRuleTarget").getByText("CompleteOrderWorkflow")).toBeInTheDocument();
        expect(row("eventRuleTarget").queryByRole("img", { name: "Agent" })).not.toBeInTheDocument();
    });
});

describe("EventRuleCard Event in", () => {
    test("an existing-queue rule shows the queue name and the Existing queue badge", () => {
        renderCard({ rule: fullRule({ subscriptions: [], existingQueueName: "commerce/payments/agent-mesh-ingest" }) });

        expect(row("eventRuleEventIn").getByText("Event in")).toBeInTheDocument();
        expect(row("eventRuleEventIn").getByText("commerce/payments/agent-mesh-ingest")).toBeInTheDocument();
        expect(row("eventRuleEventIn").getByTestId("existingQueueBadge")).toHaveTextContent("Existing queue");
    });

    test("a topic rule shows its topics joined, without the badge", () => {
        renderCard({ rule: fullRule({ subscriptions: [{ topic: "acme/orders/>" }, { topic: "acme/refunds/>" }] }) });

        expect(row("eventRuleEventIn").getByText("acme/orders/>, acme/refunds/>")).toBeInTheDocument();
        expect(screen.queryByTestId("existingQueueBadge")).not.toBeInTheDocument();
    });

    test("a rule with no topics says so", () => {
        renderCard({ rule: fullRule({ subscriptions: [] }) });

        expect(row("eventRuleEventIn").getByText("(no topics)")).toBeInTheDocument();
    });
});

describe("EventRuleCard Response out and Errors out", () => {
    test("shows both topics when the error topic differs from the response topic", () => {
        renderCard();

        expect(row("eventRuleResponseOut").getByText(RESPONSE_TOPIC)).toBeInTheDocument();
        expect(row("eventRuleErrorsOut").getByText("Errors out")).toBeInTheDocument();
        expect(row("eventRuleErrorsOut").getByText(ERRORS_TOPIC)).toBeInTheDocument();
    });

    test("hides Errors out when the error topic repeats the response topic", () => {
        renderCard({ rule: fullRule({ errorOutput: output(true, RESPONSE_TOPIC) }) });

        expect(row("eventRuleResponseOut").getByText(RESPONSE_TOPIC)).toBeInTheDocument();
        expect(screen.queryByTestId("eventRuleErrorsOut")).not.toBeInTheDocument();
    });

    test("hides Errors out when the Error output is off", () => {
        renderCard({ rule: fullRule({ errorOutput: output(false, ERRORS_TOPIC) }) });

        expect(screen.queryByTestId("eventRuleErrorsOut")).not.toBeInTheDocument();
    });

    test("Response out reads Not published when the Success output is off", () => {
        renderCard({ rule: fullRule({ successOutput: output(false, RESPONSE_TOPIC), errorOutput: output(false, ERRORS_TOPIC) }) });

        expect(row("eventRuleResponseOut").getByText("Not published")).toBeInTheDocument();
        expect(screen.queryByText(RESPONSE_TOPIC)).not.toBeInTheDocument();
    });

    test("with the Success output off and the Error output on, shows Not published and the Errors out row even when the saved topics match", () => {
        renderCard({ rule: fullRule({ successOutput: output(false, ERRORS_TOPIC), errorOutput: output(true, ERRORS_TOPIC) }) });

        expect(row("eventRuleResponseOut").getByText("Not published")).toBeInTheDocument();
        expect(row("eventRuleErrorsOut").getByText(ERRORS_TOPIC)).toBeInTheDocument();
    });

    test("shows a dynamic topic as its raw expression", () => {
        const expression = "acme/payment/out/{{text://user_data.forward_context:orderId}}";
        renderCard({ rule: fullRule({ successOutput: { enabled: true, topic: expression, topicType: "dynamic" } }) });

        expect(row("eventRuleResponseOut").getByText(expression)).toBeInTheDocument();
    });

    test("keeps the full text of a long value in its title", () => {
        const longTopic = `acme/${"very/deep/".repeat(20)}response`;
        renderCard({ rule: fullRule({ successOutput: output(true, longTopic) }) });

        expect(row("eventRuleResponseOut").getByTitle(longTopic)).toBeInTheDocument();
    });

    test("tolerates a rule that has no outputs at all", () => {
        renderWithProviders(<EventRuleCard rule={rule("orchestrator")} />, {
            chatContextValues: { agentNameDisplayNameMap: {} },
        });

        expect(row("eventRuleResponseOut").getByText("Not published")).toBeInTheDocument();
        expect(screen.queryByTestId("eventRuleErrorsOut")).not.toBeInTheDocument();
    });
});

describe("EventRuleCard name", () => {
    test("shows the rule name as plain text with no buttons", () => {
        renderCard();

        expect(screen.getByText("payment_processed")).toBeInTheDocument();
        expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });
});
