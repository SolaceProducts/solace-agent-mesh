// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import type { ReactElement } from "react";
import { Route, Routes } from "react-router-dom";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { CAPABILITIES } from "@/providers/contexts/UserContext";

import { mockApiUserBudgets } from "@/testing/data";
import { BUDGET_RBAC_SEED, FULL_RBAC_SEED, MANY_USERS_SEED, seedRbacForStory, WITH_SYSTEM_USERS_RBAC_SEED } from "@/testing/data/rbac";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import { budgetsListErrorHandler, budgetsListHandler } from "@/testing/msw/budgetHandlers";
import { rbacHandlers } from "@/testing/msw/rbacHandlers";

import { USER_MANAGEMENT_ROUTES } from "./routes";
import { SystemUsersPage } from "./SystemUsersPage";
import { UsersPage } from "./UsersPage";

const server = setupServer(budgetsListHandler(mockApiUserBudgets), ...rbacHandlers);
const requestedUrls: URL[] = [];

beforeAll(() => {
    server.listen({ onUnhandledFrame: "bypass" });
    server.events.on("request:start", ({ request }) => requestedUrls.push(new URL(request.url)));
});
beforeEach(() => seedRbacForStory(FULL_RBAC_SEED));
afterEach(() => {
    server.resetHandlers();
    requestedUrls.length = 0;
});
afterAll(() => server.close());

function renderPage({ readBudgets, systemUsersTab = false, page = <UsersPage />, initialPath }: { readBudgets: boolean; systemUsersTab?: boolean; page?: ReactElement; initialPath?: string }) {
    renderWithProviders(<QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>{page}</QueryClientProvider>, {
        initialPath,
        featureFlags: { service_accounts: systemUsersTab },
        userContextValues: { userHasCapability: (capability: string) => readBudgets || capability !== CAPABILITIES.readBudgets },
    });
}

function usersRequests(): URL[] {
    return requestedUrls.filter(u => u.pathname.endsWith("/platform/users"));
}

describe("UsersPage budgets", () => {
    test("with budgets enabled, asks for each user's budget and shows the columns", async () => {
        renderPage({ readBudgets: true });
        await screen.findByText("Alice Anderson");
        expect(usersRequests().length).toBeGreaterThan(0);
        expect(usersRequests().every(u => u.searchParams.get("expand") === "budget")).toBe(true);
        expect(screen.getByRole("columnheader", { name: "Budget" })).toBeInTheDocument();
    });

    test("without budget read, sends no expand and shows no budget columns", async () => {
        renderPage({ readBudgets: false });
        await screen.findByText("Alice Anderson");
        expect(usersRequests().length).toBeGreaterThan(0);
        expect(usersRequests().some(u => u.searchParams.has("expand"))).toBe(false);
        expect(screen.queryByRole("columnheader", { name: "Budget" })).not.toBeInTheDocument();
    });
});

describe("UsersPage budget filter", () => {
    beforeEach(() => {
        Element.prototype.scrollIntoView = vi.fn();
        Element.prototype.hasPointerCapture = vi.fn(() => false);
        Element.prototype.releasePointerCapture = vi.fn();
    });

    const chooseBudget = async (name: string) => {
        await userEvent.click(screen.getByRole("combobox", { name: "Filter by budget" }));
        await userEvent.click(await screen.findByRole("option", { name }));
    };

    test("changing it starts again from page 1, and Clear Filters resets it", async () => {
        const onEngineering = Object.fromEntries((MANY_USERS_SEED.users ?? []).map(user => [user.id, "budget-engineering"]));
        seedRbacForStory({ ...MANY_USERS_SEED, ...BUDGET_RBAC_SEED, budgetByUser: onEngineering });
        renderPage({ readBudgets: true });
        await screen.findByText("User 001");
        await userEvent.click(screen.getByLabelText("Go to next page"));
        await screen.findByText("User 021");

        await chooseBudget("Engineering");
        expect(await screen.findByText("User 001")).toBeInTheDocument();

        await chooseBudget("Standard Monthly Default");
        expect(await screen.findByText("No Users Match Your Filters")).toBeInTheDocument();
        await userEvent.click(screen.getByRole("button", { name: "Clear Filters" }));
        expect(await screen.findByText("User 001")).toBeInTheDocument();
        expect(screen.getByRole("combobox", { name: "Filter by budget" })).toHaveTextContent("Any Budget");
    });

    test("when the budgets fail to load, the users still list and the filter is disabled", async () => {
        seedRbacForStory({ ...FULL_RBAC_SEED, ...BUDGET_RBAC_SEED });
        server.use(budgetsListErrorHandler);
        renderPage({ readBudgets: true });
        expect(await screen.findByText("Couldn't load budgets. The budget filter is unavailable.")).toBeInTheDocument();
        expect(screen.getByRole("combobox", { name: "Filter by budget" })).toBeDisabled();
        expect(within(screen.getByText("Alice Anderson").closest("tr")!).getByText("Engineering")).toBeInTheDocument();
    });
});

