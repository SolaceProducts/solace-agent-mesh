// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fn } from "storybook/test";

export function stubClipboard() {
    const writeText = fn(() => Promise.resolve());
    const write = fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { value: { writeText, write }, writable: true, configurable: true });
    return { writeText, write };
}
