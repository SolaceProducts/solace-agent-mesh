// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { USER_MANAGEMENT_ROUTES } from "./routes";
import { UserManagementLayout } from "./UserManagementLayout";

const tabLabels = () => screen.getAllByRole("tab").map(tab => tab.textContent);

describe("UserManagementLayout", () => {
    test.each([
        { flag: true, tab: "Accounts" },
        { flag: false, tab: "Users" },
    ])("with the flag $flag, service accounts are under the $tab tab rather than a tab of their own", ({ flag, tab }) => {
        renderWithProviders(<UserManagementLayout />, { initialPath: USER_MANAGEMENT_ROUTES.systemUsers, featureFlags: { service_accounts: flag } });
        expect(tabLabels()).toEqual(["Claim Mappings", tab, "Roles"]);
        expect(screen.getByRole("tab", { name: tab })).toHaveAttribute("aria-selected", "true");
    });
});
