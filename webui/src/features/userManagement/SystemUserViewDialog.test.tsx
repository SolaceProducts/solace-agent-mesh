// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { ServiceAccountDependents, User } from "@/types";

import { SystemUserViewDialog } from "./SystemUserViewDialog";

interface QueryState {
    data?: ServiceAccountDependents;
    isPending: boolean;
    isError: boolean;
}

const query = vi.hoisted(() => ({ dependents: { isPending: true, isError: false } as QueryState }));

vi.mock("@/api/rbac", () => ({ useServiceAccountDependents: () => query.dependents }));

const account: User = { id: "sa-1", displayName: "Support Webhook", sub: "system:support-webhook", provisionedVia: "system", origin: "custom", roles: [] };

const loaded = (data: ServiceAccountDependents): QueryState => ({ data, isPending: false, isError: false });

async function openUsage(heading: string) {
    renderWithProviders(<SystemUserViewDialog user={account} roleById={new Map()} showBudget={false} onOpenChange={vi.fn()} />);
    await userEvent.click(screen.getByRole("button", { name: heading }));
}

describe("SystemUserViewDialog usage", () => {
    beforeEach(() => {
        query.dependents = loaded({ entrypoints: [], evaluationExperiments: [] });
    });

    test("lists entrypoints and experiments in one list sorted by name, with usage help where the entrypoint is not deployed as it is saved, or names the account without using it", async () => {
        query.dependents = loaded({
            entrypoints: [
                { id: "e1", name: "zeta", entrypointType: "webhook", saved: true, deployed: true },
                { id: "e2", name: "alpha", entrypointType: "event_mesh", saved: false, deployed: true },
                { id: "e3", name: "Beta", entrypointType: "slack", saved: true, deployed: false },
                { id: "e4", name: "gamma", entrypointType: "teams", saved: false, deployed: false },
            ],
            evaluationExperiments: [{ id: "x1", name: "delta" }],
        });

        await openUsage("Service Account Usage (5)");

        const rows = screen.getAllByRole("listitem");
        expect(rows.map(row => row.textContent)).toEqual(["alphaEvent Mesh Entrypoint", "BetaSlack Entrypoint", "deltaExperiment", "gammaMicrosoft Teams Entrypoint", "zetaWebhook Entrypoint"]);
        expect(rows.map(row => within(row).queryByRole("button")?.getAttribute("aria-label") ?? null)).toEqual(["alpha usage details", "Beta usage details", null, "gamma usage details", null]);

        act(() => within(rows[0]).getByRole("button", { name: "alpha usage details" }).focus());
        expect(await screen.findByText("The saved entrypoint configuration doesn't use this service account, but the deployed entrypoint does. Redeploy the entrypoint to stop using this service account.")).toBeInTheDocument();
        act(() => within(rows[1]).getByRole("button", { name: "Beta usage details" }).focus());
        expect(await screen.findByText("The saved entrypoint configuration uses this service account. Deploy the entrypoint to start using it.")).toBeInTheDocument();
        act(() => within(rows[3]).getByRole("button", { name: "gamma usage details" }).focus());
        expect(await screen.findByText("This entrypoint names this service account as its Run As but doesn't use it. To clear the Run As, open the entrypoint and save it.")).toBeInTheDocument();
    });

    test("a failed load replaces the count with an error icon and shows an error banner instead of earlier rows", async () => {
        query.dependents = { data: { entrypoints: [{ id: "e1", name: "zeta", entrypointType: "webhook", saved: true, deployed: true }], evaluationExperiments: [] }, isPending: false, isError: true };

        await openUsage("Service Account Usage The entrypoints and experiments that run as this service account could not be loaded.");

        expect(screen.getByRole("alert")).toHaveTextContent("The entrypoints and experiments that run as this service account could not be loaded.");
        expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
        expect(screen.queryByText("No entrypoints or experiments run as this service account.")).not.toBeInTheDocument();
    });
});
