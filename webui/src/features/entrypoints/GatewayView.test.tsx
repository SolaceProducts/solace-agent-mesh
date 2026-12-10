// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import { fireEvent, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway, GatewaySchema } from "@/types";

import { GatewayView } from "./GatewayView";

vi.mock("./hooks", async importOriginal => {
    const actual = await importOriginal<typeof import("./hooks")>();
    return {
        ...actual,
        useAgentOptions: () => [],
        useWorkflowOptions: () => ({ options: [], isError: false }),
        useSystemUserOptions: () => ({ accounts: [], isError: false }),
    };
});

const baseGateway: Gateway = {
    id: "gw-1",
    name: "Test Gateway",
    description: "A test gateway",
    type: "mcp",
    deploymentStatus: "deployed",
    runtimeStatus: { status: "running" },
    syncStatus: "in_sync",
    values: {},
    createdBy: "user@example.com",
    updatedBy: "user@example.com",
    createdAt: "2024-01-01T00:00:00.000+00:00",
    updatedAt: "2024-01-01T00:00:00.000+00:00",
};

const baseSchema: GatewaySchema = {
    type: "mcp",
    name: "MCP Gateway",
    description: "",
    schema: {},
    yamlTemplatePath: "",
    requiredEnvVars: [],
};

const baseNetworkingDetails = {
    dnsName: "",
    port: 0,
    backendPort: 0,
    url: "/gw/test-gw",
    apiPaths: [],
};

describe("NetworkingDetailsContent (via GatewayView)", () => {
    test("renders a resolved full URL for a non-teams gateway", () => {
        renderWithProviders(<GatewayView gateway={baseGateway} schemaInfo={baseSchema} networkingInfo={{ networkingDetails: baseNetworkingDetails, isLoading: false, error: null }} />);
        expect(screen.getByText(`${window.location.origin}/gw/test-gw`)).toBeInTheDocument();
    });

    test("renders the Teams webhook URL section for a teams gateway", () => {
        const gateway = { ...baseGateway, type: "teams" };
        const networkingDetails = { ...baseNetworkingDetails, url: "/gw/teams-gw" };
        renderWithProviders(<GatewayView gateway={gateway} schemaInfo={baseSchema} networkingInfo={{ networkingDetails, isLoading: false, error: null }} />);
        expect(screen.getByText(`${window.location.origin}/gw/teams-gw/api/messages`)).toBeInTheDocument();
    });

    test("renders an error banner when networking has an error", () => {
        renderWithProviders(<GatewayView gateway={baseGateway} schemaInfo={baseSchema} networkingInfo={{ networkingDetails: null, isLoading: false, error: "Failed to load" }} />);
        expect(screen.getByText("Failed to load")).toBeInTheDocument();
    });

    test("renders a loading indicator while networking is loading", () => {
        renderWithProviders(<GatewayView gateway={baseGateway} schemaInfo={baseSchema} networkingInfo={{ networkingDetails: null, isLoading: true, error: null }} />);
        expect(screen.getByText("Loading...")).toBeInTheDocument();
    });
});

