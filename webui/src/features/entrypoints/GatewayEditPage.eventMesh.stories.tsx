// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";

import { GatewayEditPage } from "@/features/entrypoints/GatewayEditPage";

import { mockGateways, mockGatewaySchemas } from "@/testing/data";
import { mockEntrypointV2, savedEntrypointV2, toEntrypointV2 } from "@/testing/data/entrypointsV2";
import { withDefaults } from "@/testing/helpers";
import type { Gateway } from "@/types";

const handlersEdit = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-6", () => HttpResponse.json({ data: mockEntrypointV2("gateway-6") })),
    http.patch("*/api/v2/platform/entrypoints/gateway-6", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-6", await request.json()) }))
);
const handlersNew = withDefaults(http.post("*/api/v2/platform/entrypoints", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-new", await request.json()) })));

const handlersTestConnection = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test", () => {
        const testGateway: Gateway = {
            id: "gateway-test",
            name: "Test Connection Gateway",
            description: "Gateway with pre-filled test credentials",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://broker.example.test:55443",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: true,
                message: "Connection established and authenticated successfully",
            },
        });
    })
);

const handlersTestConnectionBadCredentials = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-bad", () => {
        const testGateway: Gateway = {
            id: "gateway-test-bad",
            name: "Test Connection Gateway - Bad Credentials",
            description: "Gateway with bad test credentials",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://broker.example.test:55443",
                broker_vpn: "example-vpn",
                broker_username: "bad-username",
                broker_password: "bad-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-bad", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-bad", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Authentication failed - invalid username or password",
            },
        });
    })
);

const handlersTestConnectionBadVpn = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-bad-vpn", () => {
        const testGateway: Gateway = {
            id: "gateway-test-bad-vpn",
            name: "Test Connection Gateway - Bad VPN",
            description: "Gateway with bad VPN name",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://broker.example.test:55443",
                broker_vpn: "bad-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-bad-vpn", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-bad-vpn", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Invalid Message VPN",
            },
        });
    })
);

const handlersTestConnectionBadUrl = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-bad-url", () => {
        const testGateway: Gateway = {
            id: "gateway-test-bad-url",
            name: "Test Connection Gateway - Bad URL",
            description: "Gateway with bad URL",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "badurl",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-bad-url", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-bad-url", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Host resolution failed - check broker URL",
            },
        });
    })
);

const handlersTestConnectionTimeout = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-timeout", () => {
        const testGateway: Gateway = {
            id: "gateway-test-timeout",
            name: "Test Connection Gateway - Timeout",
            description: "Gateway for connection timeout testing",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://unreachable-broker.com:55443",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-timeout", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-timeout", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Connection timeout - broker may be unreachable",
            },
        });
    })
);

const handlersTestConnectionRefused = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-refused", () => {
        const testGateway: Gateway = {
            id: "gateway-test-refused",
            name: "Test Connection Gateway - Refused",
            description: "Gateway for connection refused testing",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://blocked-broker.com:55443",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-refused", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-refused", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Connection refused by broker",
            },
        });
    })
);

const handlersTestConnectionSSLError = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-ssl", () => {
        const testGateway: Gateway = {
            id: "gateway-test-ssl",
            name: "Test Connection Gateway - SSL Error",
            description: "Gateway for SSL/TLS error testing",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://ssl-error-broker.com:55443",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-ssl", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-ssl", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "TLS/SSL connection failed",
            },
        });
    })
);

const handlersTestConnectionFailed = withDefaults(
    http.get("*/api/v2/platform/entrypoints/gateway-test-failed", () => {
        const testGateway: Gateway = {
            id: "gateway-test-failed",
            name: "Test Connection Gateway - Failed",
            description: "Gateway for failed connection state testing",
            type: "event_mesh",
            namespace: "default",
            values: {
                broker_url: "tcps://failed-state-broker.com:55443",
                broker_vpn: "example-vpn",
                broker_username: "example-client",
                broker_password: "example-password",
                event_rules: [],
            },
            deploymentStatus: "not_deployed",
            createdBy: "test@example.com",
            updatedBy: "test@example.com",
            createdAt: "2024-01-01T00:00:00Z",
            updatedAt: "2024-01-01T00:00:00Z",
        };
        return HttpResponse.json({ data: toEntrypointV2(testGateway) });
    }),
    http.patch("*/api/v2/platform/entrypoints/gateway-test-failed", async ({ request }) => HttpResponse.json({ data: savedEntrypointV2("gateway-test-failed", await request.json()) })),
    http.put("*/api/v2/platform/entrypoints/testConnection", () => {
        return HttpResponse.json({
            data: {
                success: false,
                message: "Failed to establish connection to broker",
            },
        });
    })
);

const newEntrypointContext = {
    useLoaderData: () => {
        const hash = window.location.hash;
        if (!hash.includes("?type=event_mesh")) {
            window.location.hash = hash.includes("?") ? hash + "&type=event_mesh" : hash + "?type=event_mesh";
        }
        return { isNew: true };
    },
    gatewaySchemas: mockGatewaySchemas,
    navigate: (path: string) => {
        alert(`Navigate to: ${path}`);
    },
    addNotification: (message: string) => {
        alert(`Notification: ${message}`);
    },
};

