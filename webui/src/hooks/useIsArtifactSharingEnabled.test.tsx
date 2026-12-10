// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { OpenFeatureTestProvider } from "@openfeature/react-sdk";
import { renderHook } from "@testing-library/react";
import { afterEach, describe, expect, test } from "vitest";

import type { ConfigContextValue } from "@/providers/contexts/ConfigContext";
import { ConfigContext } from "@/providers/contexts/ConfigContext";

import { useIsArtifactSharingEnabled } from "./useIsArtifactSharingEnabled";

function makeConfigValue(overrides: Partial<ConfigContextValue> = {}): ConfigContextValue {
    return {
        webuiServerUrl: "",
        platformServerUrl: "",
        configAuthLoginUrl: "",
        configUseAuthorization: false,
        configWelcomeMessage: "",
        configDisclaimerText: "",
        configRedirectUrl: "",
        configCollectFeedback: false,
        configAppName: "",
        configLogoUrl: "",
        configSmallLogoUrl: "",
        frontend_use_authorization: false,
        platformConfigured: false,
        identityServiceType: null,
        claimKey: "",
        refetch: async () => {},
        ...overrides,
    };
}

function createWrapper(configValue: ConfigContextValue, flags: Record<string, boolean> = {}) {
    return function Wrapper({ children }: { children: React.ReactNode }) {
        return (
            <OpenFeatureTestProvider flagValueMap={flags}>
                <ConfigContext.Provider value={configValue}>{children}</ConfigContext.Provider>
            </OpenFeatureTestProvider>
        );
    };
}

describe("useIsArtifactSharingEnabled", () => {
    afterEach(() => {
        delete (globalThis as unknown as { runtime?: unknown }).runtime;
    });

    test.each([
        { name: "the flag is off", flag: false, identity: "okta", persistence: true, desktop: false, want: false },
        { name: "identity is not wired", flag: true, identity: null, persistence: true, desktop: false, want: false },
        { name: "persistence is off", flag: true, identity: "okta", persistence: false, desktop: false, want: false },
        { name: "it runs in the desktop app", flag: true, identity: "okta", persistence: true, desktop: true, want: false },
        { name: "the flag is on with identity and persistence in the browser", flag: true, identity: "okta", persistence: true, desktop: false, want: true },
    ])("is $want when $name", ({ flag, identity, persistence, desktop, want }) => {
        if (desktop) (globalThis as unknown as { runtime?: unknown }).runtime = { BrowserOpenURL: () => {} };
        const config = makeConfigValue({ identityServiceType: identity, persistenceEnabled: persistence });
        const { result } = renderHook(() => useIsArtifactSharingEnabled(), {
            wrapper: createWrapper(config, { artifact_sharing: flag }),
        });

        expect(result.current).toBe(want);
    });

    test("ignores the chat sharing flag", () => {
        const config = makeConfigValue({ identityServiceType: "okta", persistenceEnabled: true });
        const { result } = renderHook(() => useIsArtifactSharingEnabled(), {
            wrapper: createWrapper(config, { chat_sharing: true }),
        });

        expect(result.current).toBe(false);
    });
});
