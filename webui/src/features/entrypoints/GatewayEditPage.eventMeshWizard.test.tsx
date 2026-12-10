// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { useLoaderData } from "react-router-dom";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { gatewaysApi } from "@/api/gateways";

import { CAPABILITIES, type Capability } from "@/providers/contexts/UserContext";

import { eventMeshGateway, eventMeshSchema, queueEventRule, topicsEventRule } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway } from "@/types";

import { GatewayEditPage } from "./GatewayEditPage";
import type { AgentOption } from "./hooks";

expect.extend(matchers);

const agents: AgentOption[] = [{ name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" }];

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => agents,
}));

vi.mock("@/api/capabilities", async importActual => ({
    ...(await importActual<typeof import("@/api/capabilities")>()),
    useCapabilities: () => ({ data: [] }),
    findGatewayBadge: () => null,
}));

const { setBlockingEnabled } = vi.hoisted(() => ({ setBlockingEnabled: vi.fn() }));

vi.mock("@/common/dialogs", async importOriginal => ({
    ...(await importOriginal<typeof import("@/common/dialogs")>()),
    useNavigationBlocker: () => ({ NavigationBlocker: () => null, allowNavigation: (fn: () => void) => fn(), setBlockingEnabled }),
}));

const storedGateway = eventMeshGateway("gw-1", [queueEventRule("orders", "ops/orders")]);

const held = new Set<string>([CAPABILITIES.createGateways, CAPABILITIES.updateGateways, CAPABILITIES.deployGateways]);

const renderPage = (isNew: boolean, capabilities: ReadonlySet<string> = held, stored: Gateway = storedGateway) => {
    window.location.hash = isNew ? "#/entrypoints/new?type=event_mesh" : "#/entrypoints/gw-1/edit";
    vi.spyOn(gatewaysApi, "get").mockResolvedValue(stored);
    vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: true, message: "" });
    const save = vi.spyOn(gatewaysApi, "save").mockResolvedValue({ ...stored, deploymentStatus: "not_deployed" });
    const { unmount } = renderWithProviders(<GatewayEditPage />, {
        chatContextValues: {
            gatewaySchemas: [eventMeshSchema],
            useLoaderData: (() => ({ gatewayId: isNew ? undefined : "gw-1", isNew })) as unknown as typeof useLoaderData,
        },
        userContextValues: { userHasCapability: (capability: Capability) => capabilities.has(capability) },
    });
    return Object.assign(save, { unmount });
};

const input = (name: string) => document.querySelector<HTMLInputElement | HTMLTextAreaElement>(`[name="${name}"]`)!;
const stepButton = (step: string) => screen.getByTestId(`wizardStep-${step}`);

const fillBroker = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.type(input("name"), "Orders Entrypoint");
    await user.type(input("description"), "Routes order events to agents.");
};

const fillRule = async (user: ReturnType<typeof userEvent.setup>) => {
    await user.type(screen.getByTestId("eventRuleName"), "orders");
    await user.type(screen.getByTestId("existingQueueName"), "ops/orders");
    const [, successOutput, errorOutput] = screen.getAllByRole("checkbox");
    await user.click(successOutput);
    await user.click(errorOutput);
};

