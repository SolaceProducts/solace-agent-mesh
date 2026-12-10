// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, renderHook } from "@testing-library/react";
import type { PanelImperativeHandle, PanelSize } from "react-resizable-panels";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { CHAT_SIDE_PANEL_ID, SIDE_PANEL_SIZES, useChatSidePanelSizing } from "./useChatSidePanelSizing";

const percent = (asPercentage: number): PanelSize => ({ asPercentage, inPixels: asPercentage * 10 });

function fakePanel(): PanelImperativeHandle {
    return { resize: vi.fn(), collapse: vi.fn(), expand: vi.fn(), getSize: vi.fn(), isCollapsed: vi.fn() } as unknown as PanelImperativeHandle;
}

function renderSizing(overrides: Readonly<{ isMobile?: boolean; isSidePanelCollapsed?: boolean }> = {}) {
    const options = {
        isMobile: false,
        isSidePanelCollapsed: false,
        setIsSidePanelCollapsed: vi.fn<(collapsed: boolean) => void>(),
        openMobileSidePanel: vi.fn<() => void>(),
        ...overrides,
    };
    const hook = renderHook(props => useChatSidePanelSizing(props), { initialProps: options });
    const panel = fakePanel();
    hook.result.current.chatSidePanelRef.current = panel;
    return { ...hook, options, panel };
}

beforeEach(() => {
    vi.useFakeTimers();
});
afterEach(() => {
    vi.useRealTimers();
});

describe("useChatSidePanelSizing", () => {
    test("toggles the side panel between the collapsed size and the last expanded size", () => {
        const { result, panel } = renderSizing();

        act(() => {
            result.current.handleSidepanelResize(percent(35), CHAT_SIDE_PANEL_ID, undefined);
        });
        act(() => {
            vi.runAllTimers();
            result.current.handleSidepanelToggle(true);
        });
        act(() => {
            result.current.handleSidepanelToggle(false);
        });

        expect(panel.resize).toHaveBeenNthCalledWith(1, "4%");
        expect(panel.resize).toHaveBeenNthCalledWith(2, "35%");
    });

    test("expands to the default size when the panel has never been expanded", () => {
        const { result, panel } = renderSizing();

        act(() => {
            result.current.handleSidepanelToggle(false);
        });

        expect(panel.resize).toHaveBeenCalledWith(`${SIDE_PANEL_SIZES.default}%`);
    });

    test("reports a collapse or an expand only when the size crosses the collapsed threshold", () => {
        const { result, options } = renderSizing();

        act(() => {
            result.current.handleSidepanelResize(percent(40), CHAT_SIDE_PANEL_ID, percent(50));
            result.current.handleSidepanelResize(percent(4), CHAT_SIDE_PANEL_ID, percent(40));
            result.current.handleSidepanelResize(percent(30), CHAT_SIDE_PANEL_ID, percent(4));
        });

        expect(options.setIsSidePanelCollapsed.mock.calls).toEqual([[true], [false]]);
    });

    test("does not remember a size reached during a toggle transition", () => {
        const { result, panel } = renderSizing();

        act(() => {
            result.current.handleSidepanelToggle(true);
            result.current.handleSidepanelResize(percent(25), CHAT_SIDE_PANEL_ID, percent(50));
        });
        act(() => {
            vi.runAllTimers();
            result.current.handleSidepanelToggle(false);
        });

        expect(panel.resize).toHaveBeenLastCalledWith(`${SIDE_PANEL_SIZES.default}%`);
    });

    test("opens the mobile side panel when asked to expand on mobile", () => {
        const { options } = renderSizing({ isMobile: true });

        act(() => {
            window.dispatchEvent(new Event("expand-side-panel"));
        });

        expect(options.openMobileSidePanel).toHaveBeenCalledOnce();
    });

    test("leaves the side panel alone until the group has laid it out", () => {
        const { result, panel, options, rerender } = renderSizing({ isSidePanelCollapsed: true });

        rerender({ ...options });
        act(() => {
            window.dispatchEvent(new Event("expand-side-panel"));
        });
        expect(panel.resize).not.toHaveBeenCalled();

        act(() => {
            result.current.handlePanelLayoutChange({ "chat-panel": 96, [CHAT_SIDE_PANEL_ID]: 4 });
        });
        expect(panel.resize).toHaveBeenLastCalledWith("4%");

        act(() => {
            window.dispatchEvent(new Event("expand-side-panel"));
        });
        expect(panel.resize).toHaveBeenLastCalledWith(`${SIDE_PANEL_SIZES.default}%`);
        expect(options.setIsSidePanelCollapsed).toHaveBeenCalledWith(false);
    });
});
