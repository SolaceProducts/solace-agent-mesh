// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, test, vi } from "vitest";

import * as artifactShareService from "@/api/artifactShare/service";

import { copyDeferredToClipboard, copyToClipboard } from "@/utils/clipboard";

import type { ArtifactShare } from "@/types/artifactShare";

import { useArtifactShareLink } from "./useArtifactShareLink";

vi.mock("@/api/artifactShare/service", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/artifactShare/service")>()),
    listArtifactShares: vi.fn(),
    createArtifactShare: vi.fn(),
    updateArtifactShare: vi.fn(),
    listArtifactShareUsers: vi.fn(),
}));

vi.mock("@/utils/clipboard", () => ({
    copyToClipboard: vi.fn(),
    copyDeferredToClipboard: vi.fn(),
}));

const service = vi.mocked(artifactShareService);

const SESSION_ID = "sess-1";
const FILENAME = "report.html";

const share: ArtifactShare = {
    id: "abcdefghijklmnopqrstu",
    filename: FILENAME,
    title: "",
    mimeType: "text/html",
    version: null,
    followLatest: true,
    allowedDomains: [],
    generalAccess: "invited",
    revocationId: "rev-1",
    shareUrl: "https://sam.example/#/artifactShare/abcdefghijklmnopqrstu",
    isOwner: true,
    sessionId: SESSION_ID,
    owner: { name: "Alice", email: "alice@example.com" },
    revision: "0",
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
};

const emptyPage = { data: [], meta: { pagination: { pageNumber: 1, count: 0, pageSize: 25, nextPage: null, totalPages: 1 } } };

function setup() {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
    return renderHook(() => useArtifactShareLink({ sessionId: SESSION_ID, filename: FILENAME, isOpen: true }), { wrapper });
}

function setupWithFile(initialFilename: string) {
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
    return renderHook(({ filename }) => useArtifactShareLink({ sessionId: SESSION_ID, filename, isOpen: true }), { wrapper, initialProps: { filename: initialFilename } });
}

function deferred<T>() {
    let resolve: (value: T) => void = () => undefined;
    const promise = new Promise<T>(r => (resolve = r));
    return { promise, resolve };
}

