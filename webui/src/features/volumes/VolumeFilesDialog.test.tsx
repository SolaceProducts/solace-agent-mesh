// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { act, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Volume } from "@/api/volumes";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { VolumeFilesDialog } from "./VolumeFilesDialog";

const { mockGet, mockDownloadBlob } = vi.hoisted(() => ({ mockGet: vi.fn(), mockDownloadBlob: vi.fn() }));

vi.mock("@/api/client", () => ({
    api: { webui: { get: (...args: unknown[]) => mockGet(...args) } },
    apiErrorFromResponse: async (response: Response) => Object.assign(new Error(((await response.json()) as { message: string }).message), { status: response.status }),
}));

vi.mock("@/utils/download", () => ({ downloadBlob: (...args: unknown[]) => mockDownloadBlob(...args) }));

const VOLUME_ID = "vol-notes";
const filesUrl = (volumeId: string, pageNumber = 1) => `/api/v1/volumes/${volumeId}/files?pageNumber=${pageNumber}&pageSize=100`;
const FILES_URL = filesUrl(VOLUME_ID);
const downloadUrl = (path: string) => `/api/v1/volumes/${VOLUME_ID}/files/download?path=${encodeURIComponent(path)}`;

const volume: Volume = {
    id: VOLUME_ID,
    name: "research-notes",
    description: "",
    userId: "user-1",
    createdBy: "user-1",
    updatedBy: "user-1",
    creatorType: "human",
    creatorName: "user-1",
    createdAt: "2026-11-20T10:00:00.000Z",
    updatedAt: "2026-11-20T10:00:00.000Z",
    lastAccess: "2026-11-21T10:00:00.000Z",
    sizeBytes: 3072,
    writeLock: null,
    kind: "managed",
    browsable: true,
};

const page = <T,>(data: T[], pageNumber = 1, totalPages = 1) => ({ data, meta: { pagination: { pageNumber, pageSize: 100, totalPages, count: data.length, nextPage: pageNumber < totalPages ? pageNumber + 1 : null } } });

const httpError = (status: number) => Object.assign(new Error("request failed"), { status });

const savedFiles = [
    { path: "reports/q1 summary.pdf", sizeBytes: 2048, updatedAt: "2026-11-21T10:00:00.000Z" },
    { path: "notes.txt", sizeBytes: 1024, updatedAt: null },
];

function serve({ files = page(savedFiles) as unknown, filesError, download }: { files?: unknown; filesError?: Error; download?: Response } = {}) {
    mockGet.mockImplementation((url: string) => {
        if (url === FILES_URL) return filesError ? Promise.reject(filesError) : Promise.resolve(files);
        if (url.startsWith(`/api/v1/volumes/${VOLUME_ID}/files/download`)) return Promise.resolve(download ?? new Response("file body"));
        return Promise.reject(new Error(`unexpected ${url}`));
    });
}

beforeEach(() => serve());

afterEach(() => vi.clearAllMocks());

const render = (onOpenChange = vi.fn()) => renderWithProviders(<VolumeFilesDialog volume={volume} onOpenChange={onOpenChange} />);

function SwitchingDialog({ next }: { next: Volume }) {
    const [shown, setShown] = useState<Volume | null>(volume);
    return (
        <>
            <button type="button" onClick={() => setShown(next)}>
                Show next volume
            </button>
            <VolumeFilesDialog volume={shown} onOpenChange={open => !open && setShown(null)} />
        </>
    );
}

function ClosableDialog() {
    const [open, setOpen] = useState<Volume | null>(volume);
    return <VolumeFilesDialog volume={open} onOpenChange={next => setOpen(next ? volume : null)} />;
}

