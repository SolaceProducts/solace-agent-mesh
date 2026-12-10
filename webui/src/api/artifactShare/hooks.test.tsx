// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { ArtifactShare, ArtifactShareContent } from "@/types/artifactShare";

import { useAddArtifactShareUsers, useArtifactShareContent, useArtifactShares, useArtifactSharesSharedWithMe, useArtifactShareUsers, useCreateArtifactShare, useRemoveArtifactShareUsers, useUpdateArtifactShare } from "./hooks";
import { artifactShareKeys } from "./keys";
import * as service from "./service";

vi.mock("./service", async importOriginal => ({
    ...(await importOriginal<typeof import("./service")>()),
    createArtifactShare: vi.fn(),
    listArtifactShares: vi.fn(),
    listArtifactSharesSharedWithMe: vi.fn(),
    listArtifactShareUsers: vi.fn(),
    addArtifactShareUsers: vi.fn(),
    removeArtifactShareUsers: vi.fn(),
    getArtifactShareContent: vi.fn(),
    updateArtifactShare: vi.fn(),
}));

const mocked = vi.mocked(service);

const SESSION_ID = "sess-1";
const FILENAME = "report.md";
const LIST_KEY = artifactShareKeys.list({ sessionId: SESSION_ID, filename: FILENAME });

const newShare: ArtifactShare = {
    id: "new-share",
    filename: FILENAME,
    title: "",
    mimeType: "text/markdown",
    version: null,
    followLatest: true,
    allowedDomains: [],
    generalAccess: "invited",
    revocationId: "rev-1",
    shareUrl: "https://sam.example/#/artifactShare/new-share",
    isOwner: true,
    sessionId: SESSION_ID,
    owner: { name: "Alice", email: "alice@example.com" },
    revision: "0",
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
};

const pagination = { pageNumber: 1, count: 0, pageSize: 25, nextPage: null, totalPages: 1 };

function setup() {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: 5 * 60 * 1000 } } });
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
    return { queryClient, wrapper };
}

function useAllQueries() {
    useArtifactShares({ sessionId: SESSION_ID, filename: FILENAME });
    useArtifactSharesSharedWithMe();
    useArtifactShareUsers("sh-1");
}

beforeEach(() => {
    vi.clearAllMocks();
});

