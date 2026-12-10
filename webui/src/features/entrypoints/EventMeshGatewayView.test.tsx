// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { screen } from "@testing-library/react";
import { describe, expect, test, vi } from "vitest";

import { eventMeshGateway, eventMeshSchema } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { EventMeshGatewayView } from "./EventMeshGatewayView";

expect.extend(matchers);

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => [],
}));

describe("EventMeshGatewayView for an entrypoint with no rules", () => {
    test("lists no rule, rather than a blank one, and says there are none", () => {
        renderWithProviders(<EventMeshGatewayView gateway={eventMeshGateway("gw-1", [])} schemaInfo={eventMeshSchema} step="rules" />);

        expect(screen.queryAllByTestId("eventRuleItem")).toHaveLength(0);
        expect(screen.queryByTestId("eventRuleName")).not.toBeInTheDocument();
        expect(screen.getByText("No event rules configured")).toBeInTheDocument();
    });
});
