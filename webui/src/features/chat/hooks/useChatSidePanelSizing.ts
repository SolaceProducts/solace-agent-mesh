// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useEffect, useRef, useState } from "react";
import type { Layout, PanelImperativeHandle, PanelSize } from "react-resizable-panels";

import { useSidePanelTransition } from "../useSidePanelTransition";

export const CHAT_SIDE_PANEL_ID = "chat-side-panel";
export const SIDE_PANEL_COLLAPSED_SIZE = 4;
export const SIDE_PANEL_SIZES = {
    default: 50,
    min: 20,
    max: 70,
};
const SIDE_PANEL_TRANSITION_MS = 300;
const EXPAND_SIDE_PANEL_EVENT = "expand-side-panel";

interface ChatSidePanelSizingOptions {
    isMobile: boolean;
    isSidePanelCollapsed: boolean;
    setIsSidePanelCollapsed: (collapsed: boolean) => void;
    openMobileSidePanel: () => void;
}

function isCollapsedSize(size: PanelSize) {
    return size.asPercentage <= SIDE_PANEL_COLLAPSED_SIZE + 1;
}

export function useChatSidePanelSizing({ isMobile, isSidePanelCollapsed, setIsSidePanelCollapsed, openMobileSidePanel }: ChatSidePanelSizingOptions) {
    const { isTransitioning, isTransitioningRef, startTransition } = useSidePanelTransition(SIDE_PANEL_TRANSITION_MS);
    const chatSidePanelRef = useRef<PanelImperativeHandle>(null);
    const lastExpandedSizeRef = useRef<number | null>(null);
    const [isSidePanelInLayout, setIsSidePanelInLayout] = useState(false);

    const expandedSize = useCallback(() => `${lastExpandedSizeRef.current || SIDE_PANEL_SIZES.default}%`, []);

    const handleSidepanelToggle = useCallback(
        (collapsed: boolean) => {
            startTransition();
            chatSidePanelRef.current?.resize(collapsed ? `${SIDE_PANEL_COLLAPSED_SIZE}%` : expandedSize());
        },
        [expandedSize, startTransition]
    );

    const handlePanelLayoutChange = useCallback((layout: Layout) => {
        setIsSidePanelInLayout(CHAT_SIDE_PANEL_ID in layout);
    }, []);

    const handleSidepanelResize = useCallback(
        (size: PanelSize, _id: string | number | undefined, prevSize: PanelSize | undefined) => {
            if (!isTransitioningRef.current && size.asPercentage >= SIDE_PANEL_SIZES.min) {
                lastExpandedSizeRef.current = size.asPercentage;
            }
            if (prevSize && isCollapsedSize(size) !== isCollapsedSize(prevSize)) {
                setIsSidePanelCollapsed(isCollapsedSize(size));
            }
        },
        [isTransitioningRef, setIsSidePanelCollapsed]
    );

    useEffect(() => {
        const sidePanel = isSidePanelInLayout ? chatSidePanelRef.current : null;
        if (sidePanel && isSidePanelCollapsed) {
            sidePanel.resize(`${SIDE_PANEL_COLLAPSED_SIZE}%`);
        }

        const handleExpandSidePanel = () => {
            if (isMobile) {
                openMobileSidePanel();
                return;
            }
            if (sidePanel && isSidePanelCollapsed) {
                startTransition();
                sidePanel.resize(expandedSize());
                setIsSidePanelCollapsed(false);
            }
        };

        globalThis.addEventListener(EXPAND_SIDE_PANEL_EVENT, handleExpandSidePanel);
        return () => {
            globalThis.removeEventListener(EXPAND_SIDE_PANEL_EVENT, handleExpandSidePanel);
        };
    }, [expandedSize, isMobile, isSidePanelCollapsed, isSidePanelInLayout, openMobileSidePanel, setIsSidePanelCollapsed, startTransition]);

    return {
        chatSidePanelRef,
        isSidePanelTransitioning: isTransitioning,
        handleSidepanelToggle,
        handleSidepanelResize,
        handlePanelLayoutChange,
    };
}
