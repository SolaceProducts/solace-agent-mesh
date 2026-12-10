// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test } from "vitest";

import type { ModelConfig, ModelPricing } from "@/api/models/types";

import { anthropicModelConfig, typesafeDecisionModelConfig } from "@/testing/data/models";
import { savedModelV2, toModelV2, toSupportedModelV2 } from "@/testing/data/modelsV2";
import { StoryProvider } from "@/testing/providers/StoryProvider";

import { ModelEditPage } from "./ModelEditPage";

const server = setupServer();

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const MODEL_PATH = "*/api/v2/platform/models/:id";
const SUPPORTED_MODELS_PATH = "*/api/v2/platform/providers/:provider/models";
const CATALOG_PATH = "*/api/internal/platform/modelCatalog/entry";

const catalogPricing: ModelPricing = { input: "3", output: "15", cacheRead: "0.3", cacheWrite: "3.75" };

const catalogEntry = {
    dataAsOf: "2026-11-20T08:30:00.000Z",
    catalogModelId: "anthropic/claude-3-5-sonnet",
    pricing: catalogPricing,
    maxInputTokens: 200000,
};

const haikuPricing: ModelPricing = { input: "1", output: "5", cacheRead: "0.1", cacheWrite: "1.25" };
const haikuEntry = { ...catalogEntry, catalogModelId: "anthropic/claude-3-5-haiku", pricing: haikuPricing, maxInputTokens: 100000 };

const catalogMiss = () => HttpResponse.json({ message: "The model catalog has no entry for this model", errorId: "test-catalog-miss" }, { status: 404 });

function serveCatalog(response: (search: string) => Response) {
    const lookups: string[] = [];
    server.use(
        http.get(CATALOG_PATH, ({ request }) => {
            const search = new URL(request.url).search;
            lookups.push(search);
            return response(search);
        })
    );
    return lookups;
}

const catalogByName = (search: string) => (search.includes("modelName=claude-3-5-haiku&") ? HttpResponse.json(haikuEntry) : HttpResponse.json(catalogEntry));

function serveModel(model: ModelConfig, patched?: { body: Record<string, unknown> | null }) {
    server.use(
        http.get(MODEL_PATH, () => HttpResponse.json({ data: toModelV2(model) })),
        http.put("*/api/v2/platform/models/testConnection", () => HttpResponse.json({ data: { success: true, message: null, errorClass: null } })),
        http.patch(MODEL_PATH, async ({ request, params }) => {
            const body = (await request.json()) as Record<string, unknown>;
            if (patched) patched.body = body;
            return HttpResponse.json({ data: savedModelV2(String(params.id), body, model) });
        }),
        http.put(SUPPORTED_MODELS_PATH, ({ params }) =>
            HttpResponse.json({
                data: [
                    { id: "claude-3-5-sonnet", label: "Claude 3.5 Sonnet" },
                    { id: "claude-3-5-haiku", label: "Claude 3.5 Haiku" },
                    { id: "claude-unlisted", label: "Claude Unlisted" },
                ].map(toSupportedModelV2(String(params.provider))),
                meta: { pagination: { pageNumber: 1, pageSize: 100, count: 3, totalPages: 1, nextPage: null } },
            })
        )
    );
}

function renderPage(path: string, route: string) {
    return render(
        <StoryProvider>
            <MemoryRouter initialEntries={[path]}>
                <Routes>
                    <Route path={route} element={<ModelEditPage />} />
                </Routes>
            </MemoryRouter>
        </StoryProvider>
    );
}

const renderEditPage = () => renderPage(`/models/${anthropicModelConfig.id}/edit`, "/models/:id/edit");
const renderCreatePage = () => renderPage("/models/new/edit", "/models/new/edit");

const banner = () => screen.findByTestId("model-catalog-suggestion", {}, { timeout: 3000 });
const inputRate = () => screen.getByLabelText(/Input Price/) as HTMLInputElement;
const outputRate = () => screen.getByLabelText(/Output Price/) as HTMLInputElement;
const cacheReadRate = () => screen.getByLabelText(/Cache Read Price/) as HTMLInputElement;
const cacheWriteRate = () => screen.getByLabelText(/Cache Write Price/) as HTMLInputElement;
const maxInputTokens = () => document.querySelector('input[name="maxInputTokens"]') as HTMLInputElement;