const editEntrypointContext = {
    useLoaderData: () => ({ gatewayId: "gateway-6", isNew: false }),
    gatewaySchemas: mockGatewaySchemas,
    navigate: (path: string) => {
        alert(`Navigate to: ${path}`);
    },
    addNotification: (message: string) => {
        alert(`Notification: ${message}`);
    },
};

type Canvas = ReturnType<typeof within>;

const fillNameAndDescription = async (canvas: Canvas) => {
    const [nameInput, descriptionInput] = await canvas.findAllByRole("textbox");
    await userEvent.type(nameInput, "Orders Entrypoint");
    await userEvent.type(descriptionInput, "Routes order events to agents.");
};

const continueToEventRules = async (canvas: Canvas) => {
    await userEvent.click(await canvas.findByTestId("wizardNext"));
    await canvas.findByTestId("eventRulesStep");
};

const meta = {
    title: "Entrypoints/GatewayEditPage/Event Mesh",
    component: GatewayEditPage,
    parameters: {
        docs: {
            description: {
                component: "The gateway edit page component for creating and editing Event Mesh gateway configurations.",
            },
        },
    },
} satisfies Meta<typeof GatewayEditPage>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
    parameters: {
        msw: {
            handlers: handlersNew,
        },
        chatContext: newEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        expect(canvas.getByText("Entrypoints")).toBeInTheDocument();

        const steps = within(canvas.getByTestId("entrypointWizardSteps"));
        expect(steps.getByText("Event Broker Credentials")).toBeInTheDocument();
        expect(steps.getByText("Event Rules")).toBeInTheDocument();
        expect(steps.getByText("Summary")).toBeInTheDocument();
        expect(canvas.getByTestId("entrypointStepHeading")).toHaveTextContent("Event Broker Credentials");

        expect(canvas.getByText("Type")).toBeInTheDocument();

        expect(canvas.getByText("Entrypoint Name")).toBeInTheDocument();
        expect(canvas.getByText("Description")).toBeInTheDocument();

        expect(canvas.getByText("Entrypoint Configuration")).toBeInTheDocument();

        await canvas.findByText("Data Plane Broker URL");
        expect(canvas.getByText("VPN Name")).toBeInTheDocument();
        expect(canvas.getByText("Username")).toBeInTheDocument();
        expect(canvas.getByText("Password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByText("Test Connection");
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeDisabled();

        expect(canvas.getByTestId("wizardNext")).toHaveTextContent("Next: Event Rules");
        expect(canvas.queryByTestId("wizardBack")).not.toBeInTheDocument();
        expect(canvas.queryByRole("button", { name: /Add Rule/i })).not.toBeInTheDocument();
    },
};

export const TestConnectionSuccess: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnection,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://broker.example.test:55443");

        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const successBanner = await canvas.findByText("Connection established and authenticated successfully");
        expect(successBanner).toBeInTheDocument();
    },
};