describe("GatewayEditPage Event Mesh wizard when creating", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
    });
    afterEach(() => vi.restoreAllMocks());

    test("opens on Event Broker Credentials with Next and Cancel, and no Back or rules", async () => {
        renderPage(true);

        expect(await screen.findByTestId("wizardNext")).toHaveTextContent("Next: Event Rules");
        expect(screen.getByTestId("gatewayCancel")).toBeInTheDocument();
        expect(screen.queryByTestId("wizardBack")).not.toBeInTheDocument();
        expect(screen.getByTestId("entrypointStepHeading")).toHaveTextContent("Event Broker Credentials");
        expect(screen.getByText("Entrypoint Name")).toBeInTheDocument();
        expect(input("name")).toBeInTheDocument();
        expect(input("values.broker_url")).toBeInTheDocument();
        expect(screen.queryByTestId("eventRulesStep")).not.toBeInTheDocument();
        expect(screen.queryByTestId("saveGatewayButton")).not.toBeInTheDocument();
    });

    test("Next is blocked until the name and description are filled in", async () => {
        const user = userEvent.setup();
        renderPage(true);

        await user.click(await screen.findByTestId("wizardNext"));

        expect(screen.queryByTestId("eventRulesStep")).not.toBeInTheDocument();
        expect(input("name")).toBeInTheDocument();
        expect(await screen.findByText("Name must be at least 3 characters")).toBeInTheDocument();
        expect(screen.getByText("Description must be at least 10 characters")).toBeInTheDocument();

        await fillBroker(user);
        await user.click(screen.getByTestId("wizardNext"));

        expect(await screen.findByTestId("eventRulesStep")).toBeInTheDocument();
        expect(screen.getByTestId("entrypointStepHeading")).toHaveTextContent("Event Rules");
        expect(screen.getByText("Event rules define how agents process incoming events and where they publish responses.")).toBeInTheDocument();
        expect(screen.getByTestId("wizardBack")).toHaveTextContent("Back: Event Broker Credentials");
        expect(screen.getByTestId("wizardNext")).toHaveTextContent("Next: Summary");
    });

    test("Next on Event Rules is blocked while a rule is incomplete, and marks and selects that rule", async () => {
        const user = userEvent.setup();
        renderPage(true);
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));

        await user.click(await screen.findByTestId("wizardNext"));

        expect(screen.queryByTestId("entrypointSummary")).not.toBeInTheDocument();
        expect(await screen.findByLabelText("This event rule has validation errors")).toBeInTheDocument();
        expect(screen.getByText("Name is required")).toBeInTheDocument();
    });

    test("a step you have not reached cannot be opened from the stepper, and one you have can", async () => {
        const user = userEvent.setup();
        renderPage(true);
        await fillBroker(user);

        await user.click(await screen.findByTestId("wizardStep-summary"));
        expect(screen.queryByTestId("entrypointSummary")).not.toBeInTheDocument();
        expect(screen.queryByTestId("eventRulesStep")).not.toBeInTheDocument();

        await user.click(screen.getByTestId("wizardNext"));
        await screen.findByTestId("eventRulesStep");
        expect(stepButton("rules")).toHaveAttribute("aria-selected", "true");
        expect(stepButton("broker")).toHaveAttribute("aria-selected", "false");
        await user.click(stepButton("broker"));
        expect(stepButton("broker")).toHaveAttribute("aria-selected", "true");

        expect(screen.queryByTestId("eventRulesStep")).not.toBeInTheDocument();
        expect(input("name")).toHaveValue("Orders Entrypoint");
    });

    test("going back and forward keeps what was typed in the rule", async () => {
        const user = userEvent.setup();
        renderPage(true);
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await user.type(await screen.findByTestId("eventRuleName"), "orders");

        await user.click(screen.getByTestId("wizardBack"));
        await user.click(await screen.findByTestId("wizardNext"));

        expect(await screen.findByTestId("eventRuleName")).toHaveValue("orders");
    });

    test("fills the three steps and creates the entrypoint from the Summary", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await fillRule(user);
        await user.click(screen.getByTestId("wizardNext"));

        const summary = await screen.findByTestId("entrypointSummary");
        expect(within(summary).getByTestId("entrypointStepHeading")).toHaveTextContent("Summary");
        expect(within(summary).getByTestId("summaryName")).toHaveTextContent("Orders Entrypoint");
        expect(within(summary).getByTestId("summaryDescription")).toHaveTextContent("Routes order events to agents.");
        expect(within(summary).getByTestId("eventRuleEventIn")).toHaveTextContent("ops/orders");
        expect(screen.getByTestId("wizardBack")).toHaveTextContent("Back: Event Rules");
        expect(screen.queryByTestId("wizardNext")).not.toBeInTheDocument();
        expect(screen.getByTestId("saveGatewayButton")).toHaveTextContent("Create Entrypoint");
        expect(screen.getByTestId("createAndDeployGatewayButton")).toHaveTextContent("Create and Deploy");

        await user.click(screen.getByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        const [id, body] = save.mock.calls[0];
        expect(id).toBeUndefined();
        expect(body).toMatchObject({ name: "Orders Entrypoint", type: "event_mesh", deploy: false });
        expect(body.values.event_rules).toEqual([expect.objectContaining({ name: "orders", existingQueueName: "ops/orders", subscriptions: [], targetAgent: "order-agent" })]);
    });
});

