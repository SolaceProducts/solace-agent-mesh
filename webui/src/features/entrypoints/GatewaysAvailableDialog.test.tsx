// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { composeStory } from "@storybook/react";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { CapabilityInfo } from "@/api/capabilities";
import { useCapabilities } from "@/api/capabilities";

import { mockGatewaySchemas } from "@/testing/data";
import type { GatewaySchema } from "@/types";

import meta, { OpenDialog } from "./GatewaysAvailableDialog.stories";

vi.mock("@/api/capabilities", async importActual => ({
    ...(await importActual<typeof import("@/api/capabilities")>()),
    useCapabilities: vi.fn(),
}));

const Dialog = composeStory(OpenDialog, meta);
const mockUseCapabilities = vi.mocked(useCapabilities);

function withCapabilities(caps: CapabilityInfo[]) {
    mockUseCapabilities.mockReturnValue({ data: caps } as unknown as ReturnType<typeof useCapabilities>);
}

function schemaOfType(type: string, name: string): GatewaySchema {
    return { type, name, description: "", schema: {}, yamlTemplatePath: "", requiredEnvVars: [] };
}

const DialogWithEveryKindOfType = composeStory(
    {
        ...OpenDialog,
        parameters: {
            chatContext: {
                gatewaySchemas: [...mockGatewaySchemas, schemaOfType("agent_link", "Agent Link"), schemaOfType("carrier_pigeon", "Pigeon")],
                navigate: vi.fn(),
            },
        },
        play: undefined,
    },
    meta
);

async function openDialog(DialogStory = Dialog) {
    render(<DialogStory />);
    await userEvent.click(await screen.findByText("Create Entrypoint"));
    return within(await screen.findByRole("dialog"));
}

describe("GatewaysAvailableDialog capability badge", () => {
    beforeEach(() => vi.clearAllMocks());

    test("renders a BETA badge on the Event Mesh card when the capability resolves to beta", async () => {
        withCapabilities([{ key: "event_mesh_gateway", name: "Event Mesh Gateway", description: "", status: "beta", platform: "windows", hasEnvOverride: false }]);
        const dialog = await openDialog();
        await dialog.findByText("Event Mesh");
        expect(dialog.getByText("BETA")).toBeInTheDocument();
    });

    test("renders no maturity badge when the capability resolves to stable (GA)", async () => {
        withCapabilities([{ key: "event_mesh_gateway", name: "Event Mesh Gateway", description: "", status: "stable", platform: "linux", hasEnvOverride: false }]);
        const dialog = await openDialog();
        await dialog.findByText("Event Mesh");
        expect(dialog.queryByText("BETA")).not.toBeInTheDocument();
        expect(dialog.queryByText("EXPERIMENTAL")).not.toBeInTheDocument();
    });
});

describe("GatewaysAvailableDialog type icons", () => {
    beforeEach(() => {
        vi.clearAllMocks();
        withCapabilities([]);
    });

    test("shows the same icon as the type chip for the Agent Link and MCP cards", async () => {
        const dialog = await openDialog(DialogWithEveryKindOfType);
        const agentLinkCard = await dialog.findByTestId("gatewayTypeCard-agent_link");
        expect(agentLinkCard.querySelector("svg.lucide-link-2")).toBeInTheDocument();
        expect(dialog.getByTestId("gatewayTypeCard-mcp").querySelector('svg[viewBox="0 0 27 27"]')).toBeInTheDocument();
    });

    test("shows the first letter of the name for a type that has no icon", async () => {
        const dialog = await openDialog(DialogWithEveryKindOfType);
        const cardWithoutIcon = await dialog.findByTestId("gatewayTypeCard-carrier_pigeon");
        expect(cardWithoutIcon.querySelector("svg")).toBeNull();
        expect(within(cardWithoutIcon).getByText("P")).toBeInTheDocument();
    });
});
