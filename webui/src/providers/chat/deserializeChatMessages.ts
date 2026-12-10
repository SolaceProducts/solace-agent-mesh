// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { BUILD_MANIFEST_ARTIFACT_FILENAME, BUILDER_PRIVATE_ARTIFACTS } from "@/features/builder/builderArtifacts";
import { partArtifactName, partTags } from "@/features/chat/artifactTags";

import type { AttachedArtifactRef, MessageFE, PartFE } from "@/types";

import { removeArtifactMarkers, stripVersionSuffix } from "./artifactMarkers";

interface StoredFileAttachment {
    name: string;
    type?: string;
    uri?: string;
    size?: number;
}

interface StoredUploadedFile {
    name: string;
    type: string;
}

interface StoredBubble {
    id?: string;
    type: "user" | "agent";
    text?: string;
    parts?: PartFE[];
    files?: StoredFileAttachment[];
    uploadedFiles?: StoredUploadedFile[];
    attachedArtifacts?: AttachedArtifactRef[];
    artifactNotification?: unknown;
    isError?: boolean;
    isWarning?: boolean;
    displayHtml?: string;
    contextQuote?: string;
    contextQuoteSourceId?: string;
    senderDisplayName?: string;
    senderEmail?: string;
    progressUpdates?: MessageFE["progressUpdates"];
    thinkingContent?: string;
    isThinkingComplete?: boolean;
    userInputRequest?: MessageFE["userInputRequest"];
    authenticationLink?: MessageFE["authenticationLink"];
    metadata?: MessageFE["metadata"];

    sender_display_name?: string;
    sender_email?: string;
}

interface StoredTask {
    taskId: string;
    messageBubbles: StoredBubble[];
    taskMetadata?: unknown;
    createdAt: number | string;
}

const normalizeCreatedAt = (v: number | string): number => (typeof v === "number" ? v : Date.parse(v) || 0);

const ARTIFACT_RETURN_REGEX = /«artifact_return:([^»]+)»/g;
const ARTIFACT_REGEX = /«artifact:([^»]+)»/g;

function isSuppressedArtifactPart(filename: string): boolean {
    const clean = stripVersionSuffix(filename);
    if (clean === BUILD_MANIFEST_ARTIFACT_FILENAME) return false;
    return BUILDER_PRIVATE_ARTIFACTS.has(clean);
}

function createArtifactPart(filename: string, sessionId: string, tags?: string[]) {
    const cleanFilename = stripVersionSuffix(filename);
    return {
        kind: "artifact" as const,
        status: "completed" as const,
        name: cleanFilename,
        file: {
            name: cleanFilename,
            uri: `artifact://${sessionId}/${cleanFilename}`,
        },
        ...(tags ? { tags } : {}),
    };
}

function structuralArtifactTags(parts: PartFE[] | undefined): Map<string, string[]> {
    const byFilename = new Map<string, string[]>();
    for (const part of parts ?? []) {
        const name = partArtifactName(part);
        const tags = partTags(part);
        if (name && tags?.length) {
            byFilename.set(stripVersionSuffix(name), tags);
        }
    }
    return byFilename;
}

function extractArtifactMarkers(text: string, sessionId: string, addedArtifacts: Set<string>, processedParts: PartFE[], tagsByFilename: Map<string, string[]>): void {
    ARTIFACT_RETURN_REGEX.lastIndex = 0;
    ARTIFACT_REGEX.lastIndex = 0;

    let match;
    while ((match = ARTIFACT_RETURN_REGEX.exec(text)) !== null) {
        const artifactFilename = match[1];
        const normalizedFilename = stripVersionSuffix(artifactFilename);

        if (!addedArtifacts.has(normalizedFilename)) {
            addedArtifacts.add(normalizedFilename);
            if (!isSuppressedArtifactPart(artifactFilename)) {
                processedParts.push(createArtifactPart(artifactFilename, sessionId, tagsByFilename.get(normalizedFilename)));
            }
        }
    }

    while ((match = ARTIFACT_REGEX.exec(text)) !== null) {
        const artifactFilename = match[1];
        if (!addedArtifacts.has(artifactFilename)) {
            addedArtifacts.add(artifactFilename);
            if (!isSuppressedArtifactPart(artifactFilename)) {
                processedParts.push(createArtifactPart(artifactFilename, sessionId, tagsByFilename.get(stripVersionSuffix(artifactFilename))));
            }
        }
    }
}

function answeredOnRestore(bubbles: StoredBubble[], index: number): boolean {
    const request = bubbles[index].userInputRequest;
    if (!request || request.responded) return !!request?.responded;
    if (request.timedOut || request.cancelled) return false;
    return bubbles.slice(index + 1).some(later => !later.userInputRequest);
}

interface PartRestore {
    sessionId: string;
    addedArtifacts: Set<string>;
    processedParts: PartFE[];
    tagsByFilename: Map<string, string[]>;
}

