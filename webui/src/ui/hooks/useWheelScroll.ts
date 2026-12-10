// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { type RefObject, useEffect } from "react";

const WHEEL_LINE_HEIGHT_PX = 16;

const NON_PASSIVE_CAPTURE_OPTIONS: AddEventListenerOptions = { capture: true, passive: false };

const wheelDeltaToPixels = (e: WheelEvent, el: HTMLElement): number => {
    if (e.deltaMode === WheelEvent.DOM_DELTA_LINE) return e.deltaY * WHEEL_LINE_HEIGHT_PX;
    if (e.deltaMode === WheelEvent.DOM_DELTA_PAGE) return e.deltaY * el.clientHeight;
    return e.deltaY;
};

export function useWheelScroll(ref: RefObject<HTMLElement | null>, active: boolean) {
    useEffect(() => {
        if (!active) return;
        const onWheel = (e: WheelEvent) => {
            const el = ref.current;
            if (!el || !(e.target instanceof Node) || !el.contains(e.target)) return;
            const maxScroll = el.scrollHeight - el.clientHeight;
            if (maxScroll <= 0) return;
            const next = Math.max(0, Math.min(maxScroll, el.scrollTop + wheelDeltaToPixels(e, el)));
            if (next === el.scrollTop) return;
            el.scrollTop = next;
            e.preventDefault();
        };
        document.addEventListener("wheel", onWheel, NON_PASSIVE_CAPTURE_OPTIONS);
        return () => document.removeEventListener("wheel", onWheel, { capture: true });
    }, [ref, active]);
}
