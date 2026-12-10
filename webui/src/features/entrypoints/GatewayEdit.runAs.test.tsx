// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, test, vi } from "vitest";

import { queryClient } from "@/providers/query/QueryClient";

import { NO_RUN_AS_ACCOUNTS_MESSAGE, RUN_AS_CHOICE_REQUIRED_MESSAGE, RUN_AS_LOAD_ERROR_MESSAGE } from "@/utils/runAsMessages";

import { paginatedResponse } from "@/testing/helpers/handlers";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway, GatewaySchema, RunAsAccount } from "@/types";

import { GatewayEdit } from "./GatewayEdit";
import { DEFAULT_RUN_AS_LABEL } from "./runAs";

const DEFAULT_ACCOUNT: RunAsAccount = { name: "default", sub: "system:default", displayName: "Default", isDefault: true };
const HELPDESK: RunAsAccount = { name: "helpdesk", sub: "system:helpdesk", displayName: "Helpdesk", isDefault: false };

let accounts: RunAsAccount[] = [];
const server = setupServer(http.get("*/api/internal/platform/runAsAccounts", () => HttpResponse.json(paginatedResponse(accounts))));

beforeAll(() => {
    server.listen();
    queryClient.setDefaultOptions({ queries: { retry: false } });
});
afterEach(() => {
    server.resetHandlers();
    queryClient.clear();
});
afterAll(() => server.close());

const webhookSchema = {
    type: "webhook",
    name: "Webhook",
    description: "test",
    schema: {
        endpoint_path: { type: "string", label: "Endpoint Path", required: true, order: 1 },
        runAs: { type: "system_user_select", label: "Run As Service Account", order: 2 },
    },
} as unknown as GatewaySchema;

const mcpSchema = {
    type: "mcp",
    name: "MCP",
    description: "test",
    schema: {
        enableAuth: {
            type: "select",
            label: "Enable Auth",
            order: 1,
            default: "true",
            options: [
                { value: "true", label: "On" },
                { value: "false", label: "Off" },
            ],
        },
        defaultUserIdentity: { type: "string", label: "Default user identity", order: 2, conditionalDisplay: { enableAuth: "false" } },
        runAs: { type: "system_user_select", label: "Run As Service Account", order: 3, conditionalDisplay: { enableAuth: "false" } },
    },
} as unknown as GatewaySchema;

const slackSchema = {
    type: "slack",
    name: "Slack",
    description: "test",
    schema: {
        use_user_identity_in_channels: { type: "boolean", label: "Use real user identity in channels", order: 1 },
        run_as: { type: "system_user_select", label: "Run As Service Account", order: 2 },
    },
} as unknown as GatewaySchema;

const whatsAppSchema = {
    type: "whatsapp",
    name: "WhatsApp",
    description: "test",
    schema: {
        sender_identity_mode: {
            type: "select",
            label: "Sender Identity",
            order: 1,
            options: [
                { value: "system_user", label: "Service account" },
                { value: "idp_lookup", label: "IdP lookup" },
            ],
        },
        run_as: { type: "system_user_select", label: "Run As Service Account", order: 2, conditionalDisplay: { sender_identity_mode: "system_user" }, clearWhenHidden: true },
    },
} as unknown as GatewaySchema;

const storedWebhook = (runAs: string): Gateway => ({ id: "ep-1", name: "Orders hook", description: "Receives order events", type: "webhook", values: { endpoint_path: "/orders", runAs } }) as Gateway;

const renderEdit = ({ schemaInfo = webhookSchema, ...props }: { isNew?: boolean; initialGatewayToEdit?: Gateway; schemaInfo?: GatewaySchema }) => {
    const onSubmit = vi.fn();
    renderWithProviders(<GatewayEdit schemaInfo={schemaInfo} onSubmit={onSubmit} {...props} />, {
        featureFlags: { rbac: true, service_accounts: true },
        configContextValues: { configUseAuthorization: true },
    });
    return onSubmit;
};

const field = (name: string) => {
    const element = document.querySelector<HTMLInputElement>(`[name="${name}"]`);
    if (!element) throw new Error(`no field named ${name}`);
    return element;
};

const fillNewWebhook = () => {
    fireEvent.change(field("name"), { target: { value: "Orders hook" } });
    fireEvent.change(field("description"), { target: { value: "Receives order events" } });
    fireEvent.change(field("values.endpoint_path"), { target: { value: "/orders" } });
};

