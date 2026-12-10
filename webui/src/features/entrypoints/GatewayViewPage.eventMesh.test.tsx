// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { useLoaderData } from "react-router-dom";
import { afterEach, describe, expect, test, vi } from "vitest";

import { gatewaysApi } from "@/api/gateways";

import { eventMeshGateway, eventMeshSchema, queueEventRule } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { GatewayViewPage } from "./GatewayViewPage";
import type { AgentOption } from "./hooks";

expect.extend(matchers);

const agents: AgentOption[] = [{ name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" }];

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => agents,
    useGatewayDeployment: () => ({ deploy: vi.fn(), error: null, setError: vi.fn(), isLoading: false }),
    useGatewayNetworkingDetails: () => ({ networkingDetails: null, isLoading: false, error: null, refetch: vi.fn() }),
}));

vi.mock("@/api/capabilities", async importActual => ({
    ...(await importActual<typeof import("@/api/capabilities")>()),
    useCapabilities: () => ({ data: [] }),
    findGatewayBadge: () => null,
}));

const gateway = eventMeshGateway("gw-1", [queueEventRule("orders", "ops/orders"), queueEventRule("refunds", "ops/refunds")], { broker_password: "secret" });

const renderView = async () => {
    vi.spyOn(gatewaysApi, "get").mockResolvedValue(gateway);
    vi.spyOn(gatewaysApi, "getDeployments").mockResolvedValue([]);
    renderWithProviders(<GatewayViewPage />, {
        chatContextValues: {
            gatewaySchemas: [eventMeshSchema],
            useLoaderData: (() => ({ gatewayId: "gw-1" })) as unknown as typeof useLoaderData,
        },
    });
    await screen.findByTestId("entrypointWizardSteps");
};

describe("GatewayViewPage for an Event Mesh entrypoint", () => {
    afterEach(() => vi.restoreAllMocks());

    test("opens on Event Broker Credentials with the details and the broker settings, and no rules", async () => {
        await renderView();

        expect(screen.getByTestId("entrypointStepHeading")).toHaveTextContent("Event Broker Credentials");
        expect(screen.getByTestId("gatewayDetailName")).toHaveTextContent("Orders Entrypoint");
        expect(screen.getByTestId("gatewayDetailDescription")).toHaveTextContent("Routes order events to agents.");
        expect(screen.getByText("tcps://broker.example.com:55443")).toBeInTheDocument();
        expect(screen.queryByText("secret")).not.toBeInTheDocument();
        expect(screen.queryByTestId("eventRulesStep")).not.toBeInTheDocument();
        expect(screen.getByTestId("wizardNext")).toHaveTextContent("Next: Event Rules");
        expect(screen.queryByTestId("wizardBack")).not.toBeInTheDocument();
        expect(screen.getByTestId("closeButton")).toBeInTheDocument();
    });

    test("Next shows the rules read-only, with no way to add, clone or delete", async () => {
        const user = userEvent.setup();
        await renderView();

        await user.click(screen.getByTestId("wizardNext"));

        expect(screen.getByTestId("eventRulesStep")).toBeInTheDocument();
        expect(screen.getByTestId("entrypointStepHeading")).toHaveTextContent("Event Rules");
        expect(screen.getAllByTestId("eventRuleItem")).toHaveLength(2);
        expect(screen.getByTestId("eventRuleName")).toHaveValue("orders");
        expect(screen.getByTestId("eventRuleName")).toHaveAttribute("readonly");
        expect(screen.queryByTestId("createEventRule")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /Actions for/ })).not.toBeInTheDocument();
    });

    test("every step can be opened straight from the stepper, and the Summary lists the rules", async () => {
        const user = userEvent.setup();
        await renderView();

        await user.click(screen.getByTestId("wizardStep-summary"));

        expect(screen.getByTestId("wizardStep-summary")).toHaveAttribute("aria-selected", "true");
        const summary = screen.getByTestId("entrypointSummary");
        expect(within(summary).getByTestId("summaryName")).toHaveTextContent("Orders Entrypoint");
        expect(
            within(summary)
                .getAllByTestId("eventRuleEventIn")
                .map(row => row.textContent)
        ).toEqual([expect.stringContaining("ops/orders"), expect.stringContaining("ops/refunds")]);
        expect(screen.getByTestId("wizardBack")).toHaveTextContent("Back: Event Rules");
        expect(screen.queryByTestId("wizardNext")).not.toBeInTheDocument();
        expect(screen.getByTestId("closeButton")).toBeInTheDocument();

        await user.click(screen.getByTestId("wizardBack"));
        expect(screen.getByTestId("eventRulesStep")).toBeInTheDocument();
    });

    test("keeps the stepper outside the scrolling content so it stays in view", async () => {
        await renderView();

        expect(screen.getByTestId("entrypointWizardSteps").closest(".overflow-y-auto")).toBeNull();
        expect(screen.getByTestId("gatewayDetailName").closest(".overflow-y-auto")).not.toBeNull();
    });

    test("shows the stepper on Configuration only, not on Deployment History", async () => {
        const user = userEvent.setup();
        await renderView();

        await user.click(screen.getByRole("tab", { name: "Deployment History" }));
        expect(screen.queryByTestId("entrypointWizardSteps")).not.toBeInTheDocument();

        await user.click(screen.getByRole("tab", { name: "Configuration" }));
        expect(await screen.findByTestId("entrypointWizardSteps")).toBeInTheDocument();
    });
});
