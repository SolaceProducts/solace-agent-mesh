// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { useLoaderData } from "react-router-dom";
import { afterEach, describe, expect, test, vi } from "vitest";

import { gatewaysApi } from "@/api/gateways";

import { CAPABILITIES, type Capability } from "@/providers/contexts/UserContext";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { EventRule, Gateway, GatewaySchema } from "@/types";

import { GatewayEditPage } from "./GatewayEditPage";

expect.extend(matchers);

vi.mock("@/api/capabilities", async importActual => ({
    ...(await importActual<typeof import("@/api/capabilities")>()),
    useCapabilities: () => ({ data: [] }),
    findGatewayBadge: () => null,
}));

vi.mock("@/common/dialogs", async importOriginal => ({
    ...(await importOriginal<typeof import("@/common/dialogs")>()),
    useNavigationBlocker: () => ({ NavigationBlocker: () => null, allowNavigation: (fn: () => void) => fn(), setBlockingEnabled: () => {} }),
}));

vi.mock("./hooks/useAgentOptions", async importOriginal => ({
    ...(await importOriginal<typeof import("./hooks/useAgentOptions")>()),
    useAgentOptions: () => [],
}));

const REQUIRED_PLACEHOLDER = "<<__SAM_REQUIRED__>>";

const eventMeshSchema = {
    type: "event_mesh",
    name: "Event Mesh",
    description: "Connect agents to your Solace event brokers",
    yamlTemplatePath: "",
    requiredEnvVars: [],
    schema: {
        broker_url: { type: "string", label: "Host", required: true, order: 1, validation: { pattern: "^(tcp|tcps|ws|wss)://[^\\s]+$", errorMsg: "Must be a valid broker URL" } },
        broker_vpn: { type: "string", label: "Message VPN", required: true, order: 2 },
        broker_username: { type: "string", label: "Client Username", required: true, order: 3 },
        broker_password: { type: "password", label: "Client Password", required: true, secret: true, order: 4 },
        tls_skip_verify: {
            type: "select",
            label: "TLS Certificate Verification",
            order: 5,
            default: "false",
            options: [
                { value: "false", label: "Verify Certificates (Secure)" },
                { value: "true", label: "Skip Verification (Insecure)" },
            ],
        },
        event_rules: { type: "event_rules", label: "Event Rules", required: true, order: 6, default: [], validation: { minItems: 1 } },
    },
} as unknown as GatewaySchema;

const quickBuildRule = {
    name: "inbound_email_handler",
    promptTemplate: "{payload}",
    subscriptions: [{ topic: "acme/email/inbound/>" }],
    targetAgent: "EmailTriageAgent",
} as unknown as EventRule;

const quickBuildEntrypoint = (rule: unknown = quickBuildRule): Gateway => ({
    id: "01a2379f-d1a9-7e9a-8ae6-00c7ad161f1c",
    name: "EmailTriageEntrypoint",
    description: "Event mesh entrypoint EmailTriageEntrypoint",
    type: "event_mesh",
    deploymentStatus: "not_deployed",
    values: {
        broker_url: REQUIRED_PLACEHOLDER,
        broker_vpn: REQUIRED_PLACEHOLDER,
        broker_username: REQUIRED_PLACEHOLDER,
        broker_password: "<REDACTED>",
        event_rules: [rule],
    },
});

const renderEditPage = (stored: Gateway) => {
    vi.spyOn(gatewaysApi, "get").mockResolvedValue(stored);
    vi.spyOn(gatewaysApi, "getAll").mockResolvedValue([]);
    const held = new Set<string>([CAPABILITIES.updateGateways]);
    renderWithProviders(<GatewayEditPage />, {
        chatContextValues: {
            gatewaySchemas: [eventMeshSchema],
            useLoaderData: (() => ({ gatewayId: stored.id, isNew: false })) as unknown as typeof useLoaderData,
        },
        userContextValues: { userHasCapability: (capability: Capability) => held.has(capability) },
    });
};

