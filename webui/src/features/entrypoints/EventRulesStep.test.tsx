// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import type { EventRule } from "@/types/models";

import { queueEventRule, topicsEventRule } from "@/testing/data";

import { EventRulesStep } from "./EventRulesStep";
import { type AgentOption } from "./hooks";
import { useEventRuleDrafts } from "./hooks/useEventRuleDrafts";

expect.extend(matchers);

const agents: AgentOption[] = [{ name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" }];

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => agents,
}));

const topicsRule = topicsEventRule("inventory_updated", "acme/purchase/{type}/>");

const orders = queueEventRule("orders", "ops/orders");
const refunds = queueEventRule("refunds", "ops/refunds");

const Harness = ({ rules, readOnly = false }: { rules: EventRule[]; readOnly?: boolean }) => {
    const drafts = useEventRuleDrafts(rules);
    return (
        <>
            <EventRulesStep rules={drafts} readOnly={readOnly} />
            <div data-testid="signal">{drafts.validateSignal}</div>
            <button type="button" onClick={() => drafts.validate()}>
                check rules
            </button>
        </>
    );
};

const renderStep = (rules: EventRule[], readOnly = false) => render(<Harness rules={rules} readOnly={readOnly} />);

const items = () => screen.getAllByTestId("eventRuleItem");
const itemFor = (title: string) => items().find(item => within(item).queryByText(title) !== null)!;
const nameInput = () => screen.getByTestId("eventRuleName");
const selectRule = async (user: ReturnType<typeof userEvent.setup>, title: string) => user.click(within(itemFor(title)).getByText(title));

describe("EventRulesStep rule list", () => {
    test("each rule is a design system button", () => {
        renderStep([orders]);

        expect(within(itemFor("orders")).getByText("orders").closest("button")).toHaveAttribute("data-slot", "button");
    });

    test("lists each rule with its name and its queue or topics, and shows the first rule's form", () => {
        renderStep([orders, topicsRule]);

        expect(within(itemFor("orders")).getByText("ops/orders")).toBeInTheDocument();
        expect(within(itemFor("inventory_updated")).getByText("acme/purchase/{type}/>")).toBeInTheDocument();
        expect(itemFor("orders")).toHaveAttribute("data-selected", "true");
        expect(nameInput()).toHaveValue("orders");
    });

    test("selecting another rule shows its form and keeps what was typed in the first when you come back", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds]);

        await user.clear(nameInput());
        await user.type(nameInput(), "orders_v2");
        await selectRule(user, "refunds");
        expect(nameInput()).toHaveValue("refunds");
        await selectRule(user, "orders_v2");

        expect(nameInput()).toHaveValue("orders_v2");
        expect(screen.getByTestId("existingQueueName")).toHaveValue("ops/orders");
    });

    test("the list follows the name and the queue as you type", async () => {
        const user = userEvent.setup();
        renderStep([orders]);

        await user.clear(nameInput());
        await user.type(nameInput(), "payments");
        await user.clear(screen.getByTestId("existingQueueName"));
        await user.type(screen.getByTestId("existingQueueName"), "ops/payments");

        expect(within(items()[0]).getByText("payments")).toBeInTheDocument();
        expect(within(items()[0]).getByText("ops/payments")).toBeInTheDocument();
    });

    test("Create Event Rule adds an untitled rule at the top, selects it and asks for an address", async () => {
        const user = userEvent.setup();
        renderStep([orders]);

        await user.click(screen.getByTestId("createEventRule"));

        expect(items()).toHaveLength(2);
        expect(within(items()[0]).getByText("Untitled Event Rule")).toBeInTheDocument();
        expect(within(items()[0]).getByText("Insert queue or topic address")).toBeInTheDocument();
        expect(items()[0]).toHaveAttribute("data-selected", "true");
        expect(nameInput()).toHaveValue("");
    });

    test("search narrows the list by name or address and says so when nothing matches", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds, topicsRule]);

        await user.type(screen.getByPlaceholderText("Search"), "ops/ref");
        expect(items()).toHaveLength(1);
        expect(within(items()[0]).getByText("refunds")).toBeInTheDocument();

        await user.clear(screen.getByPlaceholderText("Search"));
        await user.type(screen.getByPlaceholderText("Search"), "INVENTORY");
        expect(items()).toHaveLength(1);

        await user.clear(screen.getByPlaceholderText("Search"));
        await user.type(screen.getByPlaceholderText("Search"), "zzz");
        expect(screen.getByText("No event rules match your search.")).toBeInTheDocument();
    });

    test("the panel collapses out of the way and opens again", async () => {
        const user = userEvent.setup();
        renderStep([orders]);

        await user.click(screen.getByTestId("collapseEventRules"));
        expect(screen.queryByTestId("eventRuleList")).not.toBeInTheDocument();
        expect(nameInput()).toHaveValue("orders");

        await user.click(screen.getByTestId("expandEventRules"));
        expect(screen.getByTestId("eventRuleList")).toBeInTheDocument();
    });
});

