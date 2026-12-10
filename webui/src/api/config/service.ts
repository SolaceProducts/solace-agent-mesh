// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { api, configureSessionIdleTimeout } from "@/api/client";

import type { BackendConfig, ConfigQueryResult } from "./types";

async function resolveDesktopApiBaseUrl(): Promise<string | null> {
    const app = (
        globalThis as unknown as {
            go?: { desktop?: { App?: { APIBaseURL?: () => Promise<string> } } };
        }
    ).go?.desktop?.App;
    if (!app?.APIBaseURL) {
        return null;
    }
    try {
        const base = await app.APIBaseURL();
        return base || null;
    } catch (err) {
        console.error("Failed to resolve desktop API base URL:", err);
        return null;
    }
}

async function fetchBackendConfig(): Promise<BackendConfig> {
    const response = await api.webui.get("/api/v1/config", {
        credentials: "include",
        headers: { Accept: "application/json" },
        fullResponse: true,
    });
    if (!response.ok) {
        const errorText = await response.text();
        console.error("Config fetch failed:", response.status, errorText);
        throw new Error(`Failed to fetch config: ${response.status} ${errorText}`);
    }
    return response.json();
}

export async function fetchConfig(): Promise<ConfigQueryResult> {
    const desktopApiBase = await resolveDesktopApiBaseUrl();
    if (desktopApiBase) {
        api.configure(desktopApiBase, desktopApiBase);
    }
    const data = await fetchBackendConfig();

    api.configure(desktopApiBase ?? data.frontendServerUrl, desktopApiBase ?? data.frontendPlatformServerUrl ?? "");
    configureSessionIdleTimeout(data.sessionIdleTimeoutSeconds ?? 0);
    return { data, desktopApiBase };
}