const fillBrokerConnection = async () => {
    const field = async (name: string) => {
        await waitFor(() => expect(document.querySelector(`[name="values.${name}"]`)).not.toBeNull());
        return document.querySelector<HTMLInputElement>(`[name="values.${name}"]`)!;
    };
    fireEvent.change(await field("broker_url"), { target: { value: "tcps://broker.example.com:55443" } });
    fireEvent.change(await field("broker_vpn"), { target: { value: "default" } });
    fireEvent.change(await field("broker_username"), { target: { value: "default" } });
    fireEvent.change(await field("broker_password"), { target: { value: "broker-secret" } });
};

const goToSummary = async () => {
    await userEvent.click(await screen.findByTestId("wizardNext"));
    await userEvent.click(await screen.findByTestId("wizardNext"));
    await screen.findByTestId("entrypointSummary");
};

const saveFromSummary = async () => userEvent.click(await screen.findByTestId("saveGatewayButton"));

describe("GatewayEditPage — finishing an event mesh entrypoint that Quick Build created", () => {
    afterEach(() => vi.restoreAllMocks());

    test("Save tests the connection and stores the broker settings, leaving the rule exactly as Quick Build stored it", async () => {
        const testConnection = vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: true, message: "Connected" });
        const save = vi.spyOn(gatewaysApi, "save").mockResolvedValue({ ...quickBuildEntrypoint(), deploymentStatus: "not_deployed" });
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(testConnection).toHaveBeenCalledTimes(1);
        const [id, request] = save.mock.calls[0];
        expect(id).toBe("01a2379f-d1a9-7e9a-8ae6-00c7ad161f1c");
        expect(request.values).toMatchObject({
            broker_url: "tcps://broker.example.com:55443",
            broker_vpn: "default",
            broker_username: "default",
            broker_password: "broker-secret",
        });
        expect(request.values.event_rules).toEqual([quickBuildRule]);
    });

    test("Save keeps a Quick Build reply output's custom expression and delivery settings", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: true, message: "Connected" });
        const save = vi.spyOn(gatewaysApi, "save").mockResolvedValue(quickBuildEntrypoint());
        const successOutput = { enabled: true, topic: "acme/email/triaged", topicType: "static", responseType: "custom", customExpression: "input.payload:data[0]", format: "json", deliveryMode: "persistent" };
        const ruleWithReply = { ...quickBuildRule, successOutput };
        renderEditPage(quickBuildEntrypoint(ruleWithReply));

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1].values.event_rules).toEqual([ruleWithReply]);
    });

    test("an edit to the rule is saved in the form's shape, with what Quick Build stored kept", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: true, message: "Connected" });
        const save = vi.spyOn(gatewaysApi, "save").mockResolvedValue(quickBuildEntrypoint());
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await userEvent.click(await screen.findByTestId("wizardNext"));
        const name = await screen.findByTestId("eventRuleName");
        await userEvent.clear(name);
        await userEvent.type(name, "email_triage");
        await userEvent.click(screen.getByTestId("wizardNext"));
        await screen.findByTestId("entrypointSummary");
        await saveFromSummary();

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(save.mock.calls[0][1].values.event_rules).toEqual([
            expect.objectContaining({ name: "email_triage", targetAgent: "EmailTriageAgent", promptTemplate: "{payload}", messageFormat: "json", successOutput: expect.objectContaining({ enabled: false }) }),
        ]);
    });

    test("a failed connection test blocks Save with a message next to the Save button", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: false, message: "Connection refused." });
        const save = vi.spyOn(gatewaysApi, "save");
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();

        expect(await screen.findByText("Cannot save: the broker connection test failed. Connection refused.")).toBeInTheDocument();
        expect(save).not.toHaveBeenCalled();
    });

    test("a failed connection test with no message still says why Save stopped", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValue({ success: false, message: "" });
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();

        expect(await screen.findByText("Cannot save: the broker connection test failed.")).toBeInTheDocument();
    });

    test("a connection test that cannot be reached blocks Save and says why", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockRejectedValue(new Error("Network unreachable"));
        const save = vi.spyOn(gatewaysApi, "save");
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();

        expect(await screen.findByText("Cannot save: the broker connection test failed. Network unreachable")).toBeInTheDocument();
        expect(save).not.toHaveBeenCalled();
    });

    test("saving again after the broker recovers clears the failed-test message", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValueOnce({ success: false, message: "Connection refused." }).mockResolvedValue({ success: true, message: "Connected" });
        const save = vi.spyOn(gatewaysApi, "save").mockResolvedValue(quickBuildEntrypoint());
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();
        expect(await screen.findByText("Cannot save: the broker connection test failed. Connection refused.")).toBeInTheDocument();

        await saveFromSummary();

        await waitFor(() => expect(save).toHaveBeenCalledTimes(1));
        expect(screen.queryByText(/Cannot save: the broker connection test failed/)).toBeNull();
    });

    test("a passing Test Connection after a failed Save clears the failed-test message", async () => {
        vi.spyOn(gatewaysApi, "testConnection").mockResolvedValueOnce({ success: false, message: "Connection refused." }).mockResolvedValue({ success: true, message: "Connected" });
        renderEditPage(quickBuildEntrypoint());

        await fillBrokerConnection();
        await goToSummary();
        await saveFromSummary();
        expect(await screen.findByText("Cannot save: the broker connection test failed. Connection refused.")).toBeInTheDocument();

        await userEvent.click(screen.getByTestId("wizardStep-broker"));
        await userEvent.click(screen.getByText("Test Connection").closest("button")!);
        await waitFor(() => expect(gatewaysApi.testConnection).toHaveBeenCalledTimes(2));
        await goToSummary();

        expect(screen.queryByText(/Cannot save: the broker connection test failed/)).toBeNull();
    });
});

