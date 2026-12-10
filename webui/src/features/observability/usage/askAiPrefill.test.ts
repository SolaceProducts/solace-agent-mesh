// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { describe, expect, test } from "vitest";

import { detectVariables } from "@/utils/promptUtils";

import { buildUsageAskAiPrefill } from "./askAiPrefill";
import type { UsageRange } from "./usagePeriod";

const ID = "0192f1a0-7c21-7d4e-9b1a-3f5e2c8d9a10";
const LAST_7_DAYS: UsageRange = { kind: "preset", preset: "last_7_days" };

describe("buildUsageAskAiPrefill", () => {
    test.each([
        { preset: "this_month", period: "this month" },
        { preset: "last_month", period: "last month" },
        { preset: "last_7_days", period: "in the last 7 days" },
        { preset: "last_30_days", period: "in the last 30 days" },
        { preset: "last_90_days", period: "in the last 90 days" },
    ] as const)("words $preset as report_usage does", ({ preset, period }) => {
        expect(buildUsageAskAiPrefill({ kind: "preset", preset }, "agents")).toBe(`Which agents drove Agent Mesh's cost ${period}?`);
    });

    test.each(["agents", "workflows", "users", "models"] as const)("on the %s tab, asks which %s drove the cost", kind => {
        expect(buildUsageAskAiPrefill(LAST_7_DAYS, kind)).toBe(`Which ${kind} drove Agent Mesh's cost in the last 7 days?`);
    });

    test("names a custom range by its days, as startDate and endDate take them", () => {
        expect(buildUsageAskAiPrefill({ kind: "custom", from: "2026-10-01", to: "2026-10-15" }, "models")).toBe("Which models drove Agent Mesh's cost from 2026-10-01 to 2026-10-15?");
    });

    test.each([
        { kind: "agents", noun: "agent" },
        { kind: "workflows", noun: "workflow" },
        { kind: "users", noun: "user" },
        { kind: "models", noun: "model" },
    ] as const)("asks what drove a $noun's cost, by name and id", ({ kind, noun }) => {
        expect(buildUsageAskAiPrefill(LAST_7_DAYS, { kind, ref: { id: ID }, name: "Research" })).toBe(`What drove the cost of the ${noun} "Research" (id ${ID}) in the last 7 days?`);
    });

    test("names a subject with no id by its booked name", () => {
        expect(buildUsageAskAiPrefill(LAST_7_DAYS, { kind: "agents", ref: { bookedName: "OrchestratorAgent" }, name: "Orchestrator" })).toBe('What drove the cost of the agent "OrchestratorAgent" in the last 7 days?');
    });

    test("names a subject with no name by its id", () => {
        expect(buildUsageAskAiPrefill(LAST_7_DAYS, { kind: "users", ref: { id: ID } })).toBe(`What drove the cost of the user with id ${ID} in the last 7 days?`);
    });

    test.each([
        { ref: { id: ID }, name: "{{team}} Router", named: '"{ {team} } Router" (id ' + ID + ")" },
        { ref: { bookedName: "{{{team}}}" }, name: undefined, named: '"{ { {team} } }"' },
        { ref: { id: ID }, name: 'The "Fast" Agent', named: String.raw`"The \"Fast\" Agent"` + ` (id ${ID})` },
    ])("keeps the name $name a plain quoted name, never a prompt variable", ({ ref, name, named }) => {
        const prefill = buildUsageAskAiPrefill(LAST_7_DAYS, { kind: "agents", ref, name });

        expect(prefill).toBe(`What drove the cost of the agent ${named} in the last 7 days?`);
        expect(detectVariables(prefill)).toEqual([]);
    });

    test("names a one-day custom range as that day", () => {
        expect(buildUsageAskAiPrefill({ kind: "custom", from: "2026-10-01", to: "2026-10-01" }, { kind: "agents", ref: { id: ID }, name: "Research" })).toBe(`What drove the cost of the agent "Research" (id ${ID}) on 2026-10-01?`);
    });
});