describe("configuration fields (via GatewayView)", () => {
    test("lists the fields in the order the edit form shows them, not alphabetically by key", () => {
        const schemaInfo: GatewaySchema = {
            ...baseSchema,
            type: "slack",
            schema: {
                app_token: { label: "App-Level Token", type: "password", required: true, order: 3 },
                bot_token: { label: "Bot Token", type: "password", required: true, order: 2 },
                default_agent_name: { label: "Default Agent", type: "string", required: false, order: 1 },
            },
        };
        renderWithProviders(<GatewayView gateway={{ ...baseGateway, type: "slack" }} schemaInfo={schemaInfo} networkingInfo={{ networkingDetails: baseNetworkingDetails, isLoading: false, error: null }} />);

        const [agent, bot, app] = ["Default Agent", "Bot Token", "App-Level Token"].map(label => screen.getByText(label));
        expect(agent.compareDocumentPosition(bot) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(bot.compareDocumentPosition(app) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    });

    test("leaves out Run As while a default user identity takes its place, as the edit form does", () => {
        const schemaInfo: GatewaySchema = {
            ...baseSchema,
            schema: {
                defaultUserIdentity: { label: "Default user identity", type: "string", order: 1 },
                runAs: { label: "Run As Service Account", type: "system_user_select", order: 2 },
            },
        };
        const view = (values: Record<string, unknown>) => <GatewayView gateway={{ ...baseGateway, values }} schemaInfo={schemaInfo} networkingInfo={{ networkingDetails: baseNetworkingDetails, isLoading: false, error: null }} />;
        const { unmount } = renderWithProviders(view({ defaultUserIdentity: "billing-bot", runAs: "support-bot" }));
        expect(screen.queryByText("Run As Service Account")).not.toBeInTheDocument();
        unmount();

        renderWithProviders(view({ defaultUserIdentity: "", runAs: "support-bot" }));
        expect(screen.getByText("Run As Service Account")).toBeInTheDocument();
    });

    test("shows Run As on an entrypoint type that never reads a default user identity", () => {
        const schemaInfo: GatewaySchema = { ...baseSchema, type: "webhook", schema: { runAs: { label: "Run As Service Account", type: "system_user_select", order: 1 } } };
        renderWithProviders(
            <GatewayView
                gateway={{ ...baseGateway, type: "webhook", values: { defaultUserIdentity: "stray", runAs: "support-bot" } }}
                schemaInfo={schemaInfo}
                networkingInfo={{ networkingDetails: baseNetworkingDetails, isLoading: false, error: null }}
            />
        );
        expect(screen.getByText("Run As Service Account")).toBeInTheDocument();
    });
});

describe("Google Chat webhook URL (via GatewayView)", () => {
    afterEach(() => vi.unstubAllGlobals());

    const googleChatSchema: GatewaySchema = {
        ...baseSchema,
        type: "google_chat",
        schema: {
            delivery: { label: "Delivery", type: "string", required: false, order: 1 },
        },
    };
    const googleChatGateway: Gateway = { ...baseGateway, type: "google_chat", slug: "hr-assistant", values: { delivery: "https", endpoint_url: "" } };

    const renderGoogleChat = (overrides: Partial<Gateway> = {}, addNotification = vi.fn()) =>
        renderWithProviders(<GatewayView gateway={{ ...googleChatGateway, ...overrides }} schemaInfo={googleChatSchema} addNotification={addNotification} />, {
            configContextValues: { googleChatEndpointBase: "https://sam.example.com" },
        });

    test("shows the derived webhook URL instead of an empty override row", () => {
        renderGoogleChat();
        expect(screen.getByText("Webhook URL")).toBeInTheDocument();
        expect(screen.getByText("https://sam.example.com/gw/hr-assistant/events")).toBeInTheDocument();
        expect(screen.queryByText("—")).not.toBeInTheDocument();
    });

    test("shows the override when one is set", () => {
        renderGoogleChat({ values: { delivery: "https", endpoint_url: "https://tunnel.example.com/gw/hr-assistant/events" } });
        expect(screen.getByText("https://tunnel.example.com/gw/hr-assistant/events")).toBeInTheDocument();
    });

    test("shows no webhook URL when events arrive over Pub/Sub", () => {
        renderGoogleChat({ values: { delivery: "pubsub" } });
        expect(screen.queryByText("Webhook URL")).not.toBeInTheDocument();
    });

    test("copying the webhook URL confirms with a notification", async () => {
        const writeText = vi.fn().mockResolvedValue(undefined);
        vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
        const addNotification = vi.fn();
        renderGoogleChat({}, addNotification);

        fireEvent.click(screen.getByTitle("Copy URL"));

        await waitFor(() => expect(addNotification).toHaveBeenCalledWith("Webhook URL copied to clipboard", "success"));
        expect(writeText).toHaveBeenCalledWith("https://sam.example.com/gw/hr-assistant/events");
    });
});