const veraTwo = (roles: { roleId: string; source: "direct"; manageable: boolean }[] = []) => ({
    id: "u-v2",
    type: "user",
    displayName: "Vera Two",
    userName: null,
    email: "vera@example.com",
    issuer: null,
    sub: null,
    oidcProvider: null,
    provisionedVia: "jit",
    active: true,
    groups: [],
    roles,
    lastLoginTime: null,
    createdBy: null,
    updatedBy: null,
    createdTime: "2026-01-02T03:04:05.678Z",
    updatedTime: "2026-01-02T03:04:05.678Z",
    budget: null,
    budgetTopUp: null,
    effectiveBudgetAmount: null,
});

const v2Page = (data: unknown[]) => ({ data, meta: { pagination: { pageNumber: 1, count: data.length, pageSize: 100, nextPage: null, totalPages: 1 } } });

describe("UsersPage", () => {
    test.each([false, true])("with budget read %s, lists users from /api/v2", async readBudgets => {
        server.use(
            http.get("*/api/v2/platform/rbac/roles", () => HttpResponse.json(v2Page([]))),
            http.get("*/api/v2/platform/users", () => HttpResponse.json(v2Page([veraTwo()])))
        );

        renderPage({ readBudgets });

        await screen.findByText("Vera Two");
        expect(usersRequests().map(u => u.pathname)).toEqual(expect.arrayContaining(["/api/v2/platform/users"]));
        expect(usersRequests().every(u => u.searchParams.has("expand") === readBudgets)).toBe(true);
    });
    describe("role chips", () => {
        const roleId = "3f2a6c1e-8b7d-5e4f-9a0b-1c2d3e4f5a6b";
        const role = { id: roleId, type: "role", name: "Auditor", description: null, scopes: [], inherits: [], origin: "custom", createdBy: null, updatedBy: null, createdTime: null, updatedTime: null };

        beforeEach(() => server.use(http.get("*/api/v2/platform/users", () => HttpResponse.json(v2Page([veraTwo([{ roleId, source: "direct", manageable: true }])])))));

        test("hold a placeholder for roles that arrive after the users, rather than calling a real role unknown", async () => {
            let releaseRoles!: () => void;
            const rolesReleased = new Promise<void>(resolve => (releaseRoles = resolve));
            server.use(
                http.get("*/api/v2/platform/rbac/roles", async () => {
                    await rolesReleased;
                    return HttpResponse.json(v2Page([role]));
                })
            );
            renderPage({ readBudgets: false });

            await screen.findByText("Vera Two");
            expect(screen.getByRole("status", { name: "Loading roles" })).toBeInTheDocument();
            expect(screen.queryByText(/Unknown role/)).not.toBeInTheDocument();

            releaseRoles();
            expect(await screen.findByText("Auditor")).toBeInTheDocument();
        });

        test("show the bare id when the roles fail to load, rather than claiming the role doesn't exist", async () => {
            server.use(http.get("*/api/v2/platform/rbac/roles", () => HttpResponse.json({ message: "down", errorId: "e" }, { status: 500 })));
            renderPage({ readBudgets: false });

            await screen.findByText(roleId);
            expect(screen.queryByText(/Unknown role/)).not.toBeInTheDocument();
        });
    });
});

