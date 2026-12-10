// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { beforeEach, describe, expect, test, vi } from "vitest";

import type * as ServiceModule from "@/api/artifactShare/service";

const mockGet = vi.fn();
const mockPost = vi.fn();
const mockPatch = vi.fn();
const mockDelete = vi.fn();
const mockGetErrorFromResponse = vi.fn();

const share = {
    id: "abcdefghijklmnopqrstu",
    filename: "report.html",
    title: "",
    mimeType: "text/html",
    version: 2,
    followLatest: false,
    allowedDomains: [],
    generalAccess: "invited" as const,
    revocationId: "rev-1",
    shareUrl: "https://sam.example/#/artifactShare/abcdefghijklmnopqrstu",
    isOwner: true,
    sessionId: "sess-1",
    owner: { name: "Owner Person", email: "owner@example.com" },
    revision: "0",
    createdAt: "2026-01-01T00:00:00.000+00:00",
    updatedAt: "2026-01-01T00:00:00.000+00:00",
};

const emptyPage = { data: [], meta: { pagination: { pageNumber: 1, count: 0, pageSize: 0, nextPage: null, totalPages: 1 } } };

describe("artifactShare service", () => {
    let service: typeof ServiceModule;

    beforeEach(async () => {
        vi.resetModules();
        mockGet.mockReset();
        mockPost.mockReset();
        mockPatch.mockReset();
        mockDelete.mockReset();
        mockGetErrorFromResponse.mockReset();

        vi.doMock("@/api/client", () => ({
            api: { webui: { get: mockGet, post: mockPost, patch: mockPatch, delete: mockDelete } },
            getErrorFromResponse: mockGetErrorFromResponse,
        }));

        service = await import("@/api/artifactShare/service");
    });

    describe("createArtifactShare", () => {
        test("posts the request body and returns the share", async () => {
            mockPost.mockResolvedValue(share);
            const request = { sessionId: "sess-1", filename: "report.html", version: 2 };

            const result = await service.createArtifactShare(request);

            expect(mockPost).toHaveBeenCalledWith("/api/v1/artifactShares", request);
            expect(result).toBe(share);
        });
    });

    describe("listArtifactShares", () => {
        test("omits the query string when no filters are given", async () => {
            mockGet.mockResolvedValue(emptyPage);

            await service.listArtifactShares();

            expect(mockGet).toHaveBeenCalledWith("/api/v1/artifactShares");
        });

        test("encodes every filter as a query param", async () => {
            mockGet.mockResolvedValue(emptyPage);

            await service.listArtifactShares({ sessionId: "sess-1", filename: "my report.html", pageNumber: 2, pageSize: 10 });

            expect(mockGet).toHaveBeenCalledWith("/api/v1/artifactShares?sessionId=sess-1&filename=my+report.html&pageNumber=2&pageSize=10");
        });
    });

    describe("getArtifactShare", () => {
        test("gets the share by id", async () => {
            mockGet.mockResolvedValue(share);

            const result = await service.getArtifactShare(share.id);

            expect(mockGet).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}`);
            expect(result).toBe(share);
        });
    });

    describe("getArtifactShareContent", () => {
        test("returns the bytes as base64 with the MIME type stripped of parameters", async () => {
            mockGet.mockResolvedValue({
                ok: true,
                status: 200,
                headers: new Headers({ "Content-Type": "text/html; charset=utf-8" }),
                blob: vi.fn().mockResolvedValue(new Blob(["<p>hi</p>"], { type: "text/html" })),
            });

            const result = await service.getArtifactShareContent(share.id);

            expect(mockGet).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}/content`, { fullResponse: true });
            expect(result).toEqual({ content: btoa("<p>hi</p>"), mimeType: "text/html", size: 9, previewSkipped: false });
        });

        test("falls back to octet-stream when the response has no Content-Type", async () => {
            mockGet.mockResolvedValue({
                ok: true,
                status: 200,
                headers: new Headers(),
                blob: vi.fn().mockResolvedValue(new Blob(["x"])),
            });

            const result = await service.getArtifactShareContent(share.id);

            expect(result.mimeType).toBe("application/octet-stream");
        });

        test.each([
            ["resolves", () => vi.fn().mockResolvedValue(undefined)],
            ["rejects", () => vi.fn().mockRejectedValue(new Error("stream already errored"))],
        ])("skips reading a body larger than the preview limit and reports its size when cancelling %s", async (_, makeCancel) => {
            const cancel = makeCancel();
            const blob = vi.fn();
            const size = service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES + 1;
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers({ "Content-Type": "video/mp4", "Content-Length": String(size) }), body: { cancel }, blob });

            const result = await service.getArtifactShareContent(share.id);

            expect(result).toEqual({ content: "", mimeType: "video/mp4", size, previewSkipped: true });
            expect(cancel).toHaveBeenCalledTimes(1);
            expect(blob).not.toHaveBeenCalled();
        });

        function streamOf(chunks: Array<{ byteLength: number }>) {
            const cancel = vi.fn().mockResolvedValue(undefined);
            const read = vi.fn();
            for (const value of chunks) read.mockResolvedValueOnce({ done: false, value });
            read.mockResolvedValue({ done: true, value: undefined });
            return { body: { getReader: () => ({ read, cancel }) }, read, cancel };
        }

        test("stops reading a body with no Content-Length once it passes the preview limit", async () => {
            const half = service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES / 2;
            const stream = streamOf([{ byteLength: half }, { byteLength: half }, { byteLength: 1 }, { byteLength: 1 }]);
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers({ "Content-Type": "text/csv" }), body: stream.body });

            const result = await service.getArtifactShareContent(share.id);

            expect(result).toEqual({ content: "", mimeType: "text/csv", size: service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES + 1, previewSkipped: true });
            expect(stream.cancel).toHaveBeenCalledTimes(1);
            expect(stream.read).toHaveBeenCalledTimes(3);
        });

        test("still skips the preview when cancelling the oversized stream fails", async () => {
            const stream = streamOf([{ byteLength: service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES + 1 }]);
            stream.cancel.mockRejectedValue(new Error("stream already errored"));
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers({ "Content-Type": "text/csv" }), body: stream.body });

            const result = await service.getArtifactShareContent(share.id);

            expect(result).toEqual({ content: "", mimeType: "text/csv", size: service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES + 1, previewSkipped: true });
        });

        test("assembles a streamed body under the limit", async () => {
            const stream = streamOf([new TextEncoder().encode("<p>"), new TextEncoder().encode("hi</p>")]);
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers({ "Content-Type": "text/html", "Content-Length": "not-a-number" }), body: stream.body });

            const result = await service.getArtifactShareContent(share.id);

            expect(result).toEqual({ content: btoa("<p>hi</p>"), mimeType: "text/html", size: 9, previewSkipped: false });
            expect(stream.cancel).not.toHaveBeenCalled();
        });

        test("still previews a body declared at exactly the limit", async () => {
            mockGet.mockResolvedValue({
                ok: true,
                status: 200,
                headers: new Headers({ "Content-Type": "text/plain", "Content-Length": String(service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES) }),
                blob: vi.fn().mockResolvedValue(new Blob(["x"])),
            });

            const result = await service.getArtifactShareContent(share.id);

            expect(result.previewSkipped).toBe(false);
        });

        test("skips a body without a stream when it turns out larger than the limit", async () => {
            const big = { size: service.ARTIFACT_SHARE_PREVIEW_MAX_BYTES + 1 };
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers({ "Content-Type": "text/plain" }), blob: vi.fn().mockResolvedValue(big) });

            const result = await service.getArtifactShareContent(share.id);

            expect(result).toEqual({ content: "", mimeType: "text/plain", size: big.size, previewSkipped: true });
        });

        test("downloads the whole body on request", async () => {
            const body = new Blob(["big"]);
            mockGet.mockResolvedValue({ ok: true, status: 200, headers: new Headers(), blob: vi.fn().mockResolvedValue(body) });

            await expect(service.downloadArtifactShareContent(share.id)).resolves.toBe(body);
            expect(mockGet).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}/content`, { fullResponse: true });
        });

        test.each([401, 403, 404])("surfaces HTTP %i on the thrown error", async status => {
            const response = { ok: false, status };
            mockGet.mockResolvedValue(response);
            mockGetErrorFromResponse.mockResolvedValue("nope");

            const error = await service.getArtifactShareContent(share.id).catch(e => e);

            expect(error).toBeInstanceOf(Error);
            expect(error.message).toBe("nope");
            expect(service.getHttpStatus(error)).toBe(status);
            expect(mockGetErrorFromResponse).toHaveBeenCalledWith(response);
        });
    });

    describe("updateArtifactShare", () => {
        test("patches the share", async () => {
            mockPatch.mockResolvedValue(share);

            await service.updateArtifactShare(share.id, { followLatest: false });

            expect(mockPatch).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}`, { followLatest: false });
        });

        test("patches the general access", async () => {
            mockPatch.mockResolvedValue({ ...share, generalAccess: "organization" });

            const result = await service.updateArtifactShare(share.id, { generalAccess: "organization" });

            expect(mockPatch).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}`, { generalAccess: "organization" });
            expect(result.generalAccess).toBe("organization");
        });
    });

    describe("user grants", () => {
        test("lists grants", async () => {
            mockGet.mockResolvedValue(emptyPage);

            await service.listArtifactShareUsers(share.id);

            expect(mockGet).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}/users`);
        });

        test("adds grants as viewers", async () => {
            mockPost.mockResolvedValue(undefined);

            await service.addArtifactShareUsers(share.id, ["a@example.com", "b@example.com"]);

            expect(mockPost).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}/users`, {
                shares: [
                    { userEmail: "a@example.com", accessLevel: "resource_viewer" },
                    { userEmail: "b@example.com", accessLevel: "resource_viewer" },
                ],
            });
        });

        test("removes grants with a JSON body", async () => {
            mockDelete.mockResolvedValue({ ok: true, status: 204 });

            await service.removeArtifactShareUsers(share.id, ["a@example.com"]);

            expect(mockDelete).toHaveBeenCalledWith(`/api/v1/artifactShares/${share.id}/users`, {
                fullResponse: true,
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify({ userEmails: ["a@example.com"] }),
            });
        });

        test("throws with the status when removing grants fails", async () => {
            mockDelete.mockResolvedValue({ ok: false, status: 403 });
            mockGetErrorFromResponse.mockResolvedValue("Forbidden");

            const error = await service.removeArtifactShareUsers(share.id, ["a@example.com"]).catch(e => e);

            expect(error.message).toBe("Forbidden");
            expect(service.getHttpStatus(error)).toBe(403);
        });
    });

    describe("listArtifactSharesSharedWithMe", () => {
        const page = (ids: string[], pageNumber: number, nextPage: number | null) => ({
            data: ids.map(id => ({ id })),
            meta: { pagination: { pageNumber, count: 3, pageSize: 100, nextPage, totalPages: 2 } },
        });

        test("reads every page of the links the caller was invited to", async () => {
            mockGet.mockResolvedValueOnce(page(["a", "b"], 1, 2)).mockResolvedValueOnce(page(["c"], 2, null));

            const result = await service.listArtifactSharesSharedWithMe();

            expect(result.map(item => item.id)).toEqual(["a", "b", "c"]);
            expect(mockGet).toHaveBeenNthCalledWith(1, "/api/v1/artifactShares/sharedWithMe?pageNumber=1&pageSize=100");
            expect(mockGet).toHaveBeenNthCalledWith(2, "/api/v1/artifactShares/sharedWithMe?pageNumber=2&pageSize=100");
            expect(mockGet).toHaveBeenCalledTimes(2);
        });

        test("lists a link once when a share shifts it onto the next page between reads", async () => {
            mockGet.mockResolvedValueOnce(page(["a", "b"], 1, 2)).mockResolvedValueOnce(page(["b", "c"], 2, null));

            const result = await service.listArtifactSharesSharedWithMe();

            expect(result.map(item => item.id)).toEqual(["a", "b", "c"]);
        });

        test("stops when the server points back at a page it already sent", async () => {
            mockGet.mockResolvedValueOnce(page(["a"], 1, 1));

            const result = await service.listArtifactSharesSharedWithMe();

            expect(result.map(item => item.id)).toEqual(["a"]);
            expect(mockGet).toHaveBeenCalledTimes(1);
        });
    });

    describe("getHttpStatus", () => {
        test("is undefined for non-errors and errors without a status", () => {
            expect(service.getHttpStatus("boom")).toBeUndefined();
            expect(service.getHttpStatus(new Error("boom"))).toBeUndefined();
        });
    });
});
