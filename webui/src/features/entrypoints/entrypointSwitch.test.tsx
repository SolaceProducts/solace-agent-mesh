// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

/// <reference types="@testing-library/jest-dom" />
import * as matchers from "@testing-library/jest-dom/matchers";
import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ReactNode, useState } from "react";
import { describe, expect, test, vi } from "vitest";

import { eventMeshGateway, eventMeshSchema, topicsEventRule } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { Gateway } from "@/types";

import { EventMeshGatewayView } from "./EventMeshGatewayView";
import { GatewayEdit } from "./GatewayEdit";
import type { AgentOption } from "./hooks";

expect.extend(matchers);

const agents: AgentOption[] = [{ name: "order-agent", displayName: "Order Agent", deploymentStatus: "deployed" }];

vi.mock("./hooks", async importActual => ({
    ...(await importActual<typeof import("./hooks")>()),
    useAgentOptions: () => agents,
}));

const entrypoints = [eventMeshGateway("gw-a", [topicsEventRule("rule_a", "rule_a/>")]), eventMeshGateway("gw-b", [topicsEventRule("rule_b", "rule_b/>")])];

const SwitchingPage = ({ show }: Readonly<{ show: (gateway: Gateway) => ReactNode }>) => {
    const [index, setIndex] = useState(0);
    return (
        <>
            {show(entrypoints[index])}
            <button type="button" onClick={() => setIndex(1)}>
                Show the other entrypoint
            </button>
        </>
    );
};

const showTheOtherEntrypoint = (user: ReturnType<typeof userEvent.setup>) => user.click(screen.getByRole("button", { name: "Show the other entrypoint" }));

describe("switching the page to another entrypoint", () => {
    test("the editor shows the rules of the new entrypoint, not the old one's", async () => {
        const user = userEvent.setup();
        renderWithProviders(<SwitchingPage show={gateway => <GatewayEdit schemaInfo={eventMeshSchema} initialGatewayToEdit={gateway} onSubmit={vi.fn()} wizard={{ step: "rules" }} />} />);
        expect(screen.getByTestId("eventRuleName")).toHaveValue("rule_a");

        await showTheOtherEntrypoint(user);

        expect(screen.getByTestId("eventRuleName")).toHaveValue("rule_b");
        expect(screen.getAllByTestId("eventRuleItem")).toHaveLength(1);
    });

    test("the read-only view shows the rules of the new entrypoint, not the old one's", async () => {
        const user = userEvent.setup();
        renderWithProviders(<SwitchingPage show={gateway => <EventMeshGatewayView gateway={gateway} schemaInfo={eventMeshSchema} step="rules" />} />);
        expect(screen.getByTestId("eventRuleName")).toHaveValue("rule_a");

        await showTheOtherEntrypoint(user);

        expect(screen.getByTestId("eventRuleName")).toHaveValue("rule_b");
    });
});
