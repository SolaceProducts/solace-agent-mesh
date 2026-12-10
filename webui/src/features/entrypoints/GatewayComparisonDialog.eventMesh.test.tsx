// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { screen, within } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import { eventMeshGateway, eventMeshSchema, queueEventRule } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway } from "@/types";

import { GatewayConfigurationRenderer } from "./common";
import { GatewayComparisonDialog } from "./GatewayComparisonDialog";
import type { AgentOption } from "./hooks";

expect.extend(matchers);

const agents: AgentOption[] = [{ name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" }];

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => agents,
    useWorkflowOptions: () => ({ options: [], isError: false }),
    useGatewayDeployment: () => ({ deploy: vi.fn(), error: null, setError: vi.fn(), isLoading: false }),
}));

vi.mock("@/api/gateways", async importActual => ({
    ...(await importActual<typeof import("@/api/gateways")>()),
    useGateways: () => ({ refetch: vi.fn() }),
}));

const orders = queueEventRule("orders", "ops/orders");
const refunds = queueEventRule("refunds", "ops/refunds");

describe("Preview and Deploy dialog for an Event Mesh entrypoint", () => {
    test("lists the rules being deployed and the rules that are deployed now", () => {
        const draft = eventMeshGateway("gw-1", [orders, refunds]);
        const deployed = { ...draft, deployed: { ...eventMeshGateway("gw-1", [orders]), deployedAt: "2026-12-01T00:00:00Z", deployedBy: "someone" } } as Gateway;

        renderWithProviders(<GatewayComparisonDialog open deployedGateway={deployed} draftGateway={draft} schemaInfo={eventMeshSchema} onClose={vi.fn()} />);

        const dialog = within(screen.getByRole("dialog"));
        expect(dialog.getAllByText("orders")).toHaveLength(2);
        expect(dialog.getAllByText("refunds")).toHaveLength(1);
    });
});

describe("GatewayConfigurationRenderer for event rules", () => {
    test("says so when the entrypoint has no rules", () => {
        renderWithProviders(<GatewayConfigurationRenderer schemaInfo={eventMeshSchema} values={{ event_rules: [] }} />);

        expect(screen.getByText("No event rules configured")).toBeInTheDocument();
    });
});

describe("Preview and Deploy dialog field visibility", () => {
    test("leaves out a field whose display condition does not hold, such as MCP Run As with OAuth on", () => {
        const mcpSchema = {
            type: "mcp",
            name: "MCP",
            description: "",
            requiredEnvVars: [],
            schema: {
                enableAuth: { type: "select", label: "Enable OAuth", default: "true", options: [{ value: "true", label: "On" }] },
                runAs: { type: "system_user_select", label: "Run As Service Account", conditionalDisplay: { enableAuth: "false" } },
            },
        };
        const draft = { id: "gw-2", name: "Billing tools", type: "mcp", values: { enableAuth: "true" } } as unknown as Gateway;

        renderWithProviders(<GatewayComparisonDialog open deployedGateway={draft} draftGateway={draft} schemaInfo={mcpSchema as never} onClose={vi.fn()} />);

        const dialog = within(screen.getByRole("dialog"));
        expect(dialog.getAllByText("Enable OAuth").length).toBeGreaterThan(0);
        expect(dialog.queryByText("Run As Service Account")).not.toBeInTheDocument();
    });
});
