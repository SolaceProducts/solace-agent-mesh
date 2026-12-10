// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, describe, expect, test, vi } from "vitest";

import { ApiV2Error } from "@/api/common";

import { queryClient } from "@/providers/query/QueryClient";

import { NO_RUN_AS_ACCOUNTS_MESSAGE, RUN_AS_CHOICE_REQUIRED_MESSAGE, RUN_AS_LOAD_ERROR_MESSAGE } from "@/utils/runAsMessages";

import type { EvalExperiment } from "@/types/eval";

import { paginatedResponse } from "@/testing/helpers/handlers";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { RunAsAccount } from "@/types";

const mockGetExperiment = vi.fn();
const mockCreateMutate = vi.fn();

vi.mock("@/api/evaluations", async () => {
    const actual = await vi.importActual<typeof import("@/api/evaluations")>("@/api/evaluations");
    return {
        ...actual,
        evaluationsApi: { ...actual.evaluationsApi, getExperiment: (...args: unknown[]) => mockGetExperiment(...args) },
        useEvalExperiments: () => ({ data: [] }),
        useCreateExperiment: () => ({ mutateAsync: mockCreateMutate, isPending: false, isError: false }),
        useEvalDatasets: () => ({
            data: [{ id: "ds-1", name: "Orders", exampleCount: 5, experimentCount: 0, createdBy: "u", updatedBy: "u", createdAt: "", updatedAt: "" }],
            refetch: vi.fn(),
            isLoading: false,
        }),
        useEvalEvaluators: () => ({
            data: [{ id: "ev-1", name: "Judge", type: "llm_judge", isDefault: true, experimentCount: 0, createdBy: "u", updatedBy: "u", createdAt: "", updatedAt: "" }],
            refetch: vi.fn(),
            isLoading: false,
        }),
    };
});

vi.mock("@/features/entrypoints/hooks", async () => {
    const actual = await vi.importActual<Record<string, unknown>>("@/features/entrypoints/hooks");
    return { ...actual, useAgentOptions: () => [] };
});

vi.mock("@/features/evaluations/hooks", async () => {
    const actual = await vi.importActual<Record<string, unknown>>("@/features/evaluations/hooks");
    return {
        ...actual,
        useAgentActiveModel: () => ({ activeModelId: undefined, activeModel: undefined }),
        useResizableSidePanel: () => ({ containerRef: { current: null }, width: 320, handleDragStart: vi.fn() }),
    };
});

vi.mock("@/api/models/hooks", async () => {
    const actual = await vi.importActual<Record<string, unknown>>("@/api/models/hooks");
    const none = () => ({ data: [], isLoading: false, error: null, refetch: vi.fn() });
    return { ...actual, useModelConfigs: none, useChatModelConfigs: none };
});

import { EvalCreateExperimentPage } from "./EvalCreateExperimentPage";

const EVAL: RunAsAccount = { name: "eval", sub: "system:eval", displayName: "Eval", isDefault: true };
const HELPDESK: RunAsAccount = { name: "helpdesk", sub: "system:helpdesk", displayName: "Helpdesk", isDefault: false };

let accounts: RunAsAccount[] | null = [];
const server = setupServer(http.get("*/api/internal/platform/evaluations/runAsAccounts", () => (accounts ? HttpResponse.json(paginatedResponse(accounts)) : HttpResponse.json({ message: "unavailable" }, { status: 503 }))));

beforeAll(() => {
    server.listen({ onUnhandledFrame: "bypass" });
    queryClient.setDefaultOptions({ queries: { retry: false } });
});
afterEach(() => {
    server.resetHandlers();
    queryClient.clear();
    vi.clearAllMocks();
});
afterAll(() => server.close());

const source: EvalExperiment = {
    id: "source-exp",
    name: "Orders accuracy",
    description: "Checks order answers",
    targetAgent: "orders-agent",
    datasetId: "ds-1",
    models: [{ modelConfigId: "model-1", model: "gpt-4", alias: "GPT-4" }],
    runsPerExample: 1,
    maxWorkers: 2,
    primaryEvaluatorId: "ev-1",
    evaluatorIds: ["ev-1"],
    createdBy: "u",
    updatedBy: "u",
    createdAt: "",
    updatedAt: "",
};

const RUN_AS_FLAGS = { rbac: true, service_accounts: true };

function renderPage({ flags = RUN_AS_FLAGS, runAs }: { flags?: Record<string, boolean>; runAs?: string } = {}) {
    mockGetExperiment.mockResolvedValue({ ...source, runAs });
    mockCreateMutate.mockResolvedValue({ ...source, id: "created-exp" });
    renderWithProviders(<EvalCreateExperimentPage />, {
        initialPath: "/evaluations/experiments/new?cloneFromId=source-exp",
        featureFlags: flags,
        configContextValues: { configUseAuthorization: true },
    });
}