describe("EventRulesStep clone and delete", () => {
    test("Clone adds a copy with a unique name and an empty queue at the top and selects it", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds]);

        await user.click(screen.getByRole("button", { name: "Actions for orders" }));
        await user.click(await screen.findByText("Clone"));

        expect(items()).toHaveLength(3);
        expect(within(items()[0]).getByText("orders_copy")).toBeInTheDocument();
        expect(nameInput()).toHaveValue("orders_copy");
        expect(screen.getByTestId("existingQueueName")).toHaveValue("");
    });

    test("Delete asks first, and cancelling keeps the rule", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds]);

        await user.click(screen.getByRole("button", { name: "Actions for refunds" }));
        await user.click(await screen.findByText("Delete"));
        expect(await screen.findByText('Are you sure you want to delete the rule "refunds"?')).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Cancel" }));

        expect(items()).toHaveLength(2);
    });

    test("confirming Delete removes the rule and selects the one that is left", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds]);

        await user.click(screen.getByRole("button", { name: "Actions for orders" }));
        await user.click(await screen.findByText("Delete"));
        await user.click(await screen.findByTestId("dialogConfirmButton"));

        await waitFor(() => expect(items()).toHaveLength(1));
        expect(nameInput()).toHaveValue("refunds");
    });

    test("the last rule cannot be deleted", async () => {
        const user = userEvent.setup();
        renderStep([orders]);

        await user.click(screen.getByRole("button", { name: "Actions for orders" }));

        expect(await screen.findByRole("menuitem", { name: "Delete" })).toHaveAttribute("aria-disabled", "true");
    });
});

describe("EventRulesStep checking the rules", () => {
    test("a rule with errors is marked, selected and shows its errors, and the others are left alone", async () => {
        const user = userEvent.setup();
        renderStep([orders, { ...refunds, name: "" }]);

        await user.click(screen.getByRole("button", { name: "check rules" }));

        expect(within(itemFor("Untitled Event Rule")).getByLabelText("This event rule has validation errors")).toBeInTheDocument();
        expect(within(itemFor("orders")).queryByLabelText("This event rule has validation errors")).not.toBeInTheDocument();
        expect(itemFor("Untitled Event Rule")).toHaveAttribute("data-selected", "true");
        expect(await screen.findByText("Name is required")).toBeInTheDocument();
    });

    test("hovering the mark says which fields to correct", async () => {
        const user = userEvent.setup();
        renderStep([{ ...orders, name: "", promptTemplate: "" }]);
        await user.click(screen.getByRole("button", { name: "check rules" }));

        await user.hover(screen.getByTestId("eventRuleProblem"));

        expect(await screen.findByRole("tooltip", {}, { timeout: 3000 })).toHaveTextContent("Please correct: Name, Additional Instructions.");
    });

    test("the mark disappears once the rule is fixed", async () => {
        const user = userEvent.setup();
        renderStep([{ ...orders, name: "" }]);
        await user.click(screen.getByRole("button", { name: "check rules" }));
        expect(screen.getByLabelText("This event rule has validation errors")).toBeInTheDocument();

        await user.type(nameInput(), "orders");

        await waitFor(() => expect(screen.queryByLabelText("This event rule has validation errors")).not.toBeInTheDocument());
    });
});

describe("EventRulesStep when viewing", () => {
    test("has no Create Event Rule and no row menus, shows read-only fields and still lets you pick a rule", async () => {
        const user = userEvent.setup();
        renderStep([orders, refunds], true);

        expect(screen.queryByTestId("createEventRule")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
        expect(nameInput()).toHaveAttribute("readonly");

        await selectRule(user, "refunds");
        expect(nameInput()).toHaveValue("refunds");
    });
});
