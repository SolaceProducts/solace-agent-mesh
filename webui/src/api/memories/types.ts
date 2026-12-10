// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export type MemoryScope = "user" | "project" | "agent";

export type MemoryKind = "correction" | "preference" | "profile" | "fact" | "procedure";

export type MemoryOrigin = "user_turn" | "tool_result" | "background" | "human_edit";

export type MemoryReviewState = "none" | "pending" | "approved" | "rejected";

export interface MemoryEntry {
    id: string;
    scope: MemoryScope;
    agentName?: string;
    kind: MemoryKind;
    content: string;
    origin: MemoryOrigin;
    creatorType: "human" | "agent";
    reviewState: MemoryReviewState;
    version: number;
    useCount: number;
    inDigest: boolean;
    createdAt: string;
    updatedAt: string;
    lastUsedAt?: string;
}

export interface MemorySettings {
    enabled: boolean;
    erasedAt?: string;
    usedEntries: number;
    usedChars: number;
    maxEntries: number;
    maxTotalChars: number;
    maxEntryChars: number;
}

export interface MemoryAuditEvent {
    id: string;
    at: string;
    actorType: "agent" | "human";
    actorId: string;
    action: "add" | "patch" | "supersede" | "delete" | "approve" | "reject" | "revoke" | "erase" | "disable" | "enable";
    entryId?: string;
    scope?: MemoryScope;
    sourceTaskId?: string;
}

export interface CreateMemoryRequest {
    kind: MemoryKind;
    content: string;
}

export interface UpdateMemoryRequest {
    version: number;
    kind?: MemoryKind;
    content: string;
}

export interface UpdateMemoryReviewRequest {
    agentName: string;
    version: number;
    state: "approved" | "rejected";
}

export const MEMORY_KINDS: readonly MemoryKind[] = ["correction", "preference", "profile", "fact", "procedure"];
