// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import type { GatewayFieldSchema } from "@/types";

import { runAsFieldsNeedingAChoice, withoutUnusedRunAs } from "./runAs";

const RUN_AS: GatewayFieldSchema = { type: "system_user_select", label: "Run As Service Account" } as GatewayFieldSchema;
const webhookSchema: Record<string, GatewayFieldSchema> = { runAs: RUN_AS };
const mcpSchema: Record<string, GatewayFieldSchema> = { runAs: { ...RUN_AS, conditionalDisplay: { enableAuth: "false" } } };

describe("runAsFieldsNeedingAChoice", () => {
    test.each([
        { name: "a new entrypoint left on the default must choose", gatewayType: "webhook", schema: webhookSchema, values: { runAs: "" }, initialValues: undefined, isNew: true, want: ["runAs"] },
        { name: "a new entrypoint that names an account passes", gatewayType: "webhook", schema: webhookSchema, values: { runAs: "helpdesk" }, initialValues: undefined, isNew: true, want: [] },
        { name: "an edit that keeps an empty Run As passes, because the server does not check it", gatewayType: "webhook", schema: webhookSchema, values: { runAs: "" }, initialValues: { runAs: "" }, isNew: false, want: [] },
        { name: "an edit that clears a named account must choose", gatewayType: "webhook", schema: webhookSchema, values: { runAs: " " }, initialValues: { runAs: "helpdesk" }, isNew: false, want: ["runAs"] },
        { name: "WhatsApp never falls back to the default, so it is left to its own validation", gatewayType: "whatsapp", schema: { run_as: RUN_AS }, values: { run_as: "" }, initialValues: undefined, isNew: true, want: [] },
        {
            name: "a channel entrypoint keeping the real user does not run as the default",
            gatewayType: "slack",
            schema: { run_as: RUN_AS },
            values: { run_as: "", use_user_identity_in_channels: true },
            initialValues: undefined,
            isNew: true,
            want: [],
        },
        {
            name: "a Google Chat entrypoint stored with the real-user setting as the string true does not run as the default",
            gatewayType: "google_chat",
            schema: { run_as: RUN_AS },
            values: { run_as: "", use_user_identity_in_channels: "true" },
            initialValues: undefined,
            isNew: true,
            want: [],
        },
        {
            name: "a Slack entrypoint stored with the real-user setting as the string true does not run as the default",
            gatewayType: "slack",
            schema: { run_as: RUN_AS },
            values: { run_as: "", use_user_identity_in_channels: "true" },
            initialValues: undefined,
            isNew: true,
            want: [],
        },
        {
            name: "an MCP entrypoint with a default user identity does not run as the default",
            gatewayType: "mcp",
            schema: mcpSchema,
            values: { runAs: "", enableAuth: "false", defaultUserIdentity: "ops@example.com" },
            initialValues: undefined,
            isNew: true,
            want: [],
        },
        { name: "a Run As field hidden by its display condition does not apply", gatewayType: "mcp", schema: mcpSchema, values: { runAs: "", enableAuth: "true" }, initialValues: undefined, isNew: true, want: [] },
    ])("$name", ({ gatewayType, schema, values, initialValues, isNew, want }) => {
        expect(runAsFieldsNeedingAChoice({ gatewayType, schema, values, initialValues, isNew })).toEqual(want);
    });
});

describe("withoutUnusedRunAs", () => {
    test.each([
        { name: "Slack keeping the real user saves Run As empty", gatewayType: "slack", schema: { run_as: RUN_AS }, values: { run_as: "helpdesk", use_user_identity_in_channels: true }, want: { run_as: "", use_user_identity_in_channels: true } },
        { name: "Slack running as the account keeps it", gatewayType: "slack", schema: { run_as: RUN_AS }, values: { run_as: "helpdesk", use_user_identity_in_channels: false }, want: { run_as: "helpdesk", use_user_identity_in_channels: false } },
        { name: "MCP with auth on over HTTP saves Run As empty", gatewayType: "mcp", schema: mcpSchema, values: { runAs: "helpdesk", enableAuth: "true", transport: "sse" }, want: { runAs: "", enableAuth: "true", transport: "sse" } },
        {
            name: "MCP with auth on over stdio still runs as the account, so keeps it",
            gatewayType: "mcp",
            schema: mcpSchema,
            values: { runAs: "helpdesk", enableAuth: "true", transport: "stdio" },
            want: { runAs: "helpdesk", enableAuth: "true", transport: "stdio" },
        },
        {
            name: "MCP with auth off and a default user identity saves Run As empty",
            gatewayType: "mcp",
            schema: mcpSchema,
            values: { runAs: "helpdesk", enableAuth: "false", defaultUserIdentity: "billing-bot" },
            want: { runAs: "", enableAuth: "false", defaultUserIdentity: "billing-bot" },
        },
        { name: "MCP with auth off and no default user identity runs as the account, so keeps it", gatewayType: "mcp", schema: mcpSchema, values: { runAs: "helpdesk", enableAuth: "false" }, want: { runAs: "helpdesk", enableAuth: "false" } },
        { name: "MCP with no auth setting runs as the account, so keeps it", gatewayType: "mcp", schema: mcpSchema, values: { runAs: "helpdesk" }, want: { runAs: "helpdesk" } },
        { name: "a webhook always runs as its account", gatewayType: "webhook", schema: webhookSchema, values: { runAs: "helpdesk" }, want: { runAs: "helpdesk" } },
    ])("$name", ({ gatewayType, schema, values, want }) => {
        expect(withoutUnusedRunAs(gatewayType, schema, values)).toEqual(want);
    });
});
