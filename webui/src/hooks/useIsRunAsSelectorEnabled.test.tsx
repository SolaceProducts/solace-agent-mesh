// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import { describe, expect, test } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { useIsRunAsSelectorEnabled } from "./useIsRunAsSelectorEnabled";

function Probe() {
    return <span data-testid="runAsSelector">{String(useIsRunAsSelectorEnabled())}</span>;
}

describe("useIsRunAsSelectorEnabled", () => {
    test.each([
        { name: "on with RBAC, service accounts and authorization", rbac: true, serviceAccounts: true, authorization: true, want: "true" },
        { name: "off without the service accounts flag", rbac: true, serviceAccounts: false, authorization: true, want: "false" },
        { name: "off without the RBAC flag", rbac: false, serviceAccounts: true, authorization: true, want: "false" },
        { name: "off when authorization is not in use", rbac: true, serviceAccounts: true, authorization: false, want: "false" },
    ])("$name", ({ rbac, serviceAccounts, authorization, want }) => {
        renderWithProviders(<Probe />, { featureFlags: { rbac, service_accounts: serviceAccounts }, configContextValues: { configUseAuthorization: authorization } });

        expect(screen.getByTestId("runAsSelector")).toHaveTextContent(want);
    });
});