describe("system users", () => {
    beforeEach(() => seedRbacForStory(WITH_SYSTEM_USERS_RBAC_SEED));

    const provisionedVias = () =>
        usersRequests()
            .filter(u => u.searchParams.get("pageSize") !== "1")
            .map(u => u.searchParams.get("provisionedVia"));

    const usersTab = (
        <Routes>
            <Route path={USER_MANAGEMENT_ROUTES.users} element={<UsersPage />} />
            <Route path={USER_MANAGEMENT_ROUTES.systemUsers} element={<SystemUsersPage />} />
        </Routes>
    );
    const renderUsersTab = (path: string) => renderPage({ readBudgets: false, systemUsersTab: true, page: usersTab, initialPath: path });
    const toggle = (name: string) => screen.findByRole("tab", { name });

    test("with the flag off, the Users tab lists system users among the people, each with its badge", async () => {
        renderPage({ readBudgets: false });

        expect(await screen.findByRole("heading", { name: "Users (14)" })).toBeInTheDocument();
        expect(screen.queryByRole("tab")).not.toBeInTheDocument();
        expect(provisionedVias().every(via => via === null)).toBe(true);
        const row = screen.getByText("Support Webhook").closest("tr")!;
        expect(within(row).getByText("Service Account")).toBeInTheDocument();
        expect(within(row).queryByTestId("userRowMoreTrigger")).not.toBeInTheDocument();
    });

    test("with the flag on, the Accounts tab lists only people, under one banner and a toggle counting both lists", async () => {
        renderUsersTab(USER_MANAGEMENT_ROUTES.users);

        expect(await toggle("User Accounts (12)")).toHaveAttribute("aria-selected", "true");
        expect(await toggle("Service Accounts (2)")).toHaveAttribute("aria-selected", "false");
        expect(screen.getByText("Manage who and what can access Agent Mesh.")).toBeInTheDocument();
        expect(await screen.findByText("Alice Anderson")).toBeInTheDocument();
        expect(provisionedVias().length).toBeGreaterThan(0);
        expect(provisionedVias().every(via => via === "jit,scim")).toBe(true);
        expect(screen.queryByText("Service Account")).not.toBeInTheDocument();
    });

    test("the toggle switches to the service accounts, with their type and run-as name", async () => {
        renderUsersTab(USER_MANAGEMENT_ROUTES.users);

        await userEvent.click(await toggle("Service Accounts (2)"));

        expect(await toggle("Service Accounts (2)")).toHaveAttribute("aria-selected", "true");
        expect(await screen.findByText("Run as: support-webhook")).toBeInTheDocument();
        expect(provisionedVias()).toContain("system");
        expect(screen.getByPlaceholderText("Filter by name")).toBeInTheDocument();
        expect(screen.getByText("Manage who and what can access Agent Mesh.")).toBeInTheDocument();
        const row = screen.getByText("Support Webhook").closest("tr")!;
        expect(within(row).getByText("Custom")).toBeInTheDocument();
        expect(within(row).queryByText("Service Account")).not.toBeInTheDocument();
        expect(within(screen.getByText("Default").closest("tr")!).getByText("Built-in")).toBeInTheDocument();
        expect(screen.queryByText("Alice Anderson")).not.toBeInTheDocument();
    });

    test("a service account created from the Service Accounts list joins it", async () => {
        renderUsersTab(USER_MANAGEMENT_ROUTES.systemUsers);
        await toggle("Service Accounts (2)");

        await userEvent.click(screen.getByRole("button", { name: "Create Service Account" }));
        const dialog = await screen.findByRole("dialog");
        await userEvent.type(within(dialog).getByLabelText(/^Name/), "nightly-evals");
        await userEvent.type(within(dialog).getByLabelText(/^Display Name/), "Nightly Evals");
        await userEvent.click(within(dialog).getByRole("button", { expanded: false }));
        await userEvent.click(await screen.findByRole("button", { name: "HR Agent User" }));
        await userEvent.click(within(dialog).getByRole("button", { name: "Create Service Account" }));

        expect(await toggle("Service Accounts (3)")).toBeInTheDocument();
        expect(await screen.findByText("Run as: nightly-evals")).toBeInTheDocument();
    });

    describe("row actions", () => {
        const openRowMenu = async (name: string) => {
            await userEvent.click(within(screen.getByText(name).closest("tr")!).getByTestId("userRowMoreTrigger"));
            return screen.getAllByRole("menuitem").map(item => item.textContent);
        };
        const renderSystemUsers = async () => {
            renderUsersTab(USER_MANAGEMENT_ROUTES.systemUsers);
            await screen.findByText("Run as: support-webhook");
        };

        test("a custom service account offers View, Edit and Delete; a built-in one offers only View", async () => {
            await renderSystemUsers();

            expect(await openRowMenu("Default")).toEqual(["View"]);
            await userEvent.keyboard("{Escape}");
            expect(await openRowMenu("Support Webhook")).toEqual(["View", "Edit", "Delete"]);
        });

        test("Edit opens on the saved system user and saves its display name and roles", async () => {
            await renderSystemUsers();

            await openRowMenu("Support Webhook");
            await userEvent.click(screen.getByRole("menuitem", { name: "Edit" }));
            const dialog = await screen.findByRole("dialog", { name: "Edit Service Account" });
            const nameInput = await within(dialog).findByLabelText(/^Name/);
            expect(nameInput).toHaveValue("support-webhook");
            expect(nameInput).toHaveAttribute("readonly");
            const displayName = within(dialog).getByLabelText(/^Display Name/);
            await userEvent.clear(displayName);
            await userEvent.type(displayName, "Support Bot");
            await userEvent.click(within(dialog).getByRole("button", { name: "Save" }));

            expect(await screen.findByText("Support Bot")).toBeInTheDocument();
            expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
        });

        test("View hands a custom service account over to Edit and offers no Edit for a built-in one", async () => {
            await renderSystemUsers();

            await openRowMenu("Default");
            await userEvent.click(screen.getByRole("menuitem", { name: "View" }));
            const builtInView = await screen.findByRole("dialog", { name: "Default" });
            expect(within(builtInView).queryByRole("button", { name: "Edit" })).not.toBeInTheDocument();
            await userEvent.click(within(builtInView).getByRole("button", { name: "Close" }));

            await openRowMenu("Support Webhook");
            await userEvent.click(screen.getByRole("menuitem", { name: "View" }));
            await userEvent.click(within(await screen.findByRole("dialog", { name: "Support Webhook" })).getByRole("button", { name: "Edit" }));

            expect(await screen.findByRole("dialog", { name: "Edit Service Account" })).toBeInTheDocument();
            expect(screen.queryByRole("dialog", { name: "Support Webhook" })).not.toBeInTheDocument();
        });

        test("Delete removes the system user after confirmation", async () => {
            await renderSystemUsers();

            await openRowMenu("Support Webhook");
            await userEvent.click(screen.getByRole("menuitem", { name: "Delete" }));
            await userEvent.click(within(await screen.findByRole("dialog", { name: "Delete Service Account" })).getByRole("button", { name: "Delete" }));

            expect(await toggle("Service Accounts (1)")).toBeInTheDocument();
            expect(screen.queryByText("Run as: support-webhook")).not.toBeInTheDocument();
        });

        test("Delete reports what still runs as the service account and keeps it", async () => {
            const inUse =
                'The service account is in use by entrypoint "support-entrypoint". To delete this service account, first delete that entrypoint or set it to run as another service account. An entrypoint you have already changed must also be redeployed, because a deployed entrypoint keeps running as this service account until then.';
            server.use(http.delete("*/api/v2/platform/rbac/serviceAccounts/:id", () => HttpResponse.json({ message: inUse, errorId: "e1" }, { status: 409 })));
            await renderSystemUsers();

            await openRowMenu("Support Webhook");
            await userEvent.click(screen.getByRole("menuitem", { name: "Delete" }));
            await userEvent.click(within(await screen.findByRole("dialog", { name: "Delete Service Account" })).getByRole("button", { name: "Delete" }));

            expect(await screen.findByText(inUse)).toBeInTheDocument();
            expect(screen.getByText("Run as: support-webhook")).toBeInTheDocument();
        });
    });
});
