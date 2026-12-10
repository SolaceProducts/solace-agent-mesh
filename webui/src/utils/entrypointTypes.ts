// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const ENTRYPOINT_TYPE_LABELS: Readonly<Record<string, string>> = {
    rest: "REST API",
    webhook: "Webhook",
    slack: "Slack",
    teams: "Microsoft Teams",
    event_mesh: "Event Mesh",
    email: "Email",
    whatsapp: "WhatsApp",
    google_chat: "Google Chat",
    mcp: "MCP",
    agent_link: "Agent Link",
};