describe("GatewayEditPage Event Mesh wizard when the connection test fails", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
    });
    afterEach(() => vi.restoreAllMocks());

    test("saving from the Summary stays there and says why nothing was saved", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: false, message: "Connection refused by the event broker" });
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await fillRule(user);
        await user.click(screen.getByTestId("wizardNext"));
        await screen.findByTestId("entrypointSummary");

        await user.click(screen.getByTestId("saveGatewayButton"));

        expect(await screen.findByTestId("summaryConnectionTestFailed")).toHaveTextContent("Connection refused by the event broker");
        expect(screen.getByTestId("entrypointSummary")).toBeInTheDocument();
        expect(save).not.toHaveBeenCalled();
    });

    test("a test that could not be sent says why and saves nothing", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        vi.spyOn(gatewaysApi, "testConnection").mockRejectedValue(new Error("Network unreachable"));
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await fillRule(user);
        await user.click(screen.getByTestId("wizardNext"));
        await screen.findByTestId("entrypointSummary");

        await user.click(screen.getByTestId("saveGatewayButton"));

        expect(await screen.findByTestId("summaryConnectionTestFailed")).toHaveTextContent("Network unreachable");
        expect(save).not.toHaveBeenCalled();
    });

    describe("on a Summary too long to show it", () => {
        const scrollIntoView = vi.fn();

        beforeEach(() => {
            scrollIntoView.mockClear();
            Object.defineProperty(Element.prototype, "scrollIntoView", { value: scrollIntoView, configurable: true, writable: true });
        });
        afterEach(() => {
            delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView;
        });

        test("the refusal is scrolled into view and focused", async () => {
            const user = userEvent.setup();
            renderPage(true);
            vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: false, message: "Connection refused by the event broker" });
            await fillBroker(user);
            await user.click(await screen.findByTestId("wizardNext"));
            await fillRule(user);
            await user.click(screen.getByTestId("wizardNext"));
            await screen.findByTestId("entrypointSummary");

            await user.click(screen.getByTestId("saveGatewayButton"));

            const refusal = await screen.findByTestId("summaryConnectionTestFailed");
            expect(scrollIntoView).toHaveBeenCalledWith({ block: "nearest" });
            expect(refusal.parentElement).toHaveFocus();
        });
    });
});

describe("GatewayEditPage Event Mesh wizard with repeated clicks", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
    });
    afterEach(() => vi.restoreAllMocks());

    const reachLastRule = async (user: ReturnType<typeof userEvent.setup>) => {
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await fillRule(user);
    };

    test("the second click of a double click on Next does not also press Create on the Summary", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        await reachLastRule(user);

        fireEvent.click(screen.getByTestId("wizardNext"), { detail: 1 });
        const create = await screen.findByTestId("saveGatewayButton");
        fireEvent.click(create, { detail: 2 });
        await act(async () => {});

        expect(screen.getByTestId("entrypointSummary")).toBeInTheDocument();
        expect(gatewaysApi.testConnection).not.toHaveBeenCalled();
        expect(save).not.toHaveBeenCalled();

        await user.click(create);

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
    });

    test("the second click of a double click on Next at Event Broker Credentials does not check the blank rule", async () => {
        const user = userEvent.setup();
        renderPage(true);
        await fillBroker(user);

        fireEvent.click(await screen.findByTestId("wizardNext"), { detail: 1 });
        await screen.findByTestId("eventRulesStep");
        fireEvent.click(screen.getByTestId("wizardNext"), { detail: 2 });
        await act(async () => {});

        expect(screen.queryByTestId("eventRuleBlockedMessage")).not.toBeInTheDocument();
        expect(screen.queryByText("Name is required")).not.toBeInTheDocument();
    });

    test("pressing Create again while the connection is being tested tests and saves once", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        let finishTest!: (outcome: { success: boolean; message: string }) => void;
        vi.spyOn(gatewaysApi, "testConnection").mockReturnValue(new Promise(resolve => (finishTest = resolve)));
        await reachLastRule(user);
        await user.click(screen.getByTestId("wizardNext"));
        const create = await screen.findByTestId("saveGatewayButton");

        fireEvent.click(create);
        fireEvent.click(create);
        await act(async () => finishTest({ success: true, message: "" }));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(gatewaysApi.testConnection).toHaveBeenCalledTimes(1);
    });

    const startSavingFromSummary = async (user: ReturnType<typeof userEvent.setup>) => {
        let finishTest!: (outcome: { success: boolean; message: string }) => void;
        vi.spyOn(gatewaysApi, "testConnection").mockReturnValue(new Promise(resolve => (finishTest = resolve)));
        await reachLastRule(user);
        await user.click(screen.getByTestId("wizardNext"));
        fireEvent.click(await screen.findByTestId("saveGatewayButton"));
        await waitFor(() => expect(screen.getByTestId("saveGatewayButton")).toBeDisabled());
        return (outcome: { success: boolean; message: string }) => act(async () => finishTest(outcome));
    };

    test("Back, Cancel, the steps and both Create buttons wait while the connection is being tested, then work again", async () => {
        const user = userEvent.setup();
        renderPage(true);
        const finishTest = await startSavingFromSummary(user);

        expect(screen.getByTestId("wizardBack")).toBeDisabled();
        expect(screen.getByTestId("gatewayCancel")).toBeDisabled();
        expect(screen.getByTestId("createAndDeployGatewayButton")).toBeDisabled();
        fireEvent.click(stepButton("broker"));
        await act(async () => {});
        expect(screen.getByTestId("entrypointSummary")).toBeInTheDocument();

        await finishTest({ success: false, message: "Connection refused." });

        await waitFor(() => expect(screen.getByTestId("saveGatewayButton")).toBeEnabled());
        expect(screen.getByTestId("wizardBack")).toBeEnabled();
        expect(screen.getByTestId("gatewayCancel")).toBeEnabled();
    });

    test("Create Entrypoint does not turn into Create and Deploy when the other button is clicked during the test", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        const finishTest = await startSavingFromSummary(user);

        fireEvent.click(screen.getByTestId("createAndDeployGatewayButton"));
        await finishTest({ success: true, message: "" });

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1]).toMatchObject({ deploy: false });
    });

    test("leaving the page while the connection is being tested does not create the entrypoint", async () => {
        const user = userEvent.setup();
        const save = renderPage(true);
        const finishTest = await startSavingFromSummary(user);

        save.unmount();
        await finishTest({ success: true, message: "" });

        expect(save).not.toHaveBeenCalled();
    });
});

