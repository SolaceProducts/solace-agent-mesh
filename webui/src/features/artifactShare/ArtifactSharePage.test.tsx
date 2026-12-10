// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useEffect } from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { ArtifactShare } from "@/types/artifactShare";

const useArtifactShare = vi.fn();
const useArtifactShareContent = vi.fn();
const navigate = vi.fn();
const useSessionDetail = vi.fn();
const useArtifactShareRevokedSSE = vi.fn();
const downloadArtifactShareContent = vi.fn();
const downloadBlob = vi.fn();

vi.mock("@/api/artifactShare", () => ({
    getHttpStatus: (e: { status?: number }) => e?.status,
    useArtifactShare: (id: string, o: unknown) => useArtifactShare(id, o),
    useArtifactShareContent: (id: string, rev: string, o: unknown) => useArtifactShareContent(id, rev, o),
    downloadArtifactShareContent: (id: string) => downloadArtifactShareContent(id),
}));
vi.mock("@/utils/download", () => ({ downloadBlob: (blob: Blob, name: string) => downloadBlob(blob, name) }));
vi.mock("@/api/sessions", () => ({ useSessionDetail: (id: string, o: unknown) => useSessionDetail(id, o) }));
vi.mock("./useArtifactShareRevokedSSE", () => ({ useArtifactShareRevokedSSE: (id: string, rev?: string) => useArtifactShareRevokedSSE(id, rev) }));
vi.mock("./ShareArtifactDialog", () => ({ ShareArtifactDialog: ({ open }: { open: boolean }) => (open ? <div>share dialog</div> : null) }));
function FakeRenderer({ content, setRenderError }: Readonly<{ content: string; setRenderError: (error: string | null) => void }>) {
    useEffect(() => {
        if (content.includes("broken")) setRenderError("Couldn't render this file.");
    }, [content, setRenderError]);
    return <div>rendered {content}</div>;
}
vi.mock("@/features/chat/preview/ContentRenderer", () => ({ ContentRenderer: (props: { content: string; setRenderError: (error: string | null) => void }) => <FakeRenderer {...props} /> }));
vi.mock("react-router-dom", async importOriginal => ({ ...(await importOriginal<typeof import("react-router-dom")>()), useNavigate: () => navigate }));

import { ArtifactSharePage, shareDetail } from "./ArtifactSharePage";

const share = (overrides: Partial<ArtifactShare> = {}): ArtifactShare => ({
    id: "abcdefghijklmnopqrstu",
    filename: "inventory-dashboard.html",
    title: "",
    mimeType: "text/html",
    version: null,
    followLatest: true,
    allowedDomains: [],
    generalAccess: "invited",
    revocationId: "rev-1",
    shareUrl: "http://x/#/artifactShare/abcdefghijklmnopqrstu",
    isOwner: false,
    owner: { name: "Alice", email: "alice@example.com" },
    revision: "2.7",
    createdAt: "2026-11-27T00:00:00.000Z",
    updatedAt: "2026-11-27T00:00:00.000Z",
    ...overrides,
});

const renderPage = () =>
    render(
        <MemoryRouter initialEntries={["/artifactShare/abcdefghijklmnopqrstu"]}>
            <Routes>
                <Route path="/artifactShare/:shareId" element={<ArtifactSharePage />} />
            </Routes>
        </MemoryRouter>
    );

beforeEach(() => {
    vi.clearAllMocks();
    useArtifactShareContent.mockReturnValue({ data: { content: btoa("<h1>live</h1>"), mimeType: "text/html" }, error: null, refetch: vi.fn() });
    useSessionDetail.mockReturnValue({ data: undefined });
});