describe("GatewayEditPage — a Quick Build rule the form cannot save as it is", () => {
    afterEach(() => vi.restoreAllMocks());

    test("an entrypoint stored with no rules starts the rules step on a blank rule and does not move on until it is filled in", async () => {
        const testConnection = vi.spyOn(gatewaysApi, "testConnection");
        const save = vi.spyOn(gatewaysApi, "save");
        const stored = quickBuildEntrypoint();
        stored.values = { ...stored.values, event_rules: [] };
        renderEditPage(stored);

        await fillBrokerConnection();
        await userEvent.click(await screen.findByTestId("wizardNext"));
        await userEvent.click(await screen.findByTestId("wizardNext"));

        expect(await screen.findByTestId("eventRuleBlockedMessage")).toHaveTextContent("Cannot continue. Please correct:");
        expect(screen.queryByTestId("entrypointSummary")).not.toBeInTheDocument();
        expect(testConnection).not.toHaveBeenCalled();
        expect(save).not.toHaveBeenCalled();
    });

    test("with several rules, the one that is wrong is selected and marked, and the message names the field", async () => {
        const stored = quickBuildEntrypoint();
        stored.values = {
            ...stored.values,
            event_rules: [
                { ...quickBuildRule, name: "first_rule" },
                { ...quickBuildRule, name: "second_rule", messageFormat: 7 },
            ],
        };
        renderEditPage(stored);

        await fillBrokerConnection();
        await userEvent.click(await screen.findByTestId("wizardNext"));
        await userEvent.click(await screen.findByTestId("wizardNext"));

        expect(await screen.findByTestId("eventRuleBlockedMessage")).toHaveTextContent("Cannot continue. Please correct: Message Format.");
        expect(screen.getByTestId("eventRuleName")).toHaveValue("second_rule");
        const [first, second] = screen.getAllByTestId("eventRuleItem");
        expect(within(first).queryByTestId("eventRuleProblem")).toBeNull();
        expect(within(second).getByTestId("eventRuleProblem")).toBeInTheDocument();
    });

    test.each([
        { problem: "an unreadable message format", rule: { ...quickBuildRule, messageFormat: 7 }, expected: "Cannot continue. Please correct: Message Format." },
        { problem: "no name", rule: { ...quickBuildRule, name: "" }, expected: "Cannot continue. Please correct: Name." },
    ])("a rule with $problem stops Next and says which field, without testing the connection", async ({ rule, expected }) => {
        const testConnection = vi.spyOn(gatewaysApi, "testConnection");
        renderEditPage(quickBuildEntrypoint(rule));

        await fillBrokerConnection();
        await userEvent.click(await screen.findByTestId("wizardNext"));
        await userEvent.click(await screen.findByTestId("wizardNext"));

        expect(await screen.findByTestId("eventRuleBlockedMessage")).toHaveTextContent(expected);
        expect(testConnection).not.toHaveBeenCalled();
    });
});