const waitForAccountsToLoad = async (optionName: string) => {
    const user = userEvent.setup();
    await user.click(await screen.findByRole("combobox"));
    expect(await screen.findByRole("option", { name: optionName })).toBeInTheDocument();
    await user.keyboard("{Escape}");
};

const submit = () => fireEvent.submit(document.getElementById("gateway-form")!);

describe("GatewayEdit Run As", () => {
    test("when the account list fails to load, a new entrypoint keeps showing the error above the field without fetching it again, and is refused until a choice is made", async () => {
        let requests = 0;
        server.use(
            http.get("*/api/internal/platform/runAsAccounts", () => {
                requests += 1;
                return HttpResponse.json({ message: "unavailable" }, { status: 503 });
            })
        );
        const onSubmit = renderEdit({ isNew: true });
        expect(await screen.findByTestId("runAsLoadError")).toHaveTextContent(RUN_AS_LOAD_ERROR_MESSAGE);
        await act(() => new Promise(resolve => setTimeout(resolve, 200)));
        expect(requests).toBe(1);
        expect(screen.getByTestId("runAsLoadError")).toBeInTheDocument();
        fillNewWebhook();

        submit();

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("while the account list is still loading, the form is not shown, so it cannot be saved before the default is pre-filled", async () => {
        let release = () => {};
        const released = new Promise<void>(resolve => {
            release = resolve;
        });
        server.use(
            http.get("*/api/internal/platform/runAsAccounts", async () => {
                await released;
                return HttpResponse.json(paginatedResponse([DEFAULT_ACCOUNT]));
            })
        );
        renderEdit({ isNew: true });
        await act(() => new Promise(resolve => setTimeout(resolve, 100)));

        expect(document.getElementById("gateway-form")).toBeNull();
        release();

        await waitFor(() => expect(screen.getByRole("combobox")).toHaveTextContent(/^default$/));
    });

    test("a new entrypoint with no choice is refused under the input on save when the default is not offered", async () => {
        accounts = [HELPDESK];
        const onSubmit = renderEdit({ isNew: true });
        await waitForAccountsToLoad("helpdesk");
        fillNewWebhook();
        expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument();

        submit();

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("a new entrypoint is pre-filled with the default when it is offered and saves with it", async () => {
        accounts = [DEFAULT_ACCOUNT, HELPDESK];
        const onSubmit = renderEdit({ isNew: true });
        await waitFor(() => expect(screen.getByRole("combobox")).toHaveTextContent(/^default$/));
        fillNewWebhook();

        submit();

        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
        expect(onSubmit.mock.calls[0][0].values.runAs).toBe("default");
    });

    test("an existing entrypoint that already runs as the default shows it and saves without a choice", async () => {
        accounts = [HELPDESK];
        const onSubmit = renderEdit({ isNew: false, initialGatewayToEdit: storedWebhook("") });
        expect(await screen.findByText(DEFAULT_RUN_AS_LABEL)).toBeInTheDocument();
        await waitForAccountsToLoad("helpdesk");

        submit();

        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
    });

    test("with no account available, a warning shows, the input is disabled and the save is refused under the input", async () => {
        accounts = [];
        const onSubmit = renderEdit({ isNew: true });
        expect(await screen.findByTestId("noRunAsAccountsWarning")).toHaveTextContent(NO_RUN_AS_ACCOUNTS_MESSAGE);
        expect(screen.getByRole("combobox")).toBeDisabled();
        fillNewWebhook();

        submit();

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("a Run As field is pre-filled only while it is shown, and an untouched default is not saved once it is hidden again", async () => {
        accounts = [DEFAULT_ACCOUNT];
        const user = userEvent.setup();
        const onSubmit = renderEdit({ isNew: true, schemaInfo: mcpSchema });
        fireEvent.change(await waitFor(() => field("name")), { target: { value: "Billing tools" } });
        fireEvent.change(field("description"), { target: { value: "Billing MCP server" } });
        const enableAuth = () => screen.getAllByRole("combobox")[0];

        await user.click(enableAuth());
        await user.click(await screen.findByRole("option", { name: "Off" }));
        await waitFor(() => expect(screen.getAllByRole("combobox")[1]).toHaveTextContent(/^default$/));
        await user.click(enableAuth());
        await user.click(await screen.findByRole("option", { name: "On" }));
        await waitFor(() => expect(screen.getAllByRole("combobox")).toHaveLength(1));
        submit();

        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
        expect(onSubmit.mock.calls[0][0].values.runAs).toBe("");
    });

    test("a WhatsApp account the editor cannot assign can be chosen again after the field was hidden and shown", async () => {
        accounts = [HELPDESK];
        const user = userEvent.setup();
        const stored = { id: "ep-2", name: "Support line", description: "WhatsApp support", type: "whatsapp", values: { sender_identity_mode: "system_user", run_as: "support-bot" } } as Gateway;
        const onSubmit = renderEdit({ isNew: false, initialGatewayToEdit: stored, schemaInfo: whatsAppSchema });
        const senderIdentity = async () => (await screen.findAllByRole("combobox"))[0];

        await user.click(await senderIdentity());
        await user.click(await screen.findByRole("option", { name: "IdP lookup" }));
        await waitFor(() => expect(screen.getAllByRole("combobox")).toHaveLength(1));
        await user.click(await senderIdentity());
        await user.click(await screen.findByRole("option", { name: "Service account" }));
        await user.click((await screen.findAllByRole("combobox"))[1]);
        await user.click(await screen.findByRole("option", { name: "support-bot" }));
        submit();

        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
        expect(onSubmit.mock.calls[0][0].values.run_as).toBe("support-bot");
    });

    test("with no account available, an existing entrypoint that runs as the default shows no warning", async () => {
        accounts = [];
        renderEdit({ isNew: false, initialGatewayToEdit: storedWebhook("") });
        expect(await screen.findByText(DEFAULT_RUN_AS_LABEL)).toBeInTheDocument();
        await waitFor(() => expect(screen.getByRole("combobox")).toBeDisabled());

        expect(screen.queryByTestId("noRunAsAccountsWarning")).not.toBeInTheDocument();
    });

    test("choosing real user identity on a new entrypoint does not save the pre-filled default", async () => {
        accounts = [DEFAULT_ACCOUNT];
        const user = userEvent.setup();
        const onSubmit = renderEdit({ isNew: true, schemaInfo: slackSchema });
        fireEvent.change(await waitFor(() => field("name")), { target: { value: "Support bot" } });
        fireEvent.change(field("description"), { target: { value: "Answers in support channels" } });
        await waitFor(() => expect(screen.getByRole("combobox")).toHaveTextContent(/^default$/));

        await user.click(screen.getByRole("checkbox"));
        await waitFor(() => expect(screen.queryByRole("combobox")).not.toBeInTheDocument());
        submit();

        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
        expect(onSubmit.mock.calls[0][0].values.run_as).toBe("");
    });

    test("an MCP entrypoint hides Run As while a default user identity takes its place, saves it empty, and shows it again once the identity is cleared", async () => {
        accounts = [DEFAULT_ACCOUNT, HELPDESK];
        const stored = { id: "ep-3", name: "Billing tools", description: "Billing MCP server", type: "mcp", values: { enableAuth: "false", defaultUserIdentity: "billing-bot", runAs: "support-bot" } } as Gateway;
        const onSubmit = renderEdit({ isNew: false, initialGatewayToEdit: stored, schemaInfo: mcpSchema });
        await waitFor(() => expect(field("values.defaultUserIdentity")).toHaveValue("billing-bot"));
        expect(screen.queryByText("Run As Service Account")).not.toBeInTheDocument();
        submit();
        await waitFor(() => expect(onSubmit).toHaveBeenCalled());
        expect(onSubmit.mock.calls[0][0].values.runAs).toBe("");

        fireEvent.change(field("values.defaultUserIdentity"), { target: { value: "" } });

        expect(await screen.findByText("Run As Service Account")).toBeInTheDocument();
    });

    test("turning real user identity off on an entrypoint stored with it on asks for a Run As choice instead of saving the default", async () => {
        accounts = [HELPDESK];
        const user = userEvent.setup();
        const stored = { id: "ep-4", name: "Support bot", description: "Answers in support channels", type: "slack", values: { use_user_identity_in_channels: true, run_as: "" } } as Gateway;
        const onSubmit = renderEdit({ isNew: false, initialGatewayToEdit: stored, schemaInfo: slackSchema });
        await waitFor(() => expect(screen.getByRole("checkbox")).toBeChecked());

        await user.click(screen.getByRole("checkbox"));
        await waitForAccountsToLoad("helpdesk");
        submit();

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });
});
