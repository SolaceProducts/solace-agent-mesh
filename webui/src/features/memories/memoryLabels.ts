// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { MemoryAuditEvent, MemoryEntry, MemoryKind } from "@/api/memories";

const KIND_LABELS: Record<MemoryKind, string> = {
    correction: "Correction",
    preference: "Preference",
    profile: "About you",
    fact: "Fact",
    procedure: "How-to",
};

export function kindLabel(kind: MemoryKind): string {
    return KIND_LABELS[kind] ?? kind;
}

export function sourceLabel(entry: MemoryEntry): string {
    if (entry.creatorType === "human") return "Written by you";
    switch (entry.origin) {
        case "background":
            return "Learned after a conversation";
        case "tool_result":
            return "Saved while reading a tool result";
        default:
            return "Saved during a conversation";
    }
}

const ACTION_LABELS: Record<MemoryAuditEvent["action"], string> = {
    add: "Saved a note",
    patch: "Corrected a note",
    supersede: "Replaced a note",
    delete: "Deleted a note",
    approve: "Approved agent knowledge",
    reject: "Rejected agent knowledge",
    revoke: "Revoked agent knowledge",
    erase: "Erased all memory",
    disable: "Turned memory off",
    enable: "Turned memory on",
};

export function actionLabel(event: MemoryAuditEvent): string {
    return ACTION_LABELS[event.action] ?? event.action;
}

const REVIEW_ACTIONS: ReadonlySet<MemoryAuditEvent["action"]> = new Set(["approve", "reject", "revoke"]);

export function actorLabel(event: MemoryAuditEvent): string {
    if (event.actorType === "agent") return event.actorId;
    if (REVIEW_ACTIONS.has(event.action)) return "A reviewer";
    if (event.scope === "project") return "The project owner";
    return "You";
}