const FILLED_PRICES_TEXT = "Prices pre-filled from public list prices as of Nov 20, 2026. Saved prices stay as entered and do not update when list prices change. Check them against your provider's rates.";
const FILLED_TOKENS_HELP = "Context window pre-filled from public model data as of Nov 20, 2026. Adjust it to override.";

function expectFilledFromCatalog() {
    expect(inputRate().value).toBe("3.00");
    expect(outputRate().value).toBe("15.00");
    expect(cacheReadRate().value).toBe("0.30");
    expect(cacheWriteRate().value).toBe("3.75");
    expect(maxInputTokens().value).toBe("200000");
    expect(screen.getByText(FILLED_TOKENS_HELP)).toBeInTheDocument();
}

async function waitForLookups(lookups: string[], count = 1) {
    await waitFor(() => expect(lookups.length).toBe(count), { timeout: 3000 });
}

type User = ReturnType<typeof userEvent.setup>;

async function chooseProvider(user: User, label: string) {
    await user.click(screen.getAllByRole("combobox")[0]);
    await user.click(await screen.findByText(label));
    await waitFor(() => expect(document.querySelector('input[name="apiKey"]')).toBeTruthy());
    await user.type(document.querySelector('input[name="apiKey"]') as HTMLInputElement, "sk-test-key");
}

async function chooseModel(user: User, name: string) {
    await user.click(await screen.findByPlaceholderText(/Type or select a model/i));
    await user.click(await screen.findByText(name));
}

async function startAddingAnthropicModel(user: User) {
    renderCreatePage();
    await screen.findAllByText("Add Model");
    await chooseProvider(user, "Anthropic");
}

