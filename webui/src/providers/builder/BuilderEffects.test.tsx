// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

const handleNewSession = vi.fn();
const setSelectedAgentName = vi.fn();
const navigateSpy = vi.fn();

const scenario = { pathname: "/agent-mesh", builderMode: false };

describe("BuilderModeEffects — session reset on builder entry", () => {
    let BuilderModeEffects: React.ComponentType;

    beforeEach(async () => {
        vi.resetModules();
        handleNewSession.mockReset();
        setSelectedAgentName.mockReset();
        navigateSpy.mockReset();
        sessionStorage.clear();
        scenario.pathname = "/agent-mesh";
        scenario.builderMode = false;

        vi.doMock("@/providers/contexts", () => ({
            useBuilderContext: () => ({ builderMode: scenario.builderMode }),
            useChatContext: () => ({ selectedAgentName: "WeatherAgent", setSelectedAgentName, handleNewSession }),
        }));
        vi.doMock("@/providers/contexts/BuilderContext", () => ({ BUILDER_AGENT_NAME: "Builder" }));
        vi.doMock("react-router-dom", async importOriginal => ({
            ...(await importOriginal<typeof import("react-router-dom")>()),
            useLocation: () => ({ pathname: scenario.pathname }),
            useNavigate: () => navigateSpy,
        }));
        vi.doMock("@/api/client", () => ({ api: { webui: { get: vi.fn() } } }));
        vi.doMock("@/utils/agentUtils", () => ({ isEphemeralTestAgentName: () => false }));

        ({ BuilderModeEffects } = await import("./BuilderEffects"));
    });

    const enterBuilderFrom = (initialPathname: string) => {
        scenario.pathname = initialPathname;
        const { rerender } = render(<BuilderModeEffects />);
        scenario.pathname = "/builder";
        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);
        return rerender;
    };

    const leaveBuilder = (rerender: (ui: React.ReactElement) => void) => {
        scenario.pathname = "/chat";
        scenario.builderMode = false;
        rerender(<BuilderModeEffects />);
    };

    const reenterBuilder = (rerender: (ui: React.ReactElement) => void) => {
        scenario.pathname = "/builder";
        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);
    };

    test("navigating from chat to Quick Build starts a fresh session", () => {
        enterBuilderFrom("/agent-mesh");
        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });

    test("a genuine refresh landing on /builder preserves the existing session", () => {
        enterBuilderFrom("/builder");
        expect(handleNewSession).not.toHaveBeenCalled();
    });

    test("after a refresh into /builder, leaving and returning starts a fresh session", () => {
        const rerender = enterBuilderFrom("/builder");
        expect(handleNewSession).not.toHaveBeenCalled();

        leaveBuilder(rerender);
        reenterBuilder(rerender);
        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });

    test("repeated Quick Build visits from chat each start a fresh session", () => {
        const rerender = enterBuilderFrom("/agent-mesh");
        expect(handleNewSession).toHaveBeenCalledTimes(1);

        leaveBuilder(rerender);
        reenterBuilder(rerender);
        expect(handleNewSession).toHaveBeenCalledTimes(2);
    });

    test("entering on a Builder session URL keeps that session and its URL", () => {
        scenario.pathname = "/agent-mesh";
        const { rerender } = render(<BuilderModeEffects />);
        scenario.pathname = "/builder/3f2b8c1e-8a4d-4f6b-9c2a-1d2e3f4a5b6c";
        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);

        expect(handleNewSession).not.toHaveBeenCalled();
        expect(navigateSpy).not.toHaveBeenCalled();
    });

    test("a pending test-session pin is preserved (no reset)", () => {
        scenario.pathname = "/agent-mesh";
        const { rerender } = render(<BuilderModeEffects />);

        sessionStorage.setItem("sam_test_session_pin", "test-sess-1");
        scenario.pathname = "/builder";
        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);

        expect(handleNewSession).not.toHaveBeenCalled();
    });

    test("entering builder selects the Builder agent without leaving the builder route", () => {
        enterBuilderFrom("/agent-mesh");
        expect(setSelectedAgentName).toHaveBeenCalledWith("Builder");
        expect(navigateSpy).not.toHaveBeenCalled();
    });

    test("builder mode activating off the builder route navigates to /builder", () => {
        scenario.pathname = "/agent-mesh";
        const { rerender } = render(<BuilderModeEffects />);

        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);

        expect(navigateSpy).toHaveBeenCalledWith("/builder");
    });

    test("builder mode activating before the route commits still starts a fresh session", () => {
        scenario.pathname = "/agent-mesh";
        const { rerender } = render(<BuilderModeEffects />);

        scenario.builderMode = true;
        rerender(<BuilderModeEffects />);

        expect(handleNewSession).toHaveBeenCalledTimes(1);
    });

    test("toggling builder off while still on /builder restores the previous agent and returns to /chat", () => {
        const rerender = enterBuilderFrom("/agent-mesh");
        setSelectedAgentName.mockClear();
        navigateSpy.mockClear();

        scenario.builderMode = false;
        rerender(<BuilderModeEffects />);

        expect(setSelectedAgentName).toHaveBeenCalledWith("WeatherAgent");
        expect(navigateSpy).toHaveBeenCalledWith("/chat");
    });

    test("toggling builder off after navigating away does not force a redirect to /chat", () => {
        const rerender = enterBuilderFrom("/agent-mesh");
        setSelectedAgentName.mockClear();
        navigateSpy.mockClear();

        scenario.pathname = "/workflows";
        scenario.builderMode = false;
        rerender(<BuilderModeEffects />);

        expect(setSelectedAgentName).toHaveBeenCalledWith("WeatherAgent");
        expect(navigateSpy).not.toHaveBeenCalled();
    });
});