const runAsSelect = () => screen.findByRole("combobox", { name: "Run As Service Account" });
const createButton = () => screen.getByTestId("experimentWizardCreate");

describe("EvalCreateExperimentPage — Run As Service Account", () => {
    test("pre-fills Eval when the user may assign it, and sends it on create", async () => {
        accounts = [EVAL, HELPDESK];
        const user = userEvent.setup();
        renderPage();

        await waitFor(async () => expect(await runAsSelect()).toHaveTextContent("system:eval"));
        await waitFor(() => expect(createButton()).toBeEnabled());
        await user.click(createButton());

        await waitFor(() => expect(mockCreateMutate).toHaveBeenCalledTimes(1));
        expect(mockCreateMutate.mock.calls[0][0]).toMatchObject({ runAs: "system:eval" });
    });

    test("leaves the field blank when Eval is not assignable, and says it is required on create until an account is chosen", async () => {
        accounts = [HELPDESK];
        const user = userEvent.setup();
        renderPage();

        const select = await runAsSelect();
        await waitFor(() => expect(createButton()).toBeEnabled());
        expect(select).not.toHaveTextContent("system:helpdesk");
        expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument();
        await user.click(createButton());
        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(mockCreateMutate).not.toHaveBeenCalled();

        await user.click(select);
        await user.click(await screen.findByRole("option", { name: "system:helpdesk" }));
        expect(screen.queryByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).not.toBeInTheDocument();
        await user.click(createButton());

        await waitFor(() => expect(mockCreateMutate).toHaveBeenCalledTimes(1));
        expect(mockCreateMutate.mock.calls[0][0]).toMatchObject({ runAs: "system:helpdesk" });
    });

    test("warns, disables the field and says it is required on create when no account is assignable", async () => {
        accounts = [];
        renderPage();

        const user = userEvent.setup();
        expect(await screen.findByText(NO_RUN_AS_ACCOUNTS_MESSAGE)).toBeInTheDocument();
        expect(await runAsSelect()).toBeDisabled();
        await waitFor(() => expect(createButton()).toBeEnabled());
        await user.click(createButton());

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(mockCreateMutate).not.toHaveBeenCalled();
    });

    test("when the accounts fail to load, shows a banner above the field and says Run As is required on create", async () => {
        accounts = null;
        const user = userEvent.setup();
        renderPage();

        expect(await screen.findByTestId("runAsLoadError")).toHaveTextContent(RUN_AS_LOAD_ERROR_MESSAGE);
        await waitFor(() => expect(createButton()).toBeEnabled());
        await user.click(createButton());

        expect(await screen.findByText(RUN_AS_CHOICE_REQUIRED_MESSAGE)).toBeInTheDocument();
        expect(mockCreateMutate).not.toHaveBeenCalled();
    });

    test("while the accounts are still loading, the form is not shown, so it cannot be created before Eval is pre-filled", async () => {
        let release = () => {};
        const released = new Promise<void>(resolve => {
            release = resolve;
        });
        accounts = [EVAL];
        server.use(
            http.get("*/api/internal/platform/evaluations/runAsAccounts", async () => {
                await released;
                return HttpResponse.json(paginatedResponse([EVAL]));
            })
        );
        renderPage();
        await act(() => new Promise(resolve => setTimeout(resolve, 100)));

        expect(screen.queryByTestId("experimentWizardCreate")).not.toBeInTheDocument();
        release();

        await waitFor(async () => expect(await runAsSelect()).toHaveTextContent("system:eval"));
    });

    test("a copy keeps the source's account when the user may assign it", async () => {
        accounts = [EVAL, HELPDESK];
        renderPage({ runAs: "system:helpdesk" });

        await waitFor(async () => expect(await runAsSelect()).toHaveTextContent("system:helpdesk"));
    });

    test("with service accounts off, shows no field and sends no runAs", async () => {
        accounts = [EVAL, HELPDESK];
        const user = userEvent.setup();
        renderPage({ flags: { rbac: true, service_accounts: false } });

        await waitFor(() => expect(createButton()).toBeEnabled());
        expect(screen.queryByRole("combobox", { name: "Run As Service Account" })).not.toBeInTheDocument();
        await user.click(createButton());

        await waitFor(() => expect(mockCreateMutate).toHaveBeenCalledTimes(1));
        expect(mockCreateMutate.mock.calls[0][0]).not.toHaveProperty("runAs");
    });

    test("shows the server's refusal when the chosen account cannot run the target", async () => {
        accounts = [EVAL, HELPDESK];
        const user = userEvent.setup();
        renderPage();
        const refusal = "Service account system:eval cannot invoke workflow order_flow";
        mockCreateMutate.mockRejectedValue(new ApiV2Error(403, refusal));

        await waitFor(() => expect(createButton()).toBeEnabled());
        await user.click(createButton());

        expect(await screen.findByText(refusal)).toBeInTheDocument();
    });
});