function restoreTextPart(text: string, restore: PartRestore): void {
    extractArtifactMarkers(text, restore.sessionId, restore.addedArtifacts, restore.processedParts, restore.tagsByFilename);
    const textContent = removeArtifactMarkers(text).replaceAll(/«{1,3}\s*status_update:[^»]+»{1,3}\n?/g, "");
    if (textContent.trim()) {
        restore.processedParts.push({ kind: "text", text: textContent });
    }
}

function restoreArtifactPart(part: PartFE, artifactName: string, restore: PartRestore): void {
    if (!artifactName || restore.addedArtifacts.has(artifactName)) return;
    restore.addedArtifacts.add(artifactName);
    if (!isSuppressedArtifactPart(artifactName)) {
        restore.processedParts.push(part);
    }
}

function restoreFilePart(part: PartFE, fileName: string, restore: PartRestore): void {
    if (fileName && (BUILDER_PRIVATE_ARTIFACTS.has(fileName) || restore.addedArtifacts.has(fileName))) return;
    if (fileName) {
        restore.addedArtifacts.add(fileName);
    }
    restore.processedParts.push(part);
}

function isBuildActivateRequest(part: PartFE): boolean {
    return part.kind === "data" && (part as { data?: { type?: string } }).data?.type === "request_build_activate";
}

function restorePart(part: PartFE, restore: PartRestore): void {
    if (part.kind === "text" && "text" in part && part.text) {
        restoreTextPart(part.text as string, restore);
    } else if (part.kind === "artifact" && "name" in part) {
        restoreArtifactPart(part, part.name as string, restore);
    } else if (part.kind === "file") {
        restoreFilePart(part, stripVersionSuffix(part.file?.name ?? ""), restore);
    } else if (!isBuildActivateRequest(part)) {
        restore.processedParts.push(part);
    }
}

function restoreParts(bubble: StoredBubble, sessionId: string): PartFE[] {
    const originalParts: PartFE[] = bubble.parts ?? [{ kind: "text", text: bubble.text ?? "" }];
    const restore: PartRestore = { sessionId, addedArtifacts: new Set<string>(), processedParts: [], tagsByFilename: structuralArtifactTags(bubble.parts) };
    if (bubble.text) {
        extractArtifactMarkers(bubble.text, sessionId, restore.addedArtifacts, restore.processedParts, restore.tagsByFilename);
    }
    for (const part of originalParts) {
        restorePart(part, restore);
    }
    return restore.processedParts;
}

type OptionalBubbleFields = Partial<Pick<MessageFE, "progressUpdates" | "thinkingContent" | "isThinkingComplete" | "userInputRequest" | "authenticationLink">>;

function optionalBubbleFields(bubbles: StoredBubble[], bubbleIndex: number): OptionalBubbleFields {
    const bubble = bubbles[bubbleIndex];
    return {
        ...(bubble.progressUpdates && bubble.progressUpdates.length > 0 ? { progressUpdates: bubble.progressUpdates } : {}),
        ...((bubble.thinkingContent?.length ?? 0) > 0 ? { thinkingContent: bubble.thinkingContent, isThinkingComplete: bubble.isThinkingComplete ?? true } : {}),
        ...(bubble.userInputRequest ? { userInputRequest: { ...bubble.userInputRequest, responded: answeredOnRestore(bubbles, bubbleIndex) } } : {}),
        ...(bubble.authenticationLink ? { authenticationLink: bubble.authenticationLink } : {}),
    };
}

export function deserializeChatMessages(task: StoredTask, sessionId: string): MessageFE[] {
    return task.messageBubbles.map((bubble, bubbleIndex) => ({
        taskId: task.taskId,
        createdAt: normalizeCreatedAt(task.createdAt),
        role: bubble.type === "user" ? "user" : "agent",
        parts: restoreParts(bubble, sessionId),
        isUser: bubble.type === "user",
        isComplete: true,
        files: bubble.files,
        uploadedFiles: bubble.uploadedFiles as MessageFE["uploadedFiles"],
        attachedArtifacts: bubble.attachedArtifacts,
        artifactNotification: bubble.artifactNotification,
        isError: bubble.isError,
        isWarning: bubble.isWarning,
        displayHtml: bubble.displayHtml,
        contextQuote: bubble.contextQuote,
        contextQuoteSourceId: bubble.contextQuoteSourceId,
        senderDisplayName: bubble.senderDisplayName ?? bubble.sender_display_name,
        senderEmail: bubble.senderEmail ?? bubble.sender_email,
        ...optionalBubbleFields(task.messageBubbles, bubbleIndex),
        metadata: {
            ...bubble.metadata,
            messageId: bubble.id,
            sessionId,
            lastProcessedEventSequence: 0,
        },
    }));
}
