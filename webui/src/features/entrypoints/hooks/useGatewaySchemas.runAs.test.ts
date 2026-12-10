// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook, waitFor } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { GatewayFieldSchema, GatewaySchema } from "@/types/models";

const mocks = { getSchemas: vi.fn(), runAsSelectorEnabled: false };

const schemaWithRunAs = (type: string, runAsKey: string): GatewaySchema =>
    ({
        type,
        name: type,
        description: "",
        requiredEnvVars: [],
        schema: {
            endpoint_path: { type: "string", label: "Endpoint Path" } as GatewayFieldSchema,
            [runAsKey]: { type: "system_user_select", label: "Run As Service Account" } as GatewayFieldSchema,
        },
    }) as GatewaySchema;

const fieldNames = (schemas: GatewaySchema[], type: string) => Object.keys(schemas.find(schema => schema.type === type)?.schema ?? {});

describe("useGatewaySchemas Run As fields", () => {
    let useGatewaySchemas: typeof import("./useGatewaySchemas").useGatewaySchemas;

    beforeEach(async () => {
        vi.resetModules();
        vi.doMock("@/api/gateways", () => ({ gatewaysApi: { getSchemas: mocks.getSchemas } }));
        vi.doMock("@/hooks/useIsRunAsSelectorEnabled", () => ({ useIsRunAsSelectorEnabled: () => mocks.runAsSelectorEnabled }));
        ({ useGatewaySchemas } = await import("./useGatewaySchemas"));
        mocks.getSchemas.mockReset().mockResolvedValue([schemaWithRunAs("webhook", "runAs"), schemaWithRunAs("whatsapp", "run_as")]);
        mocks.runAsSelectorEnabled = false;
    });

    test("with the selector off, Run As is dropped except for WhatsApp", async () => {
        const { result } = renderHook(() => useGatewaySchemas({ enabled: true }));

        await waitFor(() => expect(result.current.gatewaySchemas).toHaveLength(2));
        expect(fieldNames(result.current.gatewaySchemas, "webhook")).toEqual(["endpoint_path"]);
        expect(fieldNames(result.current.gatewaySchemas, "whatsapp")).toEqual(["endpoint_path", "run_as"]);
    });

    test("turning the selector on after the schemas load shows Run As without fetching them again", async () => {
        const { result, rerender } = renderHook(() => useGatewaySchemas({ enabled: true }));
        await waitFor(() => expect(result.current.gatewaySchemas).toHaveLength(2));

        mocks.runAsSelectorEnabled = true;
        rerender();

        expect(fieldNames(result.current.gatewaySchemas, "webhook")).toEqual(["endpoint_path", "runAs"]);
        expect(mocks.getSchemas).toHaveBeenCalledTimes(1);
    });
});
