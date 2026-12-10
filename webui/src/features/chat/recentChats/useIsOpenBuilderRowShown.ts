// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { BUILDER_AGENT_NAME } from "@/providers/contexts/BuilderContext";

import { isActiveSession, useActiveChatEntry } from "./activeChatEntry";
import { useVisibleRecentEntries } from "./useVisibleRecentEntries";

export function useIsOpenBuilderRowShown({ maxItems, enabled }: Readonly<{ maxItems: number; enabled: boolean }>): boolean {
    const activeEntry = useActiveChatEntry();
    const { entries } = useVisibleRecentEntries(maxItems, undefined, { enabled });
    if (!enabled) return false;
    return entries.some(entry => entry.kind === "session" && entry.session.agentId === BUILDER_AGENT_NAME && isActiveSession(activeEntry, entry.session.id));
}