describe("artifact share hooks", () => {
    test("creating a share puts it first in the list the dialog reads, keeping the cached pagination", async () => {
        mocked.createArtifactShare.mockResolvedValue(newShare);
        const { queryClient, wrapper } = setup();
        queryClient.setQueryData(LIST_KEY, { data: [], meta: { pagination } });
        const { result } = renderHook(() => useCreateArtifactShare(), { wrapper });

        await act(async () => {
            await result.current.mutateAsync({ sessionId: SESSION_ID, filename: FILENAME });
        });

        const cached = queryClient.getQueryData<{ data: ArtifactShare[]; meta: { pagination: { pageSize: number } } }>(LIST_KEY);
        expect(cached?.data[0]).toEqual(newShare);
        expect(cached?.meta.pagination.pageSize).toBe(25);
        expect(queryClient.getQueryData(artifactShareKeys.detail(newShare.id))).toEqual(newShare);
    });

    test("creating a share with nothing cached builds a one-item list", async () => {
        mocked.createArtifactShare.mockResolvedValue(newShare);
        const { queryClient, wrapper } = setup();
        const { result } = renderHook(() => useCreateArtifactShare(), { wrapper });

        await act(async () => {
            await result.current.mutateAsync({ sessionId: SESSION_ID, filename: FILENAME });
        });

        const cached = queryClient.getQueryData<{ data: ArtifactShare[] }>(LIST_KEY);
        expect(cached?.data).toEqual([newShare]);
    });

    test.each([
        ["adding people", () => useAddArtifactShareUsers(), () => mocked.addArtifactShareUsers.mockResolvedValue(undefined)],
        ["removing people", () => useRemoveArtifactShareUsers(), () => mocked.removeArtifactShareUsers.mockResolvedValue(undefined)],
    ])("%s refreshes the invitee list and the shared-with-me list", async (_name, useHook, arrange) => {
        arrange();
        const { queryClient, wrapper } = setup();
        const invalidate = vi.spyOn(queryClient, "invalidateQueries");
        const { result } = renderHook(useHook, { wrapper });

        await act(async () => {
            await result.current.mutateAsync({ shareId: "sh-1", emails: ["bob@example.com"] });
        });

        expect(invalidate).toHaveBeenCalledWith({ queryKey: artifactShareKeys.users("sh-1") });
        expect(invalidate).toHaveBeenCalledWith({ queryKey: artifactShareKeys.sharedWithMe() });
    });

    test("share lists and invitees refetch on remount instead of trusting the five-minute default", async () => {
        mocked.listArtifactShares.mockResolvedValue({ data: [], meta: { pagination } });
        mocked.listArtifactSharesSharedWithMe.mockResolvedValue([]);
        mocked.listArtifactShareUsers.mockResolvedValue({ data: [], meta: { pagination } });
        const { wrapper } = setup();

        const first = renderHook(useAllQueries, { wrapper });
        await waitFor(() => expect(mocked.listArtifactShareUsers).toHaveBeenCalledTimes(1));
        first.unmount();

        renderHook(useAllQueries, { wrapper });

        await waitFor(() => {
            expect(mocked.listArtifactShares).toHaveBeenCalledTimes(2);
            expect(mocked.listArtifactSharesSharedWithMe).toHaveBeenCalledTimes(2);
            expect(mocked.listArtifactShareUsers).toHaveBeenCalledTimes(2);
        });
    });
    test("a new revision refetches the content and keeps showing the old body until it arrives", async () => {
        let resolveSecond: (value: ArtifactShareContent) => void = () => {};
        mocked.getArtifactShareContent.mockResolvedValueOnce({ content: "first", mimeType: "text/plain", size: 5, previewSkipped: false }).mockImplementationOnce(() => new Promise(resolve => (resolveSecond = resolve)));
        const { wrapper } = setup();

        const { result, rerender } = renderHook(({ revision }) => useArtifactShareContent("sh-1", revision), { wrapper, initialProps: { revision: "1" } });
        await waitFor(() => expect(result.current.data?.content).toBe("first"));

        rerender({ revision: "2" });
        await waitFor(() => expect(mocked.getArtifactShareContent).toHaveBeenCalledTimes(2));
        expect(result.current.data?.content).toBe("first");

        await act(async () => resolveSecond({ content: "second", mimeType: "text/plain", size: 6, previewSkipped: false }));
        await waitFor(() => expect(result.current.data?.content).toBe("second"));
    });

    test("another share never shows the previous share's body while its own loads", async () => {
        mocked.getArtifactShareContent.mockResolvedValueOnce({ content: "body-of-A", mimeType: "text/markdown", size: 9, previewSkipped: false }).mockImplementationOnce(() => new Promise(() => {}));
        const { wrapper } = setup();

        const { result, rerender } = renderHook(({ shareId }) => useArtifactShareContent(shareId, "0"), { wrapper, initialProps: { shareId: "share-A" } });
        await waitFor(() => expect(result.current.data?.content).toBe("body-of-A"));

        rerender({ shareId: "share-B" });
        await waitFor(() => expect(mocked.getArtifactShareContent).toHaveBeenCalledWith("share-B"));
        expect(result.current.data).toBeUndefined();
        expect(result.current.isPlaceholderData).toBe(false);
    });

    test("a failed access change refetches the share and the lists, in case the server applied it", async () => {
        mocked.updateArtifactShare.mockRejectedValue(new Error("connection reset"));
        const { queryClient, wrapper } = setup();
        const invalidate = vi.spyOn(queryClient, "invalidateQueries");
        const { result } = renderHook(() => useUpdateArtifactShare(), { wrapper });

        await act(async () => {
            await result.current.mutateAsync({ shareId: "sh-1", patch: { generalAccess: "organization" } }).catch(() => undefined);
        });

        expect(invalidate).toHaveBeenCalledWith({ queryKey: artifactShareKeys.detail("sh-1") });
        expect(invalidate).toHaveBeenCalledWith({ queryKey: artifactShareKeys.lists() });
    });

    test("a failed create refetches the file's link list, in case the server made the link", async () => {
        mocked.createArtifactShare.mockRejectedValue(new Error("connection reset"));
        const { queryClient, wrapper } = setup();
        const invalidate = vi.spyOn(queryClient, "invalidateQueries");
        const { result } = renderHook(() => useCreateArtifactShare(), { wrapper });

        await act(async () => {
            await result.current.mutateAsync({ sessionId: SESSION_ID, filename: FILENAME }).catch(() => undefined);
        });

        expect(invalidate).toHaveBeenCalledWith({ queryKey: LIST_KEY });
    });
});