describe("ArtifactSharePage", () => {
    test("shows a viewer the shared page, polling for new revisions, with no owner actions", () => {
        useArtifactShare.mockReturnValue({ data: share(), error: null, refetch: vi.fn() });

        renderPage();

        expect(screen.getByText(/rendered/)).toBeInTheDocument();
        expect(useArtifactShare).toHaveBeenCalledWith("abcdefghijklmnopqrstu", { poll: true });
        expect(useArtifactShareContent).toHaveBeenCalledWith("abcdefghijklmnopqrstu", "2.7", { enabled: true });
        expect(screen.getAllByText(/Shared by Alice · always the latest version/).length).toBeGreaterThan(0);
        expect(screen.queryByRole("button", { name: "Share" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Go to chat" })).not.toBeInTheDocument();
    });

    test("shows a viewer another user's markdown through the untrusted renderer with no images or forms", () => {
        const markdown = 'Quarterly notes\n\n<img src="https://evil.example/b.gif">\n\n<form action="https://evil.example/x"><input type="password"></form>';
        useArtifactShare.mockReturnValue({ data: share({ filename: "notes.md", mimeType: "text/markdown", isOwner: false }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa(markdown), mimeType: "text/markdown" }, error: null, refetch: vi.fn() });

        const { container } = renderPage();

        expect(screen.getByText(/Quarterly notes/)).toBeInTheDocument();
        expect(screen.queryByText(/rendered/)).not.toBeInTheDocument();
        expect(container.querySelector("img")).toBeNull();
        expect(container.querySelector("form")).toBeNull();
        expect(container.querySelector("input")).toBeNull();
    });

    test("keeps the owner's markdown on the existing renderer", () => {
        useArtifactShare.mockReturnValue({ data: share({ filename: "notes.md", mimeType: "text/markdown", isOwner: true, sessionId: "s1" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa("# Quarterly notes"), mimeType: "text/markdown" }, error: null, refetch: vi.fn() });

        renderPage();

        expect(screen.getByText("rendered # Quarterly notes")).toBeInTheDocument();
    });

    test("gives the owner the Share action", () => {
        useArtifactShare.mockReturnValue({ data: share({ isOwner: true, sessionId: "s1" }), error: null, refetch: vi.fn() });
        renderPage();

        fireEvent.click(screen.getByRole("button", { name: "Share" }));
        expect(screen.getByText("share dialog")).toBeInTheDocument();
    });

    test("takes the owner to the chat session that made the artifact", () => {
        useArtifactShare.mockReturnValue({ data: share({ isOwner: true, sessionId: "s1" }), error: null, refetch: vi.fn() });
        useSessionDetail.mockReturnValue({ data: { agentId: "OrchestratorAgent" } });
        renderPage();

        fireEvent.click(screen.getByRole("button", { name: "Go to chat" }));

        expect(useSessionDetail).toHaveBeenCalledWith("s1", { enabled: true });
        expect(navigate).toHaveBeenCalledWith("/chat/s1");
    });

    test("takes the owner to the Builder when a Builder session made the artifact", () => {
        useArtifactShare.mockReturnValue({ data: share({ isOwner: true, sessionId: "s1" }), error: null, refetch: vi.fn() });
        useSessionDetail.mockReturnValue({ data: { agentId: "Builder" } });
        renderPage();

        fireEvent.click(screen.getByRole("button", { name: "Go to chat" }));

        expect(navigate).toHaveBeenCalledWith("/builder/s1");
    });

    test("hides Go to chat until the session is known and when it has no chat to open", () => {
        useArtifactShare.mockReturnValue({ data: share({ isOwner: true, sessionId: "s1" }), error: null, refetch: vi.fn() });
        useSessionDetail.mockReturnValue({ data: undefined });
        const { unmount } = renderPage();
        expect(screen.queryByRole("button", { name: "Go to chat" })).not.toBeInTheDocument();
        unmount();

        useSessionDetail.mockReturnValue({ data: { agentId: "Builder", isEphemeralTest: true } });
        renderPage();
        expect(screen.queryByRole("button", { name: "Go to chat" })).not.toBeInTheDocument();
    });

    test("does not look up a session for a viewer", () => {
        useArtifactShare.mockReturnValue({ data: share(), error: null, refetch: vi.fn() });

        renderPage();

        expect(useSessionDetail).toHaveBeenCalledWith("", { enabled: false });
    });

    test("watches for revocation of this share by its id and its organization-wide revocation id", () => {
        useArtifactShare.mockReturnValue({ data: share({ revocationId: "rev-9" }), error: null, refetch: vi.fn() });

        renderPage();

        expect(useArtifactShareRevokedSSE).toHaveBeenCalledWith("abcdefghijklmnopqrstu", "rev-9");
    });

    test("switches to the unavailable screen at once when access is removed from an open page", () => {
        useArtifactShare.mockReturnValue({ data: share(), error: Object.assign(new Error("gone"), { status: 404 }), refetch: vi.fn() });

        renderPage();

        expect(screen.getByText("This artifact isn't available")).toBeInTheDocument();
        expect(screen.queryByText(/rendered/)).not.toBeInTheDocument();
    });

    test("keeps showing the open page through a transient failure while checking for new revisions", () => {
        useArtifactShare.mockReturnValue({ data: share(), error: Object.assign(new Error("boom"), { status: 500 }), refetch: vi.fn() });

        renderPage();

        expect(screen.getByText(/rendered/)).toBeInTheDocument();
    });

    test("tells a viewer the artifact isn't available when it was refused or removed, and offers a way home", () => {
        useArtifactShare.mockReturnValue({ data: undefined, error: Object.assign(new Error("nope"), { status: 404 }), refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: undefined, error: null, refetch: vi.fn() });

        renderPage();

        expect(screen.getByText("This artifact isn't available")).toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "Go Home" }));
        expect(navigate).toHaveBeenCalledWith("/");
    });

    test("offers a retry for other failures", () => {
        const refetch = vi.fn();
        useArtifactShare.mockReturnValue({ data: undefined, error: Object.assign(new Error("boom"), { status: 500 }), refetch });
        useArtifactShareContent.mockReturnValue({ data: undefined, error: null, refetch: vi.fn() });

        renderPage();
        fireEvent.click(screen.getByRole("button", { name: /try again/i }));

        expect(refetch).toHaveBeenCalled();
    });

    test("shows a file over the preview limit as a download without rendering it, fetching it only when asked", async () => {
        const body = new Blob(["big"]);
        downloadArtifactShareContent.mockResolvedValue(body);
        useArtifactShare.mockReturnValue({ data: share({ filename: "clip.mp4", mimeType: "video/mp4" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: "", mimeType: "video/mp4", size: 60 * 1024 * 1024, previewSkipped: true }, error: null, refetch: vi.fn() });

        renderPage();

        expect(screen.getByText("This file is too large to preview in the browser.")).toBeInTheDocument();
        expect(screen.queryByText(/rendered/)).not.toBeInTheDocument();
        expect(downloadArtifactShareContent).not.toHaveBeenCalled();
        fireEvent.click(screen.getAllByRole("button", { name: "Download" })[0]);
        await waitFor(() => expect(downloadBlob).toHaveBeenCalledWith(body, "clip.mp4"));
        expect(downloadArtifactShareContent).toHaveBeenCalledWith("abcdefghijklmnopqrstu");
    });

    test("says why a download of a file over the preview limit failed", async () => {
        downloadArtifactShareContent.mockRejectedValue(new Error("offline"));
        useArtifactShare.mockReturnValue({ data: share({ filename: "clip.mp4", mimeType: "video/mp4" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: "", mimeType: "video/mp4", size: 60 * 1024 * 1024, previewSkipped: true }, error: null, refetch: vi.fn() });

        renderPage();
        fireEvent.click(screen.getAllByRole("button", { name: "Download" })[0]);

        expect(await screen.findByText("Couldn't download the file: offline")).toBeInTheDocument();
    });

    test("applies the per-type preview limit to a body it did read", () => {
        useArtifactShare.mockReturnValue({ data: share(), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa("<h1>live</h1>"), mimeType: "text/html", size: 6 * 1024 * 1024, previewSkipped: false }, error: null, refetch: vi.fn() });

        renderPage();

        expect(screen.getByText(/Preview not supported for files this large/)).toBeInTheDocument();
        expect(screen.queryByText(/rendered/)).not.toBeInTheDocument();
        fireEvent.click(screen.getAllByRole("button", { name: "Download" })[0]);
        expect(downloadBlob).toHaveBeenCalledWith(expect.any(Blob), "inventory-dashboard.html");
        expect(downloadArtifactShareContent).not.toHaveBeenCalled();
    });

    test("recovers from a failed render when a new revision arrives", async () => {
        useArtifactShare.mockReturnValue({ data: share({ revision: "1" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa("broken"), mimeType: "text/html" }, error: null, refetch: vi.fn() });
        const view = renderPage();
        expect(await screen.findByText("Couldn't render this file.")).toBeInTheDocument();

        const rerender = () =>
            view.rerender(
                <MemoryRouter initialEntries={["/artifactShare/abcdefghijklmnopqrstu"]}>
                    <Routes>
                        <Route path="/artifactShare/:shareId" element={<ArtifactSharePage />} />
                    </Routes>
                </MemoryRouter>
            );
        useArtifactShare.mockReturnValue({ data: share({ revision: "2" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa("broken"), mimeType: "text/html" }, isPlaceholderData: true, error: null, refetch: vi.fn() });
        rerender();
        expect(await screen.findByText("Couldn't render this file.")).toBeInTheDocument();

        useArtifactShareContent.mockReturnValue({ data: { content: btoa("<h1>fixed</h1>"), mimeType: "text/html" }, isPlaceholderData: false, error: null, refetch: vi.fn() });
        rerender();

        expect(await screen.findByText("rendered <h1>fixed</h1>")).toBeInTheDocument();
        expect(screen.queryByText("Couldn't render this file.")).not.toBeInTheDocument();
    });

    test("downloads the new revision's bytes while the previous revision is still on screen", async () => {
        const body = new Blob(["new"]);
        downloadArtifactShareContent.mockResolvedValue(body);
        useArtifactShare.mockReturnValue({ data: share({ revision: "3" }), error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: { content: btoa("<h1>old</h1>"), mimeType: "text/html" }, isPlaceholderData: true, error: null, refetch: vi.fn() });

        renderPage();
        fireEvent.click(screen.getByRole("button", { name: "Download" }));

        await waitFor(() => expect(downloadBlob).toHaveBeenCalledWith(body, "inventory-dashboard.html"));
        expect(downloadArtifactShareContent).toHaveBeenCalledWith("abcdefghijklmnopqrstu");
    });

    test("does not fetch the content before the share has loaded", () => {
        useArtifactShare.mockReturnValue({ data: undefined, error: null, refetch: vi.fn() });
        useArtifactShareContent.mockReturnValue({ data: undefined, error: null, refetch: vi.fn() });

        renderPage();

        expect(useArtifactShareContent).toHaveBeenCalledWith("abcdefghijklmnopqrstu", undefined, { enabled: false });
    });

    test("describes a pinned link by its version", () => {
        expect(shareDetail(share({ followLatest: false, version: 3, isOwner: true }))).toMatch(/^Shared by you · version 3/);
    });
});