export const TestConnectionBadUsernameOrPassword: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionBadCredentials,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-bad", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://broker.example.test:55443");

        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("bad-username")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("bad-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Authentication failed - invalid username or password");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionBadVpn: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionBadVpn,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-bad-vpn", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://broker.example.test:55443");

        expect(canvas.getByDisplayValue("bad-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Invalid Message VPN");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionBadURL: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionBadUrl,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-bad-url", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("badurl");

        expect(canvas.getByDisplayValue("badurl")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Host resolution failed - check broker URL");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionTimeout: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionTimeout,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-timeout", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://unreachable-broker.com:55443");

        expect(canvas.getByDisplayValue("tcps://unreachable-broker.com:55443")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Connection timeout - broker may be unreachable");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionRefused: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionRefused,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-refused", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://blocked-broker.com:55443");

        expect(canvas.getByDisplayValue("tcps://blocked-broker.com:55443")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Connection refused by broker");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionSSLTLSError: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionSSLError,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-ssl", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://ssl-error-broker.com:55443");

        expect(canvas.getByDisplayValue("tcps://ssl-error-broker.com:55443")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("TLS/SSL connection failed");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const TestConnectionFailed: Story = {
    parameters: {
        msw: {
            handlers: handlersTestConnectionFailed,
        },
        chatContext: {
            useLoaderData: () => ({ gatewayId: "gateway-test-failed", isNew: false }),
            gatewaySchemas: mockGatewaySchemas,
            navigate: (path: string) => {
                alert(`Navigate to: ${path}`);
            },
            addNotification: (message: string) => {
                alert(`Notification: ${message}`);
            },
        },
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await canvas.findByDisplayValue("tcps://failed-state-broker.com:55443");

        expect(canvas.getByDisplayValue("tcps://failed-state-broker.com:55443")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-vpn")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-client")).toBeInTheDocument();
        expect(canvas.getByDisplayValue("example-password")).toBeInTheDocument();

        const testConnectionButton = await canvas.findByRole("button", { name: "Test Connection" });
        expect(testConnectionButton).toBeInTheDocument();
        expect(testConnectionButton).toBeEnabled();

        await testConnectionButton.click();

        const errorBanner = await canvas.findByText("Failed to establish connection to broker");
        expect(errorBanner).toBeInTheDocument();
    },
};

export const Edit: Story = {
    parameters: {
        msw: {
            handlers: handlersEdit,
        },
        chatContext: editEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        expect(canvas.getByText("Entrypoints")).toBeInTheDocument();

        const gateway = mockGateways.find(g => g.id === "gateway-6")!;
        const textBoxes = await canvas.findAllByRole("textbox");

        const nameInput = textBoxes[0] as HTMLInputElement;
        expect(nameInput.value).toBe(gateway.name);

        const descriptionInput = textBoxes[1] as HTMLInputElement;
        expect(descriptionInput.value).toBe(gateway.description);

        await continueToEventRules(canvas);

        expect(await canvas.findByText("order_processor")).toBeInTheDocument();
        expect(canvas.getByText("inventory_handler")).toBeInTheDocument();
    },
};

export const AddEventRule: Story = {
    parameters: {
        msw: {
            handlers: handlersNew,
        },
        chatContext: newEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await fillNameAndDescription(canvas);
        await continueToEventRules(canvas);
        const before = canvas.getAllByTestId("eventRuleItem").length;
        expect(canvas.queryByText("Untitled Event Rule")).not.toBeInTheDocument();

        await userEvent.click(canvas.getByTestId("createEventRule"));

        expect(canvas.getAllByTestId("eventRuleItem")).toHaveLength(before + 1);
        expect(canvas.getByText("Untitled Event Rule")).toBeInTheDocument();
    },
};

export const AddEventRuleWithValidation: Story = {
    parameters: {
        msw: {
            handlers: handlersNew,
        },
        chatContext: newEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await fillNameAndDescription(canvas);
        await continueToEventRules(canvas);
        await userEvent.click(canvas.getByTestId("createEventRule"));

        await userEvent.click(canvas.getByTestId("wizardNext"));

        expect(await canvas.findByText("Name is required")).toBeInTheDocument();
        expect(canvas.queryByTestId("entrypointSummary")).not.toBeInTheDocument();
    },
};

export const EditEventRule: Story = {
    parameters: {
        msw: {
            handlers: handlersEdit,
        },
        chatContext: editEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await continueToEventRules(canvas);

        expect(await canvas.findByDisplayValue("order_processor")).toBeInTheDocument();

        await userEvent.click(canvas.getByText("inventory_handler"));

        expect(await canvas.findByDisplayValue("inventory_handler")).toBeInTheDocument();
    },
};

export const CloneEventRule: Story = {
    parameters: {
        msw: {
            handlers: handlersEdit,
        },
        chatContext: editEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await continueToEventRules(canvas);
        const before = canvas.getAllByTestId("eventRuleItem").length;

        await userEvent.click(await canvas.findByRole("button", { name: "Actions for order_processor" }));
        await userEvent.click(await screen.findByText("Clone"));

        expect(await canvas.findByDisplayValue("order_processor_copy")).toBeInTheDocument();
        expect(canvas.getAllByTestId("eventRuleItem")).toHaveLength(before + 1);
    },
};

export const DeleteEventRule: Story = {
    parameters: {
        msw: {
            handlers: handlersEdit,
        },
        chatContext: editEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await continueToEventRules(canvas);
        const before = canvas.getAllByTestId("eventRuleItem").length;

        await userEvent.click(await canvas.findByRole("button", { name: "Actions for inventory_handler" }));
        await userEvent.click(await screen.findByText("Delete"));

        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByText(/inventory_handler/i)).toBeInTheDocument();

        await userEvent.click(within(dialog).getByTestId("dialogConfirmButton"));

        await waitFor(() => expect(canvas.getAllByTestId("eventRuleItem")).toHaveLength(before - 1));
        expect(canvas.queryByText("inventory_handler")).not.toBeInTheDocument();
    },
};

export const ValidationEmptySubmit: Story = {
    parameters: {
        msw: {
            handlers: handlersNew,
        },
        chatContext: newEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        await userEvent.click(await canvas.findByTestId("wizardNext"));

        expect(await canvas.findByText("Name must be at least 3 characters")).toBeInTheDocument();
        expect(await canvas.findByText("Description must be at least 10 characters")).toBeInTheDocument();
        expect(canvas.queryByTestId("eventRulesStep")).not.toBeInTheDocument();
    },
};

export const EditVisibleErrorShowsInlineNotBanner: Story = {
    parameters: {
        msw: {
            handlers: handlersEdit,
        },
        chatContext: editEntrypointContext,
    },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);

        await canvas.findByText("Event Mesh");

        const textBoxes = await canvas.findAllByRole("textbox");
        const nameInput = textBoxes[0] as HTMLInputElement;
        await userEvent.clear(nameInput);
        await userEvent.click(canvas.getByTestId("wizardNext"));

        await canvas.findByText("Name must be at least 3 characters");
        expect(canvas.queryByTestId("messageBanner")).not.toBeInTheDocument();
    },
};