describe("VolumeFilesDialog", () => {
    it("closes with the Close button", async () => {
        const user = userEvent.setup();
        const onOpenChange = vi.fn();
        render(onOpenChange);

        await user.click(await screen.findByRole("button", { name: "Close" }));

        expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    it("still saves a download that finishes after the dialog is closed", async () => {
        const user = userEvent.setup();
        let finish: (response: Response) => void = () => {};
        mockGet.mockImplementation((url: string) => {
            if (url === FILES_URL) return Promise.resolve(page(savedFiles));
            return new Promise<Response>(resolve => {
                finish = resolve;
            });
        });
        renderWithProviders(<ClosableDialog />);

        await user.click(await screen.findByRole("button", { name: "Download notes.txt" }));
        await user.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        await act(async () => finish(new Response("file body")));

        await waitFor(() => expect(mockDownloadBlob).toHaveBeenCalledTimes(1));
        expect(mockDownloadBlob.mock.calls[0][1]).toBe("notes.txt");
    });

    it("shows the top-level folders and files of the last save", async () => {
        render();

        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByText("Files in research-notes")).toBeInTheDocument();
        expect(await within(dialog).findByRole("button", { name: "Open folder reports" })).toBeInTheDocument();
        expect(within(dialog).getByText("notes.txt")).toBeInTheDocument();
        const folderRow = within(dialog).getByRole("button", { name: "Open folder reports" }).closest("tr") as HTMLElement;
        expect(within(folderRow).getByText("1 file")).toBeInTheDocument();
        expect(within(folderRow).getByText("-")).toBeInTheDocument();
        expect(within(dialog).queryByText("q1 summary.pdf")).not.toBeInTheDocument();
    });

    it("opens a folder and goes back to the top of the volume", async () => {
        const user = userEvent.setup();
        render();

        await user.click(await screen.findByRole("button", { name: "Open folder reports" }));

        expect(screen.getByText("q1 summary.pdf")).toBeInTheDocument();
        expect(screen.queryByText("notes.txt")).not.toBeInTheDocument();

        await user.click(within(screen.getByRole("navigation", { name: "Folder path" })).getByRole("button", { name: "research-notes" }));

        expect(screen.getByText("notes.txt")).toBeInTheDocument();
    });

    it("downloads a file in a folder under its own name", async () => {
        const user = userEvent.setup();
        render();

        await user.click(await screen.findByRole("button", { name: "Open folder reports" }));
        await user.click(screen.getByRole("button", { name: "Download q1 summary.pdf" }));

        await waitFor(() => expect(mockDownloadBlob).toHaveBeenCalledTimes(1));
        expect(mockGet).toHaveBeenCalledWith(downloadUrl("reports/q1 summary.pdf"), { fullResponse: true });
        const [blob, name] = mockDownloadBlob.mock.calls[0];
        expect(name).toBe("q1 summary.pdf");
        expect(await (blob as Blob).text()).toBe("file body");
    });

    it("explains a download refused for size and keeps the list", async () => {
        const user = userEvent.setup();
        serve({ download: Response.json({ message: "The saved file exceeds the configured volume size limit." }, { status: 413 }) });
        render();

        await user.click(await screen.findByRole("button", { name: "Download notes.txt" }));

        expect(await screen.findByText("This file is larger than the download limit for volumes.")).toBeInTheDocument();
        expect(screen.getByText("notes.txt")).toBeInTheDocument();
        expect(mockDownloadBlob).not.toHaveBeenCalled();
    });

    it("lists every page of a large volume and shows a file repeated across pages once", async () => {
        const file = (path: string) => ({ path, sizeBytes: 10, updatedAt: null });
        mockGet.mockImplementation((url: string) => {
            if (url === filesUrl(VOLUME_ID, 1)) return Promise.resolve(page([file("a.txt"), file("notes.txt")], 1, 2));
            if (url === filesUrl(VOLUME_ID, 2)) return Promise.resolve(page([file("notes.txt"), file("z.txt")], 2, 2));
            return Promise.reject(new Error(`unexpected ${url}`));
        });
        render();

        expect(await screen.findByText("z.txt")).toBeInTheDocument();
        expect(screen.getByText("a.txt")).toBeInTheDocument();
        expect(screen.getAllByText("notes.txt")).toHaveLength(1);
        expect(mockGet).toHaveBeenCalledWith(filesUrl(VOLUME_ID, 2), { signal: expect.any(AbortSignal) });
    });

    it("shows another volume's own files from its top folder after browsing a folder of the first", async () => {
        const user = userEvent.setup();
        const other: Volume = { ...volume, id: "vol-cache", name: "build-cache" };
        let serveOther: () => void = () => {};
        mockGet.mockImplementation((url: string) => {
            if (url === FILES_URL) return Promise.resolve(page(savedFiles));
            if (url === filesUrl(other.id)) {
                return new Promise(resolve => {
                    serveOther = () => resolve(page([{ path: "cache.bin", sizeBytes: 10, updatedAt: null }]));
                });
            }
            return Promise.reject(new Error(`unexpected ${url}`));
        });
        renderWithProviders(<SwitchingDialog next={other} />);

        await user.click(await screen.findByRole("button", { name: "Open folder reports" }));
        expect(screen.getByText("q1 summary.pdf")).toBeInTheDocument();
        await user.click(screen.getByRole("button", { name: "Close" }));
        await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
        await user.click(screen.getByRole("button", { name: "Show next volume" }));

        expect(await screen.findByText("Files in build-cache")).toBeInTheDocument();
        expect(screen.queryByText("notes.txt")).not.toBeInTheDocument();
        await act(async () => serveOther());
        expect(await screen.findByText("cache.bin")).toBeInTheDocument();
        expect(screen.queryByText("q1 summary.pdf")).not.toBeInTheDocument();
        expect(screen.queryByText("This folder is empty")).not.toBeInTheDocument();
    });

    it("disables the other downloads while one is in flight", async () => {
        const user = userEvent.setup();
        mockGet.mockImplementation((url: string) => {
            if (url === FILES_URL) return Promise.resolve(page([...savedFiles, { path: "todo.txt", sizeBytes: 10, updatedAt: null }]));
            return new Promise<Response>(() => {});
        });
        render();

        await user.click(await screen.findByRole("button", { name: "Download notes.txt" }));

        await waitFor(() => expect(screen.getByRole("button", { name: "Download todo.txt" })).toBeDisabled());
    });

    it("explains a download cut off mid-stream", async () => {
        const user = userEvent.setup();
        const interrupted = new Response("partial");
        vi.spyOn(interrupted, "blob").mockRejectedValue(new TypeError("Failed to fetch"));
        serve({ download: interrupted });
        render();

        await user.click(await screen.findByRole("button", { name: "Download notes.txt" }));

        expect(await screen.findByText("The download was interrupted. Try again.")).toBeInTheDocument();
        expect(mockDownloadBlob).not.toHaveBeenCalled();
    });

    it("says when the volume has no saved files", async () => {
        serve({ files: page([]) });
        render();

        expect(await screen.findByText("No saved files yet")).toBeInTheDocument();
    });

    it("explains a volume whose files cannot be browsed", async () => {
        serve({ filesError: httpError(409) });
        render();

        expect(await screen.findByText(/needs a volume stored in the object store/)).toBeInTheDocument();
        expect(mockGet).toHaveBeenCalledTimes(1);
    });
});