describe("GatewayEditPage Event Mesh wizard without permission to deploy", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
    });
    afterEach(() => vi.restoreAllMocks());

    test("the Summary offers only Create Entrypoint", async () => {
        const user = userEvent.setup();
        renderPage(true, new Set<string>([CAPABILITIES.createGateways]));
        await fillBroker(user);
        await user.click(await screen.findByTestId("wizardNext"));
        await fillRule(user);
        await user.click(screen.getByTestId("wizardNext"));

        expect(await screen.findByTestId("entrypointSummary")).toBeInTheDocument();
        expect(screen.getByTestId("saveGatewayButton")).toHaveTextContent("Create Entrypoint");
        expect(screen.queryByTestId("createAndDeployGatewayButton")).not.toBeInTheDocument();
    });
});

describe("GatewayEditPage Event Mesh wizard with an entrypoint authored in YAML", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
    });
    afterEach(() => vi.restoreAllMocks());

    test("saving keeps the rule keys and the output keys that the form has no controls for", async () => {
        const user = userEvent.setup();
        const authoredInYaml = eventMeshGateway("gw-1", [
            topicsEventRule("orders", "orders/>", {
                subscriptions: [{ topic: "orders/>", qos: 0 } as never],
                successOutput: { enabled: true, topic: "orders/out", topicType: "static", responseType: "structured", deliveryMode: "guaranteed" } as never,
                responseFormat: "Reply as JSON",
            } as never),
        ]);
        const save = renderPage(false, held, authoredInYaml);

        await user.click(await screen.findByTestId("wizardStep-summary"));
        await user.click(await screen.findByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        const [savedRule] = save.mock.calls[0][1].values.event_rules as Record<string, unknown>[];
        expect(savedRule).toMatchObject({ responseFormat: "Reply as JSON", subscriptions: [{ topic: "orders/>", qos: 0 }], successOutput: { responseType: "structured", deliveryMode: "guaranteed" } });
    });

    const quickBuildLike = { name: "orders", promptTemplate: "{payload}", subscriptions: [{ topic: "orders/>" }], targetAgent: "order-agent" };
    const withUserIdentity = { ...quickBuildLike, defaultUserIdentity: "ops@example.com" };

    test.each([
        { stored: quickBuildLike, saved: quickBuildLike, label: "the rules as they were stored" },
        { stored: { ...withUserIdentity, runAs: "orders-bot" }, saved: withUserIdentity, label: "a rule with a user identity without its unused Run As" },
    ])("clicking through the steps prompts for no unsaved changes, and Save sends $label", async ({ stored, saved }) => {
        const user = userEvent.setup();
        const save = renderPage(false, held, eventMeshGateway("gw-1", [stored as unknown as ReturnType<typeof queueEventRule>]));
        setBlockingEnabled.mockClear();

        await user.click(await screen.findByTestId("wizardNext"));
        await user.click(await screen.findByTestId("wizardNext"));
        await screen.findByTestId("entrypointSummary");
        expect(setBlockingEnabled).not.toHaveBeenCalledWith(true);

        await user.click(screen.getByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1].values.event_rules).toEqual([saved]);
    });

    test("a rule stored with a null Run As saves unchanged when only the entrypoint is edited", async () => {
        const user = userEvent.setup();
        const storedWithNulls = { ...queueEventRule("orders", "ops/orders"), runAs: null } as unknown as ReturnType<typeof queueEventRule>;
        const save = renderPage(false, held, eventMeshGateway("gw-1", [storedWithNulls]));

        await user.type(await screen.findByDisplayValue(storedGateway.description ?? ""), " Updated.");
        await user.click(screen.getByTestId("wizardStep-summary"));
        await user.click(await screen.findByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1].values.event_rules).toEqual([storedWithNulls]);
    });

    test("a workflow rule saved without an agent or instructions can be edited again", async () => {
        const user = userEvent.setup();
        const workflowRule = { ...queueEventRule("route_orders", "ops/orders"), targetWorkflowName: "CompleteOrder" } as Partial<ReturnType<typeof queueEventRule>>;
        delete workflowRule.targetAgent;
        delete workflowRule.promptTemplate;
        renderPage(false, held, eventMeshGateway("gw-1", [workflowRule as ReturnType<typeof queueEventRule>]));

        await user.click(await screen.findByTestId("wizardNext"));
        await user.click(await screen.findByTestId("wizardNext"));

        expect(await screen.findByTestId("entrypointSummary")).toBeInTheDocument();
    });
});

