// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, onTestFinished, test, vi } from "vitest";

import { gatewaysApi } from "@/api/gateways";

import { NO_RUN_AS_ACCOUNTS_MESSAGE, RUN_AS_CHOICE_REQUIRED_MESSAGE, RUN_AS_LOAD_ERROR_MESSAGE } from "@/utils/runAsMessages";

import { NO_BROWSER_FILL } from "@/forms";
import { generatedServiceAccountKey } from "@/forms/testing/generatedKey";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway, GatewaySchema } from "@/types";
import { DOC_LINKS } from "@/utils";

import { GoogleChatEdit } from "./GoogleChatEdit";

expect.extend(matchers);

const runAsChoices = vi.hoisted(() => ({ accounts: [{ value: "helpdesk", displayName: "Helpdesk" }], isError: false, isLoaded: true, isLoading: false, defaultAccountName: null as string | null }));

vi.mock("../hooks", async importActual => ({
    ...(await importActual<typeof import("../hooks")>()),
    useAgentOptions: () => [{ name: "orchestrator-broker", displayName: "Orchestrator", deploymentStatus: "deployed" }],
    useSystemUserOptions: () => runAsChoices,
}));

const schemaInfo: GatewaySchema = { type: "google_chat", name: "Google Chat", description: "", schema: {}, yamlTemplatePath: "", requiredEnvVars: [], warning: "Requires a Google Workspace Chat app and a service account for it." };

const storedGateway: Gateway = {
    id: "gw-1",
    slug: "hr-assistant",
    name: "HR Assistant",
    description: "Answers HR questions in Google Chat.",
    type: "google_chat",
    values: {
        delivery: "https",
        endpoint_url: "",
        addon_service_account_email: "service-123456789@gcp-sa-gsuiteaddons.iam.gserviceaccount.com",
        service_account_key: "<REDACTED>",
        allowed_email_domains: ["example.com"],
        use_user_identity_in_channels: false,
        default_agent_name: "orchestrator-broker",
        thread_history_limit: 0,
        artifact_drive_folder_id: "",
        feedback_enabled: true,
        run_as: "svc",
    },
};

const renderEdit = (initial: Gateway = storedGateway) => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} initialGatewayToEdit={initial} isNew={false} onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, {
        configContextValues: { googleChatEndpointBase: "https://sam.example.com" },
    });
    return onSubmit;
};

const renderCreate = (endpointBase = "https://sam.example.com") => {
    const onSubmit = vi.fn().mockResolvedValue(undefined);
    renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, {
        configContextValues: { googleChatEndpointBase: endpointBase },
    });
    return onSubmit;
};

const box = (testId: string) => within(screen.getByTestId(testId)).getByRole("textbox");

async function fillCreate(slug: string) {
    await userEvent.type(within(await screen.findByTestId("field-name")).getByRole("textbox"), "HR Bot");
    await userEvent.type(box("field-description"), "Answers HR questions.");
    await userEvent.clear(box("field-slug"));
    await userEvent.type(box("field-slug"), slug);
    await userEvent.type(box("field-values.addon_service_account_email"), "service-123456789@gcp-sa-gsuiteaddons.iam.gserviceaccount.com");
    const key = new File([await generatedServiceAccountKey()], "key.json", { type: "application/json" });
    fireEvent.drop(screen.getByTestId("credential-drop-zone"), { dataTransfer: { files: [key] } });
    await screen.findByRole("button", { name: /Replace Service account key|Remove Service account key/ });
}

