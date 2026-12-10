// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { afterAll, afterEach, beforeAll, describe, expect, test, vi } from "vitest";

vi.mock("@/hooks", async importActual => ({ ...(await importActual<typeof import("@/hooks")>()), useIsArtifactSharingEnabled: () => false }));

import { ArtifactPage } from "./ArtifactPage";

const SESSION = "3f1c2b8e-6a4d-4e2f-9b1a-2c3d4e5f6a7b";
const NOTES = "# Shift notes\n\nAll tents restocked.";

const server = setupServer(
    http.get("*/api/v1/sessions/:id", () => HttpResponse.json({ id: SESSION, agentId: "OrchestratorAgent" })),
    http.get("*/api/v1/artifacts/:sessionId", () => HttpResponse.json({ data: [{ filename: "notes.md", mimeType: "text/markdown", size: NOTES.length, lastModified: "2026-12-01T00:00:00Z" }] })),
    http.get("*/api/v1/artifacts/:sessionId/:filename/versions", () => HttpResponse.json({ data: [0] })),
    http.get("*/api/v1/artifacts/:sessionId/:filename/versions/:version", () => new HttpResponse(NOTES, { headers: { "Content-Type": "text/markdown" } }))
);

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

describe("ArtifactPage on its own route", () => {
    test("renders a markdown artifact with only the providers its route gets, and links back to its chat", async () => {
        render(
            <QueryClientProvider client={new QueryClient()}>
                <MemoryRouter initialEntries={[`/artifact/${SESSION}/notes.md`]}>
                    <Routes>
                        <Route path="/artifact/:sessionId/:filename" element={<ArtifactPage />} />
                    </Routes>
                </MemoryRouter>
            </QueryClientProvider>
        );

        expect(await screen.findByText("All tents restocked.")).toBeInTheDocument();
        expect(screen.getByRole("heading", { name: "notes.md" })).toBeInTheDocument();
        expect(await screen.findByRole("button", { name: /go to chat/i })).toBeInTheDocument();
    });
});