describe("ModelEditPage - catalog suggestions on Add Model", () => {
    beforeEach(() => {
        serveModel(anthropicModelConfig);
    });

    test("fills blank prices and the context window once a model is chosen", async () => {
        const lookups = serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);

        await chooseModel(user, "claude-3-5-sonnet");

        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
        expect(lookups).toEqual(["?provider=anthropic&modelName=claude-3-5-sonnet&modelType=chat"]);
        expectFilledFromCatalog();
    });

    test("shows the pre-filled notice above the price fields", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);

        await chooseModel(user, "claude-3-5-sonnet");

        const notice = await banner();
        expect(notice.compareDocumentPosition(inputRate()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
        expect(screen.getByTestId("model-pricing-fields")).toContainElement(notice);
    });

    test("offers the catalog's prices once a pre-filled price is edited, and applies them on request", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);

        await user.clear(inputRate());
        await user.type(inputRate(), "9");

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output, with $0.30 cache read and $3.75 cache write, per 1M tokens.");
        expect(await banner()).not.toHaveTextContent("pre-filled");

        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expect(inputRate().value).toBe("3.00");
        expect(outputRate().value).toBe("15.00");
    });

    test("says the prices are pre-filled again when an edited price is typed back", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        await banner();
        await user.clear(inputRate());
        await user.type(inputRate(), "9");
        expect(await screen.findByRole("button", { name: "Apply" })).toBeInTheDocument();

        await user.clear(inputRate());
        await user.type(inputRate(), "3");

        await waitFor(() => expect(screen.getByTestId("model-catalog-suggestion")).toHaveTextContent(FILLED_PRICES_TEXT));
        expect(screen.queryByRole("button", { name: "Apply" })).toBeNull();
    });

    test("stops saying the context window is pre-filled once it is edited", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await screen.findByText(FILLED_TOKENS_HELP)).toBeInTheDocument();

        await user.clear(maxInputTokens());
        await user.type(maxInputTokens(), "100000");

        await waitFor(() => expect(screen.queryByText(FILLED_TOKENS_HELP)).toBeNull());
    });

    test("replaces prices and a context window typed before the first model is chosen", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await user.type(inputRate(), "9");
        await user.type(outputRate(), "9");
        await user.type(maxInputTokens(), "50000");

        await chooseModel(user, "claude-3-5-sonnet");

        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
        expectFilledFromCatalog();
    });

    test("keeps a price typed while the catalog is still answering and offers the catalog's prices instead", async () => {
        let releaseAnswer = () => {};
        const answered = new Promise<void>(resolve => {
            releaseAnswer = resolve;
        });
        const lookups: string[] = [];
        server.use(
            http.get(CATALOG_PATH, async ({ request }) => {
                lookups.push(new URL(request.url).search);
                await answered;
                return HttpResponse.json(catalogEntry);
            })
        );
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        await waitForLookups(lookups);
        await user.type(inputRate(), "9");

        releaseAnswer();

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output");
        expect(inputRate().value).toBe("9");
        expect(maxInputTokens().value).toBe("200000");
    });

    test("fills the next model's values when the model changes and the fields still hold the last fill", async () => {
        const lookups = serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);

        await chooseModel(user, "claude-3-5-haiku");

        await waitFor(() => expect(inputRate().value).toBe("1.00"));
        expect(lookups).toEqual(["?provider=anthropic&modelName=claude-3-5-sonnet&modelType=chat", "?provider=anthropic&modelName=claude-3-5-haiku&modelType=chat"]);
        expect(outputRate().value).toBe("5.00");
        expect(cacheReadRate().value).toBe("0.10");
        expect(cacheWriteRate().value).toBe("1.25");
        expect(maxInputTokens().value).toBe("100000");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
    });

    test("replaces a price edited since its fill with the next model's when the model changes", async () => {
        serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
        await user.clear(inputRate());
        await user.type(inputRate(), "9");

        await chooseModel(user, "claude-3-5-haiku");

        await waitFor(() => expect(inputRate().value).toBe("1.00"));
        expect(maxInputTokens().value).toBe("100000");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
        expect(screen.queryByRole("button", { name: "Apply" })).toBeNull();
    });

    test("keeps a price edited since its fill when the model changes to one the catalog does not list", async () => {
        const lookups = serveCatalog(search => (search.includes("modelName=claude-unlisted&") ? catalogMiss() : HttpResponse.json(catalogEntry)));
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
        await user.clear(inputRate());
        await user.type(inputRate(), "9");

        await chooseModel(user, "claude-unlisted");

        await waitForLookups(lookups, 2);
        await waitFor(() => expect(maxInputTokens().value).toBe(""));
        expect(inputRate().value).toBe("9.00");
        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
    });

    test("clears the values it filled when the model changes to one the catalog does not list", async () => {
        const lookups = serveCatalog(search => (search.includes("modelName=claude-unlisted&") ? catalogMiss() : HttpResponse.json(catalogEntry)));
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);

        await chooseModel(user, "claude-unlisted");

        await waitForLookups(lookups, 2);
        await waitFor(() => expect(inputRate().value).toBe(""));
        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
        expect(outputRate().value).toBe("");
        expect(maxInputTokens().value).toBe("");
        expect(screen.queryByText(FILLED_TOKENS_HELP)).toBeNull();
    });

    test("does not look the old model name up under a new provider", async () => {
        const lookups = serveCatalog(catalogByName);
        const user = userEvent.setup();
        await startAddingAnthropicModel(user);
        await chooseModel(user, "claude-3-5-sonnet");
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);

        await chooseProvider(user, "OpenAI");

        await waitFor(() => expect(inputRate().value).toBe(""));
        await new Promise(resolve => setTimeout(resolve, 700));
        expect(lookups).toEqual(["?provider=anthropic&modelName=claude-3-5-sonnet&modelType=chat"]);
        expect(inputRate().value).toBe("");
        expect(maxInputTokens().value).toBe("");
        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
    });
});

