// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { api } from "../client";

import { createPromptShares, deletePromptShare, getPromptShares, updatePromptShare } from "./service";

let getSpy: ReturnType<typeof vi.spyOn>;
let postSpy: ReturnType<typeof vi.spyOn>;
let patchSpy: ReturnType<typeof vi.spyOn>;
let deleteSpy: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
    getSpy = vi.spyOn(api.webui, "get");
    postSpy = vi.spyOn(api.webui, "post");
    patchSpy = vi.spyOn(api.webui, "patch");
    deleteSpy = vi.spyOn(api.webui, "delete");
});

afterEach(() => {
    vi.restoreAllMocks();
});

describe("getPromptShares", () => {
    test("calls GET on the shares collection and returns the paginated envelope", async () => {
        const envelope = {
            data: [
                {
                    id: "share-1",
                    userEmail: "editor@example.com",
                    accessLevel: "resource_editor",
                    sharedByEmail: "owner@example.com",
                    createdAt: "2026-05-29T08:00:00Z",
                    updatedAt: "2026-05-29T08:00:00Z",
                },
            ],
            meta: { pagination: { pageNumber: 1, pageSize: 1, totalPages: 1, count: 1, nextPage: null } },
        };
        getSpy.mockResolvedValue(envelope);

        const result = await getPromptShares("group-abc");

        expect(getSpy).toHaveBeenCalledWith("/api/v1/prompts/groups/group-abc/shares");
        expect(result).toEqual(envelope);
    });
});

describe("createPromptShares", () => {
    test("POSTs the shares list and returns the batch response", async () => {
        const requestBody = {
            shares: [{ userEmail: "editor@example.com", accessLevel: "resource_editor" as const }],
        };
        const responseBody = {
            created: [
                {
                    id: "share-1",
                    userEmail: "editor@example.com",
                    accessLevel: "resource_editor",
                    sharedByEmail: "owner@example.com",
                    createdAt: "2026-05-29T08:00:00Z",
                    updatedAt: "2026-05-29T08:00:00Z",
                },
            ],
            updated: [],
            totalProcessed: 1,
        };
        postSpy.mockResolvedValue(responseBody);

        const result = await createPromptShares("group-abc", requestBody);

        expect(postSpy).toHaveBeenCalledWith("/api/v1/prompts/groups/group-abc/shares", requestBody);
        expect(result).toEqual(responseBody);
    });
});

describe("updatePromptShare", () => {
    test("PATCHes the recipient's share with the new access level, encoding the email", async () => {
        const responseBody = { id: "share-1", userEmail: "a+b@example.com", accessLevel: "resource_editor" };
        patchSpy.mockResolvedValue(responseBody);

        const result = await updatePromptShare("group-abc", "a+b@example.com", "resource_editor");

        expect(patchSpy).toHaveBeenCalledWith("/api/v1/prompts/groups/group-abc/shares/a%2Bb%40example.com", { accessLevel: "resource_editor" });
        expect(result).toEqual(responseBody);
    });
});

describe("deletePromptShare", () => {
    test("DELETEs the recipient's share, encoding the email", async () => {
        deleteSpy.mockResolvedValue(undefined);

        const result = await deletePromptShare("group-abc", "a+b@example.com");

        expect(deleteSpy).toHaveBeenCalledWith("/api/v1/prompts/groups/group-abc/shares/a%2Bb%40example.com");
        expect(result).toBeUndefined();
    });
});
