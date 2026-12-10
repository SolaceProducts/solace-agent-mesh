// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { fullBudgetPermissions, mockBudgetRows, noBudgetPermissions } from "@/testing/data";

import { BudgetsPage, type BudgetsPageProps } from "./BudgetsPage";

function renderPage(overrides: Partial<BudgetsPageProps> = {}) {
    const props: BudgetsPageProps = {
        budgets: mockBudgetRows,
        totalCount: mockBudgetRows.length,
        page: 1,
        pageSize: 20,
        onPageChange: vi.fn(),
        nameFilter: "",
        onNameFilterChange: vi.fn(),
        hasActiveFilters: false,
        meshBudget: null,
        permissions: fullBudgetPermissions,
        createOpen: false,
        onCreateOpenChange: vi.fn(),
        onCreate: vi.fn().mockResolvedValue(undefined),
        onUpdate: vi.fn().mockResolvedValue(undefined),
        onSetDefault: vi.fn(),
        onDelete: vi.fn().mockResolvedValue(undefined),
        onManageAssignments: vi.fn(),
        ...overrides,
    };
    render(<BudgetsPage {...props} />);
    return props;
}

describe("BudgetsPage", () => {
    beforeEach(() => localStorage.clear());

    test.each([
        { permissions: fullBudgetPermissions, offered: true },
        { permissions: noBudgetPermissions, offered: false },
    ])("the empty state offers Create User Budget: $offered", ({ permissions, offered }) => {
        renderPage({ budgets: [], totalCount: 0, permissions });
        expect(screen.getByText("No Budgets Found")).toBeInTheDocument();
        expect(screen.queryAllByRole("button", { name: /Create User Budget/ })).toHaveLength(offered ? 1 : 0);
    });

    test.each([
        { freeModelsInUse: true, shown: true },
        { freeModelsInUse: false, shown: false },
    ])("says budgets leave out the free models' usage: $shown", ({ freeModelsInUse, shown }) => {
        renderPage({ freeModelsInUse });
        expect(screen.queryAllByText("Budgets do not include usage of the free models.")).toHaveLength(shown ? 1 : 0);
    });

    test("dismissing the free models note hides it and remembers the dismissal", async () => {
        renderPage({ freeModelsInUse: true });
        await userEvent.click(screen.getByRole("button", { name: "Dismiss" }));
        expect(screen.queryByText("Budgets do not include usage of the free models.")).not.toBeInTheDocument();
        expect(localStorage.getItem("budgets.freeModelsExcludedInfoDismissed")).toBe("true");
    });

    test("the free models note stays hidden on a later visit after a dismissal", () => {
        localStorage.setItem("budgets.freeModelsExcludedInfoDismissed", "true");
        renderPage({ freeModelsInUse: true });
        expect(screen.queryByText("Budgets do not include usage of the free models.")).not.toBeInTheDocument();
    });

    describe("without user budgets", () => {
        test("describes only the Agent Mesh budget in the learning banner", () => {
            renderPage({ userBudgetsSupported: false });
            expect(screen.getByText(/limit how much Agent Mesh can spend/)).toBeInTheDocument();
            expect(screen.queryByText(/each user/)).not.toBeInTheDocument();
        });
    });
});
