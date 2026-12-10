// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { useAgents } from "@/api/agents";
import { useWorkflowsQuery } from "@/api/workflows";

import type { RBACRole } from "@/types/rbac";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { RoleFormDialog } from "./RoleFormDialog";

const updateRole = vi.fn().mockResolvedValue(undefined);
const createRole = vi.fn().mockResolvedValue(undefined);

type AgentsQueryResult = ReturnType<typeof useAgents>;
type WorkflowsQueryResult = ReturnType<typeof useWorkflowsQuery>;
const asAgentsResult = (partial: Pick<AgentsQueryResult, "data" | "isLoading">) => partial as unknown as AgentsQueryResult;
const asWorkflowsResult = (partial: Pick<WorkflowsQueryResult, "data" | "isLoading">) => partial as unknown as WorkflowsQueryResult;

const defaultAgentsResult = asAgentsResult({ data: [{ id: "hr", name: "HR Assistant", description: "" }], isLoading: false });
const defaultWorkflowsResult = asWorkflowsResult({ data: [], isLoading: false });

vi.mock("@/api/rbac", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/rbac")>()),
    useCreateRoleMutation: () => ({ mutateAsync: createRole, isPending: false }),
    useUpdateRoleMutation: () => ({ mutateAsync: updateRole, isPending: false }),
    useRoles: () => ({ data: [], isPending: false }),
    useScopeCatalog: () => scopeCatalogResult,
}));
const { SCOPE_CATALOG } = await vi.hoisted(async () => import("@/testing/data/scopeCatalog"));
const scopeCatalogResult = { data: SCOPE_CATALOG, isPending: false, isError: false };
vi.mock("@/api/agents", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/agents")>()),
    useAgents: vi.fn(() => defaultAgentsResult),
}));
vi.mock("@/api/workflows", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/workflows")>()),
    useWorkflowsQuery: vi.fn(() => defaultWorkflowsResult),
}));

const role: RBACRole = {
    id: "r1",
    name: "Feedback Only",
    description: "",
    origin: "custom",
    scopes: ["agent:hr:read_feedback", "agent:*:read_feedback"],
    inherits: [],
    createdBy: "",
    updatedBy: "",
    createdAt: "",
    updatedAt: "",
};

describe("RoleFormDialog — Can use is always granted", () => {
    beforeEach(() => {
        updateRole.mockClear();
    });

    afterEach(() => {
        vi.mocked(useAgents).mockReturnValue(defaultAgentsResult);
        vi.mocked(useWorkflowsQuery).mockReturnValue(defaultWorkflowsResult);
    });

    test("with the flag on, saving adds invoke for every displayed card, only the wildcard where an All card already covers it", async () => {
        const user = userEvent.setup();
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={role} />, { featureFlags: { feedback_management: true } });

        await user.click(await screen.findByRole("button", { name: "Save" }));

        expect(updateRole).toHaveBeenCalledTimes(1);
        const scopes = updateRole.mock.calls[0][0].changes.scopes as string[];
        expect(scopes).toEqual(expect.arrayContaining(["agent:hr:read_feedback", "agent:*:read_feedback", "agent:*:invoke"]));
        expect(scopes).not.toContain("agent:hr:invoke");
    });

    test("with the flag off, saving leaves the scopes exactly as loaded", async () => {
        const user = userEvent.setup();
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={role} />);

        await user.click(await screen.findByRole("button", { name: "Save" }));

        expect(updateRole.mock.calls[0][0].changes.scopes).toEqual(["agent:hr:read_feedback", "agent:*:read_feedback"]);
    });

    test("with the flag on, opening a role that holds only a feedback grant shows the auto-added invoke scope on the Scopes tab before saving", async () => {
        const user = userEvent.setup();
        const feedbackOnlyRole: RBACRole = { ...role, scopes: ["agent:hr:read_feedback"] };
        vi.mocked(useAgents).mockReturnValue(asAgentsResult({ data: [], isLoading: false }));
        vi.mocked(useWorkflowsQuery).mockReturnValue(asWorkflowsResult({ data: [], isLoading: false }));
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={feedbackOnlyRole} />, { featureFlags: { feedback_management: true } });

        await user.click(await screen.findByRole("tab", { name: "Scopes" }));

        expect(await screen.findByText("agent:hr:invoke")).toBeInTheDocument();
    });

    test("with scope editing on, the invoke scope implied by a saved feedback grant is not marked To Be Added", async () => {
        const user = userEvent.setup();
        const feedbackOnlyRole: RBACRole = { ...role, scopes: ["agent:hr:read_feedback"] };
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={feedbackOnlyRole} />, { featureFlags: { feedback_management: true, service_accounts: true } });

        await user.click(await screen.findByRole("tab", { name: "Scopes" }));

        expect(await screen.findByText("agent:hr:invoke")).toBeInTheDocument();
        expect(screen.queryByText("To Be Added")).not.toBeInTheDocument();
    });

    test("with scope editing on, an invoke scope removed on the Scopes tab once its feedback grant is gone stays out of the saved role", async () => {
        const user = userEvent.setup();
        const usesHr: RBACRole = { ...role, scopes: ["agent:hr:invoke", "agent:hr:read_feedback", "connector:*:read"] };
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={usesHr} />, { featureFlags: { feedback_management: true, service_accounts: true } });
        await user.click(await screen.findByRole("tab", { name: "Scopes" }));

        expect(screen.queryByRole("button", { name: "Remove agent:hr:invoke" })).not.toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Remove agent:hr:read_feedback" }));
        await user.click(screen.getByRole("button", { name: "Remove agent:hr:invoke" }));
        expect(screen.getAllByText("To Be Removed")).toHaveLength(2);
        await user.click(screen.getByRole("button", { name: "Save" }));

        expect(updateRole.mock.calls[0][0].changes.scopes).toEqual(["connector:*:read"]);
    });

    test("when the workflows fail to load, the Access tab says so and Retry asks for agents and workflows again", async () => {
        const user = userEvent.setup();
        const refetchAgents = vi.fn().mockResolvedValue(undefined);
        const refetchWorkflows = vi.fn().mockResolvedValue(undefined);
        vi.mocked(useAgents).mockReturnValue({ ...defaultAgentsResult, error: null, refetch: refetchAgents } as unknown as AgentsQueryResult);
        vi.mocked(useWorkflowsQuery).mockReturnValue({ data: undefined, isLoading: false, error: new Error("Service unavailable"), refetch: refetchWorkflows } as unknown as WorkflowsQueryResult);
        renderWithProviders(<RoleFormDialog open onOpenChange={() => {}} role={role} />);

        expect(await screen.findByText("Agents and workflows couldn't be loaded.")).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Retry" }));

        expect(refetchAgents).toHaveBeenCalledOnce();
        expect(refetchWorkflows).toHaveBeenCalledOnce();
    });
});
