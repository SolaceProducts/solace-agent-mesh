// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React, { type ReactNode, useEffect, useState } from "react";

import { agentUIMode, FULL_UI_MODE, UI_MODE, type UIMode, UIModeContext } from "@/providers/contexts/UIModeContext";

import { getHashPath, getHashQueryParams } from "@/utils/url";

export const AGENT_MODE_ROUTE_PREFIX = "/agent-mode/";

function computeUIMode(): UIMode {
    const path = getHashPath();

    if (path.startsWith(AGENT_MODE_ROUTE_PREFIX)) {
        return agentUIMode(getHashQueryParams().get("agent"));
    }

    return FULL_UI_MODE;
}

interface UIModeProviderProps {
    children: ReactNode;
}

function pinnedAgentInUrl(): string | null {
    return getHashPath().startsWith(AGENT_MODE_ROUTE_PREFIX) ? getHashQueryParams().get("agent") : null;
}

function useFollowPinnedAgentInUrl(uiMode: UIMode, setUIMode: (mode: UIMode) => void) {
    useEffect(() => {
        if (uiMode.mode !== UI_MODE.agentMode) return;
        const follow = () => {
            const agentName = pinnedAgentInUrl();
            if (agentName && agentName !== uiMode.pinnedAgentName) setUIMode(agentUIMode(agentName));
        };
        window.addEventListener("popstate", follow);
        window.addEventListener("hashchange", follow);
        return () => {
            window.removeEventListener("popstate", follow);
            window.removeEventListener("hashchange", follow);
        };
    }, [uiMode, setUIMode]);
}

export const UIModeProvider: React.FC<UIModeProviderProps> = ({ children }) => {
    const [uiMode, setUIMode] = useState<UIMode>(computeUIMode);
    useFollowPinnedAgentInUrl(uiMode, setUIMode);
    return <UIModeContext.Provider value={uiMode}>{children}</UIModeContext.Provider>;
};
