// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, it } from "vitest";

import { collectExtensions, type WithheldExtension, type WithheldExtensionModule } from "./withheld";

const first: WithheldExtension = { routes: [{ path: "first" }] };
const second: WithheldExtension = { routes: [{ path: "second" }] };

interface Case {
    name: string;
    modules: Record<string, WithheldExtensionModule>;
    want: WithheldExtension[];
}

describe("collectExtensions", () => {
    it.each<Case>([
        { name: "finds nothing when no withheld feature is present", modules: {}, want: [] },
        { name: "orders extensions by their path", modules: { "../withheld/zeta/extension.ts": { extension: second }, "../withheld/alpha/extension.tsx": { extension: first } }, want: [first, second] },
        { name: "skips a module that exports no extension", modules: { "../withheld/alpha/extension.ts": {}, "../withheld/beta/extension.ts": { extension: second } }, want: [second] },
    ])("$name", ({ modules, want }) => {
        expect(collectExtensions(modules)).toEqual(want);
    });
});
