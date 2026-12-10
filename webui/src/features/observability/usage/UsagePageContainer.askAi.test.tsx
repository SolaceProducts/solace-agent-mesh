// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { Route, Routes, useLocation } from "react-router-dom";
import { afterAll, afterEach, beforeAll, describe, expect, test } from "vitest";

import { useAgentCards } from "@/api/agent-cards/hooks";

import type { AgentCard } from "@/types";

import { activityMonitorAgentCard, makeAgentCard } from "@/testing/data/agentCards";
import { usageAgentRows, usageModelRows, usageUserRows, usageWorkflowRows } from "@/testing/data/usage";
import { withDefaults } from "@/testing/helpers";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import { usageHandlers } from "@/testing/msw/usageHandlers";

import { UsagePageContainer } from "./UsagePageContainer";

const server = setupServer(...withDefaults(...usageHandlers()));

beforeAll(() => server.listen());
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const ACTIVITY_MONITOR_WIRE_NAME = activityMonitorAgentCard.name;
const orchestratorCard = makeAgentCard({ name: "orchestrator", displayName: "Orchestrator" });

function serveAgentCards(...cards: AgentCard[]) {
    server.use(http.get("*/api/v1/agentCards", () => HttpResponse.json({ data: cards })));
}

function AgentCardsLoaded() {
    const { isSuccess } = useAgentCards();
    return isSuccess ? <span data-testid="agentCardsLoaded" /> : null;
}

function ChatProbe() {
    const state = useLocation().state as Record<string, unknown>;
    return <pre data-testid="chatState">{JSON.stringify(state)}</pre>;
}

function renderUsage(initialPath: string) {
    renderWithProviders(
        <>
            <AgentCardsLoaded />
            <Routes>
                <Route path="/usage" element={<UsagePageContainer />} />
                <Route path="/chat" element={<ChatProbe />} />
            </Routes>
        </>,
        { initialPath }
    );
}

async function chatState() {
    return JSON.parse((await screen.findByTestId("chatState")).textContent ?? "null");
}

describe("Ask AI on the usage dashboard", () => {
    test("is not offered on the page when the Activity Monitor is not among the agent cards", async () => {
        serveAgentCards(orchestratorCard);
        renderUsage("/usage");

        await screen.findByTestId("agentCardsLoaded");
        expect(screen.queryByRole("button", { name: "Ask AI" })).not.toBeInTheDocument();
    });

    test("is not offered in a panel when the Activity Monitor is not among the agent cards", async () => {
        serveAgentCards(orchestratorCard);
        renderUsage(`/usage?detail=agents:id:${usageAgentRows[0].id}`);

        const panel = within(await screen.findByTestId("usageDetailPanel"));
        await panel.findByRole("heading", { name: "Customer Support" });
        await screen.findByTestId("agentCardsLoaded");
        expect(screen.queryByRole("button", { name: "Ask AI", hidden: true })).not.toBeInTheDocument();
    });

    test("opens a new chat with the Activity Monitor, asking what drove the period's cost by the open tab, unsent", async () => {
        serveAgentCards(orchestratorCard, activityMonitorAgentCard);
        renderUsage("/usage?period=last_7_days&type=models");

        await userEvent.click(await screen.findByRole("button", { name: "Ask AI" }));

        expect(await chatState()).toEqual({
            promptText: "Which models drove Agent Mesh's cost in the last 7 days?",
            groupId: "ask-ai",
            groupName: "Ask AI",
            agentName: ACTIVITY_MONITOR_WIRE_NAME,
        });
    });

    test("asks about a custom range by its days", async () => {
        serveAgentCards(makeAgentCard({ name: "Activity Monitor" }));
        const today = new Date().toISOString().slice(0, 10);
        renderUsage(`/usage?period=${today}..${today}`);

        await userEvent.click(await screen.findByRole("button", { name: "Ask AI" }));

        expect((await chatState()).promptText).toBe(`Which agents drove Agent Mesh's cost on ${today}?`);
    });

    test("in a panel, asks about the subject it shows", async () => {
        serveAgentCards(activityMonitorAgentCard);
        const agent = usageAgentRows[0];
        renderUsage(`/usage?period=last_month&detail=agents:id:${agent.id}`);

        const panel = within(await screen.findByTestId("usageDetailPanel"));
        await panel.findByRole("heading", { name: "Customer Support" });
        await userEvent.click(panel.getByRole("button", { name: "Ask AI" }));

        expect((await chatState()).promptText).toBe(`What drove the cost of the agent "Customer Support" (id ${agent.id}) last month?`);
    });

    const namedUser = usageUserRows.find(row => row.id !== null && row.name !== null);
    const bookedWorkflow = usageWorkflowRows.find(row => row.id === null);
    const bookedModel = usageModelRows.find(row => row.id === null);
    test.each([
        { subject: "a named user", detail: `users:id:${namedUser?.id}`, heading: namedUser?.name ?? "", asked: `the user "${namedUser?.name}" (id ${namedUser?.id})` },
        { subject: "a workflow by its booked name", detail: `workflows:name:${bookedWorkflow?.bookedName}`, heading: bookedWorkflow?.name ?? "", asked: `the workflow "${bookedWorkflow?.bookedName}"` },
        { subject: "a model by its booked name", detail: `models:name:${bookedModel?.bookedName}`, heading: bookedModel?.name ?? "", asked: `the model "${bookedModel?.bookedName}"` },
    ])("in the panel of $subject, asks about it as the panel names it", async ({ detail, heading, asked }) => {
        serveAgentCards(activityMonitorAgentCard);
        renderUsage(`/usage?detail=${encodeURIComponent(detail)}`);

        const panel = within(await screen.findByTestId("usageDetailPanel"));
        await panel.findByRole("heading", { name: heading });
        const askAi = panel.getByRole("button", { name: "Ask AI" });
        await waitFor(() => expect(askAi).toBeEnabled());
        await userEvent.click(askAi);

        expect((await chatState()).promptText).toBe(`What drove the cost of ${asked} this month?`);
    });

    test("in a panel, waits for the subject to load before asking about it", async () => {
        serveAgentCards(activityMonitorAgentCard);
        server.use(http.get("*/api/v2/platform/usage/agents/:id", () => new Promise(() => {})));
        renderUsage(`/usage?detail=agents:id:${usageAgentRows[0].id}`);

        const panel = within(await screen.findByTestId("usageDetailPanel"));
        expect(await panel.findByRole("button", { name: "Ask AI" })).toBeDisabled();
    });

    test("in an unknown user's panel, asks about the user by id", async () => {
        serveAgentCards(activityMonitorAgentCard);
        const unknown = usageUserRows.find(row => row.id !== null && row.name === null);
        renderUsage(`/usage?type=users&detail=users:id:${unknown?.id}`);

        const panel = within(await screen.findByTestId("usageDetailPanel"));
        await panel.findByRole("heading", { name: "Unknown user" });
        await userEvent.click(panel.getByRole("button", { name: "Ask AI" }));

        expect((await chatState()).promptText).toBe(`What drove the cost of the user with id ${unknown?.id} this month?`);
    });
});
