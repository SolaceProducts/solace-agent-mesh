// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { EventRule, Gateway, GatewaySchema } from "@/types";

const NO_OUTPUT = { enabled: false, topic: "", topicType: "static" } as const;

export const queueEventRule = (name: string, existingQueueName: string, overrides: Partial<EventRule> = {}): EventRule => ({
    name,
    subscriptions: [],
    existingQueueName,
    messageFormat: "json",
    targetAgent: "order-agent",
    promptTemplate: "Process this event {payload}",
    successOutput: { ...NO_OUTPUT },
    errorOutput: { ...NO_OUTPUT },
    ...overrides,
});

export const topicsEventRule = (name: string, topic: string, overrides: Partial<EventRule> = {}): EventRule => ({
    name,
    subscriptions: [{ topic }],
    messageFormat: "json",
    targetAgent: "order-agent",
    promptTemplate: "Process this event {payload}",
    successOutput: { ...NO_OUTPUT },
    errorOutput: { ...NO_OUTPUT },
    ...overrides,
});

export const eventMeshSchema = {
    type: "event_mesh",
    name: "Event Mesh",
    description: "Connect agents to Solace event brokers",
    schema: {
        broker_url: { type: "string", label: "Data Plane Broker URL", required: false, order: 1 },
        broker_password: { type: "password", label: "Password", required: false, order: 2 },
        event_rules: { type: "event_rules", label: "Event Rules", required: true, order: 3 },
    },
    yamlTemplatePath: "",
    requiredEnvVars: [],
} as unknown as GatewaySchema;

export const eventMeshGateway = (id: string, rules: EventRule[], values: Record<string, unknown> = {}, overrides: Partial<Gateway> = {}): Gateway => ({
    id,
    name: "Orders Entrypoint",
    description: "Routes order events to agents.",
    type: "event_mesh",
    deploymentStatus: "not_deployed",
    values: { broker_url: "tcps://broker.example.com:55443", ...values, event_rules: rules },
    ...overrides,
});