describe("GatewayEditPage Event Mesh wizard when editing", () => {
    beforeEach(() => {
        vi.restoreAllMocks();
        setBlockingEnabled.mockClear();
    });
    afterEach(() => vi.restoreAllMocks());

    test("editing only a rule counts as an unsaved change", async () => {
        const user = userEvent.setup();
        renderPage(false);
        await user.click(await screen.findByTestId("wizardNext"));
        expect(setBlockingEnabled).toHaveBeenLastCalledWith(false);

        await user.type(await screen.findByTestId("eventRuleName"), "_v2");

        await waitFor(() => expect(setBlockingEnabled).toHaveBeenLastCalledWith(true));
    });

    test("every step is open from the start and the Summary offers Save and Save and Deploy", async () => {
        const user = userEvent.setup();
        const save = renderPage(false);
        expect(await screen.findByTestId("wizardNext")).toHaveTextContent("Next: Event Rules");
        expect(input("name")).toHaveValue("Orders Entrypoint");

        await user.click(stepButton("summary"));

        const summary = await screen.findByTestId("entrypointSummary");
        expect(within(summary).getByTestId("summaryName")).toHaveTextContent("Orders Entrypoint");
        expect(screen.getByTestId("saveGatewayButton")).toHaveTextContent("Save");
        expect(screen.getByTestId("saveAndDeployGatewayButton")).toHaveTextContent("Save and Deploy");

        await user.click(screen.getByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][0]).toBe("gw-1");
        expect(save.mock.calls[0][1].values.event_rules).toEqual([expect.objectContaining({ name: "orders", existingQueueName: "ops/orders" })]);
    });

    test("an edit made to a rule reaches the Summary and the save", async () => {
        const user = userEvent.setup();
        const save = renderPage(false);
        await user.click(await screen.findByTestId("wizardNext"));
        const nameField = await screen.findByTestId("eventRuleName");
        await user.clear(nameField);
        await user.type(nameField, "orders_v2");

        await user.click(screen.getByTestId("wizardNext"));
        expect(within(await screen.findByTestId("entrypointSummary")).getByText("orders_v2")).toBeInTheDocument();
        await user.click(screen.getByTestId("saveGatewayButton"));

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1].values.event_rules).toEqual([expect.objectContaining({ name: "orders_v2" })]);
    });

    test("jumping from Event Broker Credentials to the Summary stops at a rule that is not valid", async () => {
        const user = userEvent.setup();
        renderPage(false);
        await user.click(await screen.findByTestId("wizardNext"));
        const nameField = await screen.findByTestId("eventRuleName");
        await user.clear(nameField);
        await user.click(stepButton("broker"));

        await user.click(stepButton("summary"));

        expect(await screen.findByTestId("eventRulesStep")).toBeInTheDocument();
        expect(screen.queryByTestId("entrypointSummary")).not.toBeInTheDocument();
        expect(await screen.findByText("Name is required")).toBeInTheDocument();
    });
});