describe("useArtifactShareLink", () => {
    beforeEach(() => {
        vi.clearAllMocks();
        service.listArtifactShares.mockResolvedValue(emptyPage);
        service.listArtifactShareUsers.mockResolvedValue(emptyPage);
        service.updateArtifactShare.mockResolvedValue(share);
        vi.mocked(copyToClipboard).mockResolvedValue(true);
        vi.mocked(copyDeferredToClipboard).mockImplementation(text => text.then(() => true));
    });

    test("Copy Link and adding a person while the first create is in flight make exactly one link", async () => {
        let resolveCreate: (value: ArtifactShare) => void = () => undefined;
        service.createArtifactShare.mockReturnValue(new Promise<ArtifactShare>(resolve => (resolveCreate = resolve)));
        const { result } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let copy: Promise<void> = Promise.resolve();
        let ensured: Promise<ArtifactShare | null> = Promise.resolve(null);
        act(() => {
            copy = result.current.copyLink("private");
            ensured = result.current.ensureLink();
        });
        await act(async () => {
            resolveCreate(share);
            await copy;
        });

        expect(await ensured).toEqual(share);
        expect(service.createArtifactShare).toHaveBeenCalledTimes(1);
    });

    test("changing general access while the first create is in flight does not create a second link", async () => {
        let resolveCreate: (value: ArtifactShare) => void = () => undefined;
        service.createArtifactShare.mockReturnValue(new Promise<ArtifactShare>(resolve => (resolveCreate = resolve)));
        const { result } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let ensured: Promise<ArtifactShare | null> = Promise.resolve(null);
        let changed: Promise<boolean> = Promise.resolve(false);
        act(() => {
            ensured = result.current.ensureLink();
            changed = result.current.changeGeneralAccess("organization");
        });
        await act(async () => {
            resolveCreate(share);
            await ensured;
            await changed;
        });

        expect(service.createArtifactShare).toHaveBeenCalledTimes(1);
        expect(service.createArtifactShare).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME });
        expect(service.updateArtifactShare).toHaveBeenCalledWith(share.id, { generalAccess: "organization" });
        expect(await changed).toBe(true);
    });

    test("a link that comes back with other general access is changed before reporting success", async () => {
        service.createArtifactShare.mockResolvedValue(share);
        service.updateArtifactShare.mockResolvedValue({ ...share, generalAccess: "organization" });
        const onNotify = vi.fn();
        const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
        const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
        const { result } = renderHook(() => useArtifactShareLink({ sessionId: SESSION_ID, filename: FILENAME, isOpen: true, onNotify }), { wrapper });
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let changed = false;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(true);
        expect(service.updateArtifactShare).toHaveBeenCalledWith(share.id, { generalAccess: "organization" });
        expect(onNotify).toHaveBeenCalledWith("Anyone in your organization with the link can view now", "success");
    });

    test("a failed change after the create reports a warning", async () => {
        service.createArtifactShare.mockResolvedValue(share);
        service.updateArtifactShare.mockRejectedValue(new Error("nope"));
        const onNotify = vi.fn();
        const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
        const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
        const { result } = renderHook(() => useArtifactShareLink({ sessionId: SESSION_ID, filename: FILENAME, isOpen: true, onNotify }), { wrapper });
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let changed = true;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(onNotify).toHaveBeenCalledWith("Couldn't change general access: nope", "warning");
    });

    test("a create that failed does not block the next attempt", async () => {
        service.createArtifactShare.mockRejectedValueOnce(new Error("boom")).mockResolvedValueOnce(share);
        const { result } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            expect(await result.current.ensureLink()).toBeNull();
        });
        await act(async () => {
            expect(await result.current.ensureLink()).toEqual(share);
        });

        expect(service.createArtifactShare).toHaveBeenCalledTimes(2);
    });

    test("the first create passes the requested general access", async () => {
        service.createArtifactShare.mockResolvedValue({ ...share, generalAccess: "organization" });
        const { result } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        await act(async () => {
            await result.current.changeGeneralAccess("organization");
        });

        expect(service.createArtifactShare).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME, generalAccess: "organization" });
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
    });

    test("a create for another file while one is in flight makes its own link, and the first finishing does not drop it", async () => {
        const first = deferred<ArtifactShare>();
        const second = deferred<ArtifactShare>();
        const otherShare = { ...share, id: "bcdefghijklmnopqrstuv", filename: "other.html" };
        service.createArtifactShare.mockReturnValueOnce(first.promise).mockReturnValueOnce(second.promise);
        const { result, rerender } = setupWithFile(FILENAME);
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let firstEnsured: Promise<ArtifactShare | null> = Promise.resolve(null);
        act(() => {
            firstEnsured = result.current.ensureLink();
        });
        rerender({ filename: "other.html" });
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));
        let secondEnsured: Promise<ArtifactShare | null> = Promise.resolve(null);
        act(() => {
            secondEnsured = result.current.ensureLink();
        });
        await waitFor(() => expect(service.createArtifactShare).toHaveBeenCalledTimes(2));
        await act(async () => {
            first.resolve(share);
            await firstEnsured;
        });
        let repeated: Promise<ArtifactShare | null> = Promise.resolve(null);
        act(() => {
            repeated = result.current.ensureLink();
        });
        await act(async () => {
            second.resolve(otherShare);
            await secondEnsured;
        });

        expect(await secondEnsured).toEqual(otherShare);
        expect(await repeated).toEqual(otherShare);
        expect(service.createArtifactShare).toHaveBeenCalledTimes(2);
        expect(service.createArtifactShare).toHaveBeenNthCalledWith(1, { sessionId: SESSION_ID, filename: FILENAME });
        expect(service.createArtifactShare).toHaveBeenNthCalledWith(2, { sessionId: SESSION_ID, filename: "other.html" });
    });

    test("ensureLink returns the file's existing link without creating one", async () => {
        service.listArtifactShares.mockResolvedValue({ ...emptyPage, data: [share] });
        const { result } = setup();
        await waitFor(() => expect(result.current.shareLink).toEqual(share));

        let ensured: ArtifactShare | null = null;
        await act(async () => {
            ensured = await result.current.ensureLink();
        });

        expect(ensured).toEqual(share);
        expect(service.createArtifactShare).not.toHaveBeenCalled();
    });

    test.each([
        ["still loading", () => service.listArtifactShares.mockReturnValue(new Promise(() => undefined))],
        ["failed to load", () => service.listArtifactShares.mockRejectedValue(Object.assign(new Error("forbidden"), { status: 403 }))],
    ])("does not create or change a link while the file's link is %s", async (_state, arrange) => {
        arrange();
        const { result } = setup();
        await waitFor(() => expect(_state === "failed to load" ? result.current.loadFailed : result.current.isLoading).toBe(true));

        let changed: boolean | undefined;
        await act(async () => {
            await result.current.copyLink("private");
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(changed).toBe(false);
        expect(service.createArtifactShare).not.toHaveBeenCalled();
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
        expect(copyToClipboard).not.toHaveBeenCalled();
    });

    test("choosing invite-only for a file with no link creates nothing", async () => {
        const { result } = setup();
        await waitFor(() => expect(result.current.isAccessKnown).toBe(true));

        let changed: boolean | undefined;
        await act(async () => {
            changed = await result.current.changeGeneralAccess("invited");
        });

        expect(changed).toBe(true);
        expect(service.createArtifactShare).not.toHaveBeenCalled();
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
    });

    test.each([
        ["still loading", () => service.listArtifactShareUsers.mockReturnValue(new Promise(() => undefined))],
        ["failed to load", () => service.listArtifactShareUsers.mockRejectedValue(Object.assign(new Error("forbidden"), { status: 403 }))],
    ])("does not change access or copy while the link's invitees are %s", async (state, arrange) => {
        service.listArtifactShares.mockResolvedValue({ ...emptyPage, data: [share] });
        arrange();
        const { result } = setup();
        await waitFor(() => expect(result.current.shareLink).toEqual(share));
        if (state === "failed to load") await waitFor(() => expect(result.current.loadFailed).toBe(true));

        let changed: boolean | undefined;
        await act(async () => {
            await result.current.copyLink("private");
            changed = await result.current.changeGeneralAccess("organization");
        });

        expect(result.current.isAccessKnown).toBe(false);
        expect(changed).toBe(false);
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
        expect(copyToClipboard).not.toHaveBeenCalled();
    });
});
