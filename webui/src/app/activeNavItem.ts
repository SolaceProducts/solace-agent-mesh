// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { AGENT_MODE_CHAT_PATH, BUILDER_PATH, NEW_CHAT_PATH, RECENT_CHATS_PATH } from "@/utils/chatRoutes";

import type { NavItemContribution } from "@/types/nav";

import { BUILDER_NAV_ITEM_ID } from "@/features/navigation/constants";
import { routeMatchesPrefix } from "@/features/navigation/routeMatch";
import { OBSERVABILITY_ROUTES } from "@/features/observability/routes";
import { BUDGETS_ROUTE } from "@/features/systemSettings/routes";

const FIRST_MATCH_WINS_PREFIX_TO_ID: ReadonlyArray<[string, string]> = [
    ["/agents", "agents"],
    ["/workflows", "workflows"],
    ["/agent-mesh", "agentMesh"],
    ["/connectors", "connectors-mgmt"],
    ["/entrypoints", "gateways-mgmt"],
    ["/toolsets", "toolsets"],
    ["/skills", "skills"],
    ["/models", "models"],
    [BUDGETS_ROUTE, "budgets"],
    [BUILDER_PATH, BUILDER_NAV_ITEM_ID],
    ["/artifacts", "artifacts"],
    ["/scheduled-tasks", "schedules"],
    ["/activities", "activities"],
    [OBSERVABILITY_ROUTES.feedback, "feedback"],
    [OBSERVABILITY_ROUTES.usage, "usage"],
    ["/user-management", "user-management"],
    ["/evaluations/lab", "eval-lab"],
    ["/evaluations", "eval-reports"],
    ["/projects", "projects"],
    ["/prompts", "prompts"],
    ["/memories", "memories"],
    ["/volumes", "volumes"],
];

export function activeNavItemId(path: string, contributions: readonly NavItemContribution[] = []): string {
    if (path === "/" || [NEW_CHAT_PATH, AGENT_MODE_CHAT_PATH, RECENT_CHATS_PATH].some(chatPath => path.startsWith(chatPath))) {
        return "chat";
    }
    const contributed = contributions.find(({ item }) => routeMatchesPrefix(path, item.routeMatch));
    if (contributed) return contributed.item.id;
    return FIRST_MATCH_WINS_PREFIX_TO_ID.find(([prefix]) => path.startsWith(prefix))?.[1] ?? "chat";
}