describe("BuilderSessionRedirector", () => {
    const BUILD_ID = "3f2b8c1e-8a4d-4f6b-9c2a-1d2e3f4a5b6c";
    const redirectScenario = { sessionId: "", pathname: "/chat", agentId: "Builder" as string | undefined };
    const redirectNavigate = vi.fn();
    let BuilderSessionRedirector: React.ComponentType<{ navigate: (path: string) => void }>;

    beforeEach(async () => {
        vi.resetModules();
        redirectNavigate.mockReset();
        sessionStorage.clear();
        redirectScenario.sessionId = "";
        redirectScenario.pathname = "/chat";
        redirectScenario.agentId = "Builder";

        vi.doUnmock("@/utils/agentUtils");
        vi.doMock("@/providers/contexts", () => ({
            useBuilderContext: () => ({ builderMode: false }),
            useChatContext: () => ({ sessionId: redirectScenario.sessionId }),
        }));
        vi.doMock("@/providers/contexts/BuilderContext", () => ({ BUILDER_AGENT_NAME: "Builder" }));
        vi.doMock("react-router-dom", async importOriginal => ({
            ...(await importOriginal<typeof import("react-router-dom")>()),
            useLocation: () => ({ pathname: redirectScenario.pathname }),
        }));
        vi.doMock("@/api/client", () => ({ api: { webui: { get: vi.fn(async () => ({ agentId: redirectScenario.agentId })) } } }));

        ({ BuilderSessionRedirector } = await import("./BuilderEffects"));
    });

    const openSession = (sessionId: string) => {
        const { rerender } = render(<BuilderSessionRedirector navigate={redirectNavigate} />);
        redirectScenario.sessionId = sessionId;
        rerender(<BuilderSessionRedirector navigate={redirectNavigate} />);
    };

    const dispatchNavigate = (detail: Record<string, unknown>) => {
        render(<BuilderSessionRedirector navigate={redirectNavigate} />);
        window.dispatchEvent(new CustomEvent("agent-session-navigate", { detail }));
    };

    test("a Builder session opened outside the Builder moves to that session's Builder URL", async () => {
        openSession(BUILD_ID);

        await vi.waitFor(() => expect(redirectNavigate).toHaveBeenCalledWith(`/builder/${BUILD_ID}`));
        expect(sessionStorage.length).toBe(0);
    });

    test("an ephemeral test session opened outside the Builder pins it and opens the Builder", async () => {
        redirectScenario.agentId = "__test__tide";
        openSession(BUILD_ID);

        await vi.waitFor(() => expect(redirectNavigate).toHaveBeenCalledWith("/builder"));
        expect(sessionStorage.getItem("sam_test_session_pin")).toBe(BUILD_ID);
    });

    test("a session opened on a Builder session URL is left alone", async () => {
        redirectScenario.pathname = `/builder/${BUILD_ID}`;
        openSession(BUILD_ID);

        await new Promise(resolve => setTimeout(resolve, 0));
        expect(redirectNavigate).not.toHaveBeenCalled();
    });

    test("a Builder session hand-off navigates to the session's Builder URL", () => {
        dispatchNavigate({ sessionId: BUILD_ID, route: "/builder", agentId: "Builder", isEphemeralTest: false });

        expect(redirectNavigate).toHaveBeenCalledWith(`/builder/${BUILD_ID}`);
    });

    test("an ephemeral test session hand-off pins it and opens the Builder", () => {
        dispatchNavigate({ sessionId: BUILD_ID, route: "/builder", agentId: "__test__tide", isEphemeralTest: false });

        expect(redirectNavigate).toHaveBeenCalledWith("/builder");
        expect(sessionStorage.getItem("sam_test_session_pin")).toBe(BUILD_ID);
    });

    test("an ephemeral test session hand-off inside the Builder leaves the URL to the Builder page", () => {
        redirectScenario.pathname = `/builder/${BUILD_ID}`;
        dispatchNavigate({ sessionId: "4d5e6f70-8a4d-4f6b-9c2a-1d2e3f4a5b6c", route: "/builder", agentId: "__test__tide", isEphemeralTest: false });

        expect(redirectNavigate).not.toHaveBeenCalled();
        expect(sessionStorage.getItem("sam_test_session_pin")).toBeNull();
    });

    test("a hand-off to a route other than the Builder is ignored", () => {
        dispatchNavigate({ sessionId: BUILD_ID, route: "/custom", agentId: "Custom" });

        expect(redirectNavigate).not.toHaveBeenCalled();
    });
});