describe("ModelEditPage - catalog suggestions on Edit Model", () => {
    test("offers an unpriced model the catalog's prices, leaves them blank until applied and fills its blank context window", async () => {
        serveModel(anthropicModelConfig);
        serveCatalog(() => HttpResponse.json(catalogEntry));
        renderEditPage();
        const user = userEvent.setup();
        await screen.findAllByText("Edit anthropic-model");

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output, with $0.30 cache read and $3.75 cache write, per 1M tokens.");
        expect(inputRate().value).toBe("");
        expect(outputRate().value).toBe("");
        await waitFor(() => expect(maxInputTokens().value).toBe("200000"));
        expect(screen.getByText(FILLED_TOKENS_HELP)).toBeInTheDocument();

        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expectFilledFromCatalog();
    });

    test("offers the catalog's prices to a model priced differently, applies them on request and leaves its context window alone", async () => {
        serveModel({ ...anthropicModelConfig, pricing: { input: "1", output: "2", cacheRead: null, cacheWrite: null }, maxInputTokens: 100000 });
        serveCatalog(() => HttpResponse.json(catalogEntry));
        renderEditPage();
        const user = userEvent.setup();
        await screen.findAllByText("Edit anthropic-model");

        const offer = await banner();
        expect(offer).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output, with $0.30 cache read and $3.75 cache write, per 1M tokens.");
        expect(offer).not.toHaveTextContent("context window");
        expect(inputRate().value).toBe("1.00");
        expect(outputRate().value).toBe("2.00");
        expect(maxInputTokens().value).toBe("100000");

        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expect(inputRate().value).toBe("3.00");
        expect(outputRate().value).toBe("15.00");
        expect(cacheReadRate().value).toBe("0.30");
        expect(cacheWriteRate().value).toBe("3.75");
        expect(maxInputTokens().value).toBe("100000");
        expect(screen.queryByText(FILLED_TOKENS_HELP)).toBeNull();
    });

    test("applying offered prices leaves a context window edited since its fill alone", async () => {
        serveModel({ ...anthropicModelConfig, pricing: { input: "1", output: "2", cacheRead: null, cacheWrite: null } });
        serveCatalog(() => HttpResponse.json(catalogEntry));
        renderEditPage();
        const user = userEvent.setup();
        await screen.findAllByText("Edit anthropic-model");
        await banner();
        await waitFor(() => expect(maxInputTokens().value).toBe("200000"));
        await user.clear(maxInputTokens());
        await user.type(maxInputTokens(), "100000");

        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expect(inputRate().value).toBe("3.00");
        expect(maxInputTokens().value).toBe("100000");
    });

    test("applies a decision model's offered prices, a free output rate included, but never cache rates or a context window, which its form does not offer", async () => {
        const patched = { body: null as Record<string, unknown> | null };
        serveModel(typesafeDecisionModelConfig, patched);
        const lookups = serveCatalog(() => HttpResponse.json({ ...catalogEntry, catalogModelId: "gateway/typesafe-ai/jev-1.13.0", pricing: { input: "0.042", output: "0", cacheRead: "0.01", cacheWrite: "0.05" }, maxInputTokens: 64000 }));
        renderPage(`/models/${typesafeDecisionModelConfig.id}/edit`, "/models/:id/edit");
        const user = userEvent.setup();
        await screen.findAllByText("Edit jev");

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $0.042 input and $0.00 output per 1M tokens.");
        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expect(lookups).toEqual(["?provider=typesafe&modelName=jev-1.13.0&modelType=decision"]);
        expect(inputRate().value).toBe("0.042");
        expect(outputRate().value).toBe("0.00");
        expect(maxInputTokens()).toBeNull();

        await user.click(screen.getByRole("button", { name: /Save/i }));

        await waitFor(() => expect(patched.body).not.toBeNull());
        expect(patched.body).toMatchObject({ maxInputTokens: null, pricing: { input: "0.042", output: "0.00", cacheRead: null, cacheWrite: null } });
    });

    test("replaces a saved model's own prices and context window when its model name changes", async () => {
        serveModel({ ...anthropicModelConfig, modelName: "claude-3-5-sonnet", pricing: { input: "1", output: "2", cacheRead: null, cacheWrite: null }, maxInputTokens: 50000 });
        serveCatalog(catalogByName);
        renderEditPage();
        const user = userEvent.setup();
        await screen.findAllByText("Edit anthropic-model");
        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output");
        expect(maxInputTokens().value).toBe("50000");

        await chooseModel(user, "claude-3-5-haiku");

        await waitFor(() => expect(maxInputTokens().value).toBe("100000"));
        expect(inputRate().value).toBe("1.00");
        expect(outputRate().value).toBe("5.00");
        expect(cacheReadRate().value).toBe("0.10");
        expect(screen.getByText(FILLED_TOKENS_HELP)).toBeInTheDocument();
        expect(await banner()).toHaveTextContent(FILLED_PRICES_TEXT);
    });

    test("keeps a saved model's own prices and offers the catalog's when the catalog's answer is already cached from an earlier visit", async () => {
        serveModel({ ...anthropicModelConfig, pricing: { ...catalogPricing, cacheRead: "0.5" }, maxInputTokens: 50000 });
        const lookups = serveCatalog(() => HttpResponse.json(catalogEntry));
        const firstVisit = renderEditPage();
        await screen.findAllByText("Edit anthropic-model");
        await banner();
        firstVisit.unmount();

        renderEditPage();
        await screen.findAllByText("Edit anthropic-model");

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output, with $0.30 cache read and $3.75 cache write, per 1M tokens.");
        expect(lookups).toHaveLength(1);
        expect(cacheReadRate().value).toBe("0.50");
        expect(maxInputTokens().value).toBe("50000");
        expect(screen.getByRole("button", { name: "Apply" })).toBeInTheDocument();
    });

    test("shows nothing when the catalog cannot be read", async () => {
        serveModel(anthropicModelConfig);
        const lookups = serveCatalog(() => HttpResponse.json({ message: "Unable to read the model catalog", errorId: "test-catalog-down" }, { status: 500 }));
        renderEditPage();
        await screen.findAllByText("Edit anthropic-model");

        await waitForLookups(lookups);

        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
        expect(screen.queryByRole("alert")).toBeNull();
        expect(inputRate().value).toBe("");
        expect(maxInputTokens().value).toBe("");
    });

    test("shows nothing for a model already priced as the catalog lists", async () => {
        serveModel({ ...anthropicModelConfig, pricing: catalogPricing, maxInputTokens: 200000 });
        const lookups = serveCatalog(() => HttpResponse.json(catalogEntry));
        renderEditPage();
        await screen.findAllByText("Edit anthropic-model");

        await waitForLookups(lookups);

        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
        expect(inputRate().value).toBe("3.00");
        expect(screen.queryByText(FILLED_TOKENS_HELP)).toBeNull();
    });

    test("offers the catalog's prices once a model priced as the catalog lists is edited", async () => {
        serveModel({ ...anthropicModelConfig, pricing: catalogPricing, maxInputTokens: 200000 });
        const lookups = serveCatalog(() => HttpResponse.json(catalogEntry));
        renderEditPage();
        const user = userEvent.setup();
        await screen.findAllByText("Edit anthropic-model");
        await waitForLookups(lookups);
        await waitFor(() => expect(inputRate().value).toBe("3.00"));

        await user.clear(outputRate());
        await user.type(outputRate(), "20");

        expect(await banner()).toHaveTextContent("Public list prices as of Nov 20, 2026: $3.00 input and $15.00 output");
        await user.click(screen.getByRole("button", { name: "Apply" }));

        await waitFor(() => expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull());
        expect(outputRate().value).toBe("15.00");
    });

    test("shows nothing when the catalog has no entry", async () => {
        serveModel(anthropicModelConfig);
        const lookups = serveCatalog(catalogMiss);
        renderEditPage();
        await screen.findAllByText("Edit anthropic-model");

        await waitForLookups(lookups);

        expect(screen.queryByTestId("model-catalog-suggestion")).toBeNull();
        expect(inputRate().value).toBe("");
        expect(maxInputTokens().value).toBe("");
    });
});
