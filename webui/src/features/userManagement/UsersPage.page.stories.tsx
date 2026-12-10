// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, screen, userEvent, within } from "storybook/test";

import { CAPABILITIES } from "@/providers/contexts/UserContext";

import { FULL_RBAC_SEED, SEED_SYSTEM_USERS, seedRbacForStory, WITH_SYSTEM_USERS_RBAC_SEED } from "@/testing/data/rbac";
import { withDefaults } from "@/testing/helpers";
import { rbacHandlers } from "@/testing/msw/rbacHandlers";

import { ClaimMappingPage } from "./ClaimMappingPage";
import { RolesPage } from "./RolesPage";
import { USER_MANAGEMENT_ROUTES } from "./routes";
import { SystemUsersPage } from "./SystemUsersPage";
import { UserManagementLayout } from "./UserManagementLayout";
import { UsersPage } from "./UsersPage";

const childRoutes = [
    { path: "roles", element: <RolesPage /> },
    { path: "users", element: <UsersPage /> },
    { path: "service-accounts", element: <SystemUsersPage /> },
    { path: "claim-mapping", element: <ClaimMappingPage /> },
];

const routerValues = (initialPath: string) => ({ routePath: USER_MANAGEMENT_ROUTES.base, children: childRoutes, initialPath });

const meta = {
    title: "User Management/Page",
    component: UserManagementLayout,
    parameters: {
        userContext: { userHasCapability: (capability: string) => capability !== CAPABILITIES.readBudgets },
        msw: { handlers: withDefaults(...rbacHandlers) },
    },
    beforeEach: () => seedRbacForStory(FULL_RBAC_SEED),
} satisfies Meta<typeof UserManagementLayout>;

export default meta;
type Story = StoryObj<typeof meta>;

export const RolesTab: Story = {
    parameters: { routerValues: routerValues(USER_MANAGEMENT_ROUTES.roles) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await canvas.findByText("Administrator");
        expect(canvas.getByRole("button", { name: "Manage Default Roles" })).toBeInTheDocument();
    },
};

export const UsersTab: Story = {
    parameters: { routerValues: routerValues(USER_MANAGEMENT_ROUTES.users) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await canvas.findByText("Alice Anderson");
        expect(canvas.queryByRole("button", { name: "Manage Default Roles" })).not.toBeInTheDocument();
    },
};

export const ClaimsTab: Story = {
    parameters: { routerValues: routerValues(USER_MANAGEMENT_ROUTES.claimMapping) },
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        await canvas.findByText("1dca4db7-9ff1-4fd5-bc28-93755f43c828");
        expect(canvas.queryByRole("button", { name: "Set Claim Key" })).not.toBeInTheDocument();
        expect(canvas.queryByRole("button", { name: "Manage Default Roles" })).not.toBeInTheDocument();
    },
};

export const ServiceAccountsList: Story = {
    parameters: { routerValues: routerValues(USER_MANAGEMENT_ROUTES.systemUsers), featureContext: { service_accounts: true } },
    beforeEach: () => seedRbacForStory(WITH_SYSTEM_USERS_RBAC_SEED),
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        expect(await canvas.findByRole("tab", { name: "Service Accounts (2)" })).toHaveAttribute("aria-selected", "true");
        expect(canvas.getByRole("button", { name: "Create Service Account" })).toBeInTheDocument();
    },
};

const SUPPORT_WEBHOOK_ID = SEED_SYSTEM_USERS[1].id;

const serviceAccountViewHandlers = [
    http.get(`*/api/v2/platform/rbac/serviceAccounts/${SUPPORT_WEBHOOK_ID}`, ({ request }) => {
        if (new URL(request.url).searchParams.get("expand") !== "dependents") return;
        return HttpResponse.json({
            data: {
                dependents: {
                    entrypoints: [
                        { id: "7a000000-0000-4000-8000-000000000001", name: "support-intake", entrypointType: "webhook", saved: true, deployed: true },
                        { id: "7a000000-0000-4000-8000-000000000002", name: "ticket-alerts", entrypointType: "event_mesh", saved: false, deployed: true },
                        { id: "7a000000-0000-4000-8000-000000000003", name: "escalations", entrypointType: "slack", saved: true, deployed: false },
                    ],
                    evaluationExperiments: [{ id: "7b000000-0000-4000-8000-000000000001", name: "nightly-support-evals" }],
                },
            },
        });
    }),
];

export const ServiceAccountView: Story = {
    parameters: {
        routerValues: routerValues(USER_MANAGEMENT_ROUTES.systemUsers),
        featureContext: { service_accounts: true },
        msw: { handlers: withDefaults(...serviceAccountViewHandlers, ...rbacHandlers) },
    },
    beforeEach: () => seedRbacForStory(WITH_SYSTEM_USERS_RBAC_SEED),
    play: async ({ canvasElement }) => {
        const canvas = within(canvasElement);
        const row = (await canvas.findByText("Support Webhook")).closest("tr");
        if (!row) throw new Error("Support Webhook's row not found");
        await userEvent.click(within(row as HTMLElement).getByTestId("userRowMoreTrigger"));
        await userEvent.click(await screen.findByRole("menuitem", { name: "View" }));

        const dialog = within(await screen.findByRole("dialog"));
        await userEvent.click(await dialog.findByRole("button", { name: "Service Account Usage (4)" }));
        expect(dialog.getByText("support-intake")).toBeInTheDocument();
    },
};