describe("GoogleChatEdit", () => {
    afterEach(() => vi.restoreAllMocks());

    test("edit save keeps hidden fields by sending only changed values", async () => {
        const onSubmit = renderEdit();

        const threadHistory = within(await screen.findByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        fireEvent.change(threadHistory, { target: { value: "5" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values).toStrictEqual({ thread_history_limit: 5 });
    });

    test("an edit shows the saved key as a card that can be replaced, and keeping it sends no key", async () => {
        const onSubmit = renderEdit();
        const keyField = await screen.findByTestId("field-values.service_account_key");
        expect(within(keyField).getByText("A key is saved")).toBeInTheDocument();
        expect(within(keyField).queryByTestId("credential-drop-zone")).not.toBeInTheDocument();

        await userEvent.click(within(keyField).getByRole("button", { name: "Replace Service account key" }));
        expect(within(keyField).getByTestId("credential-drop-zone")).toBeInTheDocument();
        await userEvent.click(within(keyField).getByRole("button", { name: "Keep the saved key" }));
        expect(within(keyField).getByText("A key is saved")).toBeInTheDocument();

        const threadHistory = within(screen.getByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        fireEvent.change(threadHistory, { target: { value: "5" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));
        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values).not.toHaveProperty("service_account_key");
    });

    test("keeping the saved key after dropping a file that is not a key sends no key", async () => {
        const onSubmit = renderEdit();
        const keyField = await screen.findByTestId("field-values.service_account_key");
        await userEvent.click(within(keyField).getByRole("button", { name: "Replace Service account key" }));
        const notAKey = new File(["not a key"], "notes.txt", { type: "text/plain" });
        fireEvent.drop(within(keyField).getByTestId("credential-drop-zone"), { dataTransfer: { files: [notAKey] } });
        await userEvent.click(await within(keyField).findByRole("button", { name: "Keep the saved key" }));
        expect(within(keyField).getByText("A key is saved")).toBeInTheDocument();

        const threadHistory = within(screen.getByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        fireEvent.change(threadHistory, { target: { value: "5" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));
        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values).toStrictEqual({ thread_history_limit: 5 });
    });

    test("an edit reports unsaved changes once a field changes", async () => {
        const onDirtyStateChange = vi.fn();
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} initialGatewayToEdit={storedGateway} isNew={false} onSubmit={vi.fn()} onDirtyStateChange={onDirtyStateChange} footer={null} />, {
            configContextValues: { googleChatEndpointBase: "https://sam.example.com" },
        });
        const threadHistory = within(await screen.findByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        expect(onDirtyStateChange).not.toHaveBeenCalledWith(true);

        fireEvent.change(threadHistory, { target: { value: "5" } });

        await waitFor(() => expect(onDirtyStateChange).toHaveBeenLastCalledWith(true));
    });

    test("an edit save leaves the endpoint URL unsent", async () => {
        const onSubmit = renderEdit({ ...storedGateway, values: { ...storedGateway.values, endpoint_url: "https://tunnel.example.com/gw/hr-assistant/events" } });
        const threadHistory = within(await screen.findByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        fireEvent.change(threadHistory, { target: { value: "5" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));
        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values).not.toHaveProperty("endpoint_url");
    });

    test("an edit shows the entrypoint's address read-only", async () => {
        renderEdit();
        expect(await screen.findByText("https://sam.example.com/gw/hr-assistant")).toBeInTheDocument();
        expect(screen.queryByTestId("field-values.endpoint_url")).not.toBeInTheDocument();
    });

    test("on create the webhook path starts as google-chat after the entrypoint address", async () => {
        renderCreate();
        expect(await screen.findByText("https://sam.example.com/gw/")).toBeInTheDocument();
        expect(box("field-slug")).toHaveValue("google-chat");
    });

    test("on create the name leaves the webhook path alone", async () => {
        renderCreate();
        await userEvent.type(within(await screen.findByTestId("field-name")).getByRole("textbox"), "HR Bot");
        expect(box("field-slug")).toHaveValue("google-chat");
    });

    test("create refuses a webhook path another entrypoint already uses, on the field and without a request", async () => {
        const getAll = vi.spyOn(gatewaysApi, "getAll").mockResolvedValue([{ ...storedGateway, id: "gw-2", slug: "google-chat", name: "Existing" }]);
        const onSubmit = renderCreate();
        await waitFor(() => expect(getAll).toHaveBeenCalled());
        await fillCreate("google-chat");
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        expect(await within(screen.getByTestId("field-slug")).findByText("Another entrypoint already uses this webhook path. Choose a different one.")).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("an edit may keep its own name", async () => {
        vi.spyOn(gatewaysApi, "getAll").mockResolvedValue([storedGateway]);
        const onSubmit = renderEdit();
        const threadHistory = within(await screen.findByTestId("field-values.thread_history_limit")).getByRole("spinbutton");
        fireEvent.change(threadHistory, { target: { value: "5" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));
        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
    });

    test.each(["", "http://localhost:8000"])("create with external address %j says why it can't be created", async base => {
        renderCreate(base);
        expect(await screen.findByText(/WEBUI_FRONTEND_SERVER_URL/)).toBeInTheDocument();
    });

    test("create with an https external address shows no such notice", async () => {
        renderCreate("https://sam.example.com");
        await screen.findByTestId("field-name");
        expect(screen.queryByText(/WEBUI_FRONTEND_SERVER_URL/)).not.toBeInTheDocument();
    });

    test("create leaves endpoint_url empty so the server derives it from the current external address", async () => {
        const onSubmit = renderCreate("https://sam.example.com");
        await fillCreate("hr-bot");
        await userEvent.click(screen.getByRole("button", { name: "Save" }));
        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values.endpoint_url).toBe("");
    });

    test("the add-on service account and allowed domains are not offered the browser's saved values", async () => {
        renderEdit();
        expect(await screen.findByRole("textbox", { name: /Add-on service account/ })).toHaveAttribute("autocomplete", NO_BROWSER_FILL);
        expect(screen.getByRole("textbox", { name: /Allowed email domains/ })).toHaveAttribute("autocomplete", NO_BROWSER_FILL);
    });

    test("shows the entrypoint type", async () => {
        renderEdit();
        expect(await screen.findByTestId("entrypointType")).toHaveTextContent("Google Chat");
    });

    test("links to the Google Chat prerequisites", async () => {
        renderEdit();
        const link = await screen.findByRole("link", { name: /Learn about Google Chat prerequisites/ });
        expect(link).toHaveAttribute("href", DOC_LINKS.buildingEntrypointsGoogleChatPrerequisites);
    });

    test("an emptied thread history shows its error instead of saving 0", async () => {
        const onSubmit = renderEdit();

        const field = await screen.findByTestId("field-values.thread_history_limit");
        fireEvent.change(within(field).getByRole("spinbutton"), { target: { value: "" } });
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await expect(within(field).findByText("Enter a whole number from 0 to 100")).resolves.toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });
});

describe("GoogleChatEdit Run As", () => {
    const RUN_AS_ON = { featureFlags: { rbac: true, service_accounts: true }, configContextValues: { googleChatEndpointBase: "https://sam.example.com", configUseAuthorization: true } };

    test("choosing a service account on an edit sends only that change", async () => {
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(
            <GoogleChatEdit schemaInfo={schemaInfo} initialGatewayToEdit={{ ...storedGateway, values: { ...storedGateway.values, run_as: "" } }} isNew={false} onSubmit={onSubmit} footer={<button type="submit">Save</button>} />,
            RUN_AS_ON
        );

        await userEvent.click(await screen.findByRole("combobox", { name: "Run As Service Account" }));
        await userEvent.click(await screen.findByRole("option", { name: "helpdesk" }));
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values).toStrictEqual({ run_as: "helpdesk" });
    });

    test("turning real user identity off on an edit stored with it on asks for a Run As choice instead of saving the default", async () => {
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(
            <GoogleChatEdit
                schemaInfo={schemaInfo}
                initialGatewayToEdit={{ ...storedGateway, values: { ...storedGateway.values, use_user_identity_in_channels: true, run_as: "" } }}
                isNew={false}
                onSubmit={onSubmit}
                footer={<button type="submit">Save</button>}
            />,
            RUN_AS_ON
        );

        await userEvent.click(within(await screen.findByTestId("field-values.use_user_identity_in_channels")).getByRole("checkbox"));
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        expect(await within(screen.getByTestId("field-values.run_as")).findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("a new entrypoint left on the default is refused under the input when the default is not offered", async () => {
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, RUN_AS_ON);
        await fillCreate("hr-bot");

        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        expect(await within(screen.getByTestId("field-values.run_as")).findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        const picker = screen.getByRole("combobox", { name: "Run As Service Account" });
        expect(picker).toHaveAttribute("aria-invalid", "true");
        expect(picker).toHaveAttribute("aria-required", "true");
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("a new entrypoint is pre-filled with the default when it is offered and saves with it", async () => {
        runAsChoices.accounts = [{ value: "default", displayName: "Default" }, ...runAsChoices.accounts];
        runAsChoices.defaultAccountName = "default";
        onTestFinished(() => {
            runAsChoices.accounts = runAsChoices.accounts.slice(1);
            runAsChoices.defaultAccountName = null;
        });
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, RUN_AS_ON);
        await fillCreate("hr-bot");

        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values.run_as).toBe("default");
    });

    test("choosing real user identity on a new entrypoint does not save the pre-filled default", async () => {
        runAsChoices.accounts = [{ value: "default", displayName: "Default" }, ...runAsChoices.accounts];
        runAsChoices.defaultAccountName = "default";
        onTestFinished(() => {
            runAsChoices.accounts = runAsChoices.accounts.slice(1);
            runAsChoices.defaultAccountName = null;
        });
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, RUN_AS_ON);
        await fillCreate("hr-bot");
        await waitFor(() => expect(within(screen.getByTestId("field-values.run_as")).getByRole("combobox")).toHaveTextContent(/^default$/));

        await userEvent.click(within(screen.getByTestId("field-values.use_user_identity_in_channels")).getByRole("checkbox"));
        await waitFor(() => expect(screen.queryByTestId("field-values.run_as")).not.toBeInTheDocument());
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1));
        expect(onSubmit.mock.calls[0][0].values.run_as).toBe("");
    });

    test("with no account available, a new entrypoint warns until real user identity is chosen", async () => {
        const offered = runAsChoices.accounts;
        runAsChoices.accounts = [];
        onTestFinished(() => {
            runAsChoices.accounts = offered;
        });
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={vi.fn()} footer={<button type="submit">Save</button>} />, RUN_AS_ON);
        expect(await screen.findByTestId("noRunAsAccountsWarning")).toHaveTextContent(NO_RUN_AS_ACCOUNTS_MESSAGE);
        expect(screen.getByRole("combobox", { name: "Run As Service Account" })).toBeDisabled();

        await userEvent.click(within(screen.getByTestId("field-values.use_user_identity_in_channels")).getByRole("checkbox"));

        expect(screen.queryByTestId("noRunAsAccountsWarning")).not.toBeInTheDocument();
    });

    test("a failed account list shows a banner above the field, and a new entrypoint is refused until a choice is made", async () => {
        Object.assign(runAsChoices, { isError: true, isLoaded: false });
        onTestFinished(() => {
            Object.assign(runAsChoices, { isError: false, isLoaded: true });
        });
        const onSubmit = vi.fn().mockResolvedValue(undefined);
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={onSubmit} footer={<button type="submit">Save</button>} />, RUN_AS_ON);
        expect(await screen.findByTestId("runAsLoadError")).toHaveTextContent(RUN_AS_LOAD_ERROR_MESSAGE);
        await fillCreate("hr-bot");

        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        expect(await within(screen.getByTestId("field-values.run_as")).findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(onSubmit).not.toHaveBeenCalled();
    });

    test("while the account list is still loading, the form is not shown, so it cannot be saved before the default is pre-filled", () => {
        Object.assign(runAsChoices, { isLoading: true, isLoaded: false });
        onTestFinished(() => {
            Object.assign(runAsChoices, { isLoading: false, isLoaded: true });
        });
        renderWithProviders(<GoogleChatEdit schemaInfo={schemaInfo} isNew onSubmit={vi.fn()} footer={<button type="submit">Save</button>} />, RUN_AS_ON);

        expect(screen.queryByTestId("field-name")).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Save" })).not.toBeInTheDocument();
    });

    test("the field is not shown while service accounts are off", async () => {
        renderEdit();

        await screen.findByTestId("field-name");
        expect(screen.queryByTestId("field-values.run_as")).not.toBeInTheDocument();
    });
});
