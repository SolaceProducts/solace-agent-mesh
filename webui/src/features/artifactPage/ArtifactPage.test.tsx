// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState, useSyncExternalStore } from "react";
import { act, fireEvent, screen } from "@testing-library/react";
import { Link, Route, Routes } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { ArtifactInfo } from "@/types";

import type { ArtifactPageHeaderProps } from "./ArtifactPageHeader";

const { sessionArtifacts, withWorking, sessionDetail, artifactSource, navigate, downloadFile, sharingEnabled } = vi.hoisted(() => ({
    sessionArtifacts: vi.fn(),
    withWorking: vi.fn((_sessionId: string, live: unknown) => live),
    sessionDetail: vi.fn(),
    artifactSource: vi.fn(),
    navigate: vi.fn(),
    downloadFile: vi.fn(async () => true),
    sharingEnabled: vi.fn(() => false),
}));

vi.mock("@/hooks", async importActual => ({ ...(await importActual<typeof import("@/hooks")>()), useIsArtifactSharingEnabled: () => sharingEnabled() }));
vi.mock("@/features/artifactShare/ShareArtifactDialog", () => ({
    ShareArtifactDialog: (props: { open: boolean; sessionId: string; filename: string }) => (props.open ? <div data-props={JSON.stringify(Object.keys(props).sort())}>share dialog for {props.filename}</div> : null),
}));

vi.mock("@/api/artifacts", () => ({
    useSessionArtifacts: (id: string) => sessionArtifacts(id),
    useSessionArtifactsWithWorking: (id: string, live: unknown) => withWorking(id, live),
}));
vi.mock("@/api/sessions", () => ({ useSessionDetail: (id: string) => sessionDetail(id) }));
vi.mock("@/features/chat/file/useFileAttachmentSource", () => ({ useArtifactSource: (a: unknown) => artifactSource(a) }));
vi.mock("@/features/chat/file/FilePreviewBody", () => ({
    FilePreviewBody: ({ filename, onDownload, downloadDisabled }: { filename: string; onDownload: () => void; downloadDisabled: boolean }) => (
        <div>
            preview of {filename}
            <button type="button" disabled={downloadDisabled} onClick={onDownload}>
                Download File
            </button>
        </div>
    ),
}));
vi.mock("./ArtifactPageHeader", () => ({
    ArtifactPageHeader: ({ title, detail, versions, currentVersion, onVersionChange, onHome, onDownload, downloadDisabled, onGoToChat, onShare }: ArtifactPageHeaderProps) => (
        <header>
            <button type="button" onClick={onHome}>
                Home
            </button>
            <h1>{title}</h1>
            <p>{detail}</p>
            <p>Showing version {currentVersion}</p>
            {versions.map(version => (
                <button type="button" key={version} onClick={() => onVersionChange(version)}>
                    Pick version {version}
                </button>
            ))}
            <button type="button" disabled={downloadDisabled} onClick={onDownload}>
                Download
            </button>
            {onGoToChat && (
                <button type="button" onClick={onGoToChat}>
                    Go to chat
                </button>
            )}
            {onShare && (
                <button type="button" onClick={onShare}>
                    Share
                </button>
            )}
        </header>
    ),
}));
vi.mock("@/utils/download", () => ({ downloadFile }));
vi.mock("react-router-dom", async importOriginal => ({ ...(await importOriginal<typeof import("react-router-dom")>()), useNavigate: () => navigate }));

import { ArtifactPage } from "./ArtifactPage";

const dashboard: ArtifactInfo = { filename: "inventory-dashboard.html", mimeType: "text/html", size: 10, lastModified: "2026-11-27T00:00:00Z" };

const source = (overrides = {}) => ({
    fileContent: null,
    isLoading: false,
    error: null,
    setError: vi.fn(),
    canPreview: true,
    rendererType: "html",
    availableVersions: [1, 0],
    currentVersion: 1,
    setCurrentVersion: vi.fn(),
    ...overrides,
});

function useVersionedSource(availableVersions: number[]) {
    const [currentVersion, setCurrentVersion] = useState<number | null>(availableVersions.at(-1) ?? null);
    return source({ availableVersions, currentVersion, setCurrentVersion });
}

const versionFeed = { versions: [] as number[], listeners: new Set<() => void>() };

function publishVersions(versions: number[]) {
    versionFeed.versions = versions;
    versionFeed.listeners.forEach(listener => listener());
}

function subscribeToVersions(listener: () => void) {
    versionFeed.listeners.add(listener);
    return () => versionFeed.listeners.delete(listener);
}

function useFedVersionsSource() {
    const versions = useSyncExternalStore(subscribeToVersions, () => versionFeed.versions);
    return useVersionedSource(versions);
}

const renderAt = (path: string) =>
    renderWithProviders(
        <>
            <Routes>
                <Route path="/artifact/:sessionId/:filename" element={<ArtifactPage />} />
            </Routes>
            <Link to="/artifact/s1/stock-levels.json">Open stock levels</Link>
        </>,
        { initialPath: path }
    );

beforeEach(() => {
    vi.clearAllMocks();
    withWorking.mockImplementation((_sessionId: string, live: unknown) => live);
    sessionArtifacts.mockReturnValue({ isLoading: false, isError: false, data: [dashboard], refetch: vi.fn() });
    sessionDetail.mockReturnValue({ data: { id: "s1", agentId: "OrchestratorAgent" } });
    artifactSource.mockReturnValue(source());
    downloadFile.mockImplementation(async () => true);
});

describe("ArtifactPage", () => {
    test("renders the session's artifact edge to edge with its header", () => {
        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(sessionArtifacts).toHaveBeenCalledWith("s1");
        expect(screen.getByText("preview of inventory-dashboard.html")).toBeInTheDocument();
        expect(screen.getByRole("heading", { name: "inventory-dashboard.html" })).toBeInTheDocument();
        expect(document.title).toBe("inventory-dashboard.html");
    });

    test("shows a loading state while the session's artifacts load", () => {
        sessionArtifacts.mockReturnValue({ isLoading: true, isError: false, data: undefined, refetch: vi.fn() });

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.getByText("Loading")).toBeInTheDocument();
        expect(screen.queryByText("This artifact isn't available")).not.toBeInTheDocument();
    });

    test("keeps loading while a cached list without the file refetches", () => {
        sessionArtifacts.mockReturnValue({ isLoading: false, isFetching: true, isFetchedAfterMount: false, isError: false, data: [dashboard], refetch: vi.fn() });

        renderAt("/artifact/s1/new-report.html");

        expect(screen.getByText("Loading")).toBeInTheDocument();
        expect(screen.queryByText("This artifact isn't available")).not.toBeInTheDocument();
    });

    test("keeps the unavailable page through a background refresh once the list has loaded", () => {
        sessionArtifacts.mockReturnValue({ isLoading: false, isFetching: true, isFetchedAfterMount: true, isError: false, data: [dashboard], refetch: vi.fn() });

        renderAt("/artifact/s1/new-report.html");

        expect(screen.getByText("This artifact isn't available")).toBeInTheDocument();
        expect(screen.queryByText("Loading")).not.toBeInTheDocument();
    });

    test("keeps the page while a refresh runs for a file it already has", () => {
        sessionArtifacts.mockReturnValue({ isLoading: false, isFetching: true, isFetchedAfterMount: false, isError: false, data: [dashboard], refetch: vi.fn() });

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.getByRole("heading", { name: "inventory-dashboard.html" })).toBeInTheDocument();
        expect(screen.queryByText("Loading")).not.toBeInTheDocument();
    });

    test("offers a retry when a refresh fails and the cached list lacks the file", () => {
        const refetch = vi.fn();
        sessionArtifacts.mockReturnValue({ isLoading: false, isFetching: false, isFetchedAfterMount: true, isError: true, data: [dashboard], refetch });

        renderAt("/artifact/s1/new-report.html");

        expect(screen.getByText("Couldn't load this artifact")).toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "Retry" }));
        expect(refetch).toHaveBeenCalled();
    });

    test("shows loading while a retry refetches a cached list that lacks the file", () => {
        sessionArtifacts.mockReturnValue({ isLoading: false, isFetching: true, isFetchedAfterMount: true, isError: true, data: [dashboard], refetch: vi.fn() });

        renderAt("/artifact/s1/new-report.html");

        expect(screen.getByText("Loading")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Retry" })).not.toBeInTheDocument();
    });

    test("offers a retry, not a not-found message, when the artifacts fail to load", () => {
        const refetch = vi.fn();
        sessionArtifacts.mockReturnValue({ isLoading: false, isError: true, data: undefined, refetch });

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.getByText("Couldn't load this artifact")).toBeInTheDocument();
        expect(screen.queryByText("This artifact isn't available")).not.toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "Retry" }));
        expect(refetch).toHaveBeenCalled();
    });

    test("keeps showing the artifact when a later refresh fails", () => {
        sessionArtifacts.mockReturnValue({ isLoading: false, isError: true, data: [dashboard], refetch: vi.fn() });

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.getByText("preview of inventory-dashboard.html")).toBeInTheDocument();
        expect(screen.queryByText("Couldn't load this artifact")).not.toBeInTheDocument();
    });

    test("shows the shared unavailable page for a file the session does not have", () => {
        renderAt("/artifact/s1/missing.html");

        expect(screen.getByRole("heading", { name: "This artifact isn't available" })).toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: "Go Home" }));
        expect(navigate).toHaveBeenCalledWith("/");
    });

    test("finds a working file the visible list leaves out", () => {
        const notes: ArtifactInfo = { ...dashboard, filename: "notes.md", tags: ["__working"] };
        withWorking.mockImplementation(() => [dashboard, notes]);

        renderAt("/artifact/s1/notes.md");

        expect(screen.getByText("preview of notes.md")).toBeInTheDocument();
    });

    test("follows the newest version until the viewer picks an older one, then follows it again from the newest", () => {
        artifactSource.mockImplementation(() => useVersionedSource([2, 1, 0]));

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.getByText(/^Latest version · updated/)).toBeInTheDocument();
        expect(screen.getByText("Showing version 2")).toBeInTheDocument();

        fireEvent.click(screen.getByRole("button", { name: "Pick version 1" }));
        expect(screen.getByText("Version 1")).toBeInTheDocument();
        expect(screen.getByText("Showing version 1")).toBeInTheDocument();

        fireEvent.click(screen.getByRole("button", { name: "Pick version 2" }));
        expect(screen.getByText(/^Latest version · updated/)).toBeInTheDocument();
        expect(screen.getByText("Showing version 2")).toBeInTheDocument();
    });

    test("moves to a new version that arrives while the newest is on screen", () => {
        publishVersions([2, 1, 0]);
        artifactSource.mockImplementation(() => useFedVersionsSource());

        renderAt("/artifact/s1/inventory-dashboard.html");
        expect(screen.getByText("Showing version 2")).toBeInTheDocument();

        act(() => publishVersions([3, 2, 1, 0]));

        expect(screen.getByText("Showing version 3")).toBeInTheDocument();
        expect(screen.getByText(/^Latest version · updated/)).toBeInTheDocument();
    });

    test("stays on a picked older version when a new one arrives", () => {
        publishVersions([2, 1, 0]);
        artifactSource.mockImplementation(() => useFedVersionsSource());

        renderAt("/artifact/s1/inventory-dashboard.html");
        fireEvent.click(screen.getByRole("button", { name: "Pick version 1" }));

        act(() => publishVersions([3, 2, 1, 0]));

        expect(screen.getByText("Showing version 1")).toBeInTheDocument();
        expect(screen.getByText("Version 1")).toBeInTheDocument();
    });

    test("starts another file at its newest version even after an older one was picked here", () => {
        const stockLevels: ArtifactInfo = { ...dashboard, filename: "stock-levels.json", mimeType: "application/json" };
        sessionArtifacts.mockReturnValue({ isLoading: false, isError: false, data: [dashboard, stockLevels], refetch: vi.fn() });
        artifactSource.mockImplementation(() => useVersionedSource([2, 1, 0]));

        renderAt("/artifact/s1/inventory-dashboard.html");
        fireEvent.click(screen.getByRole("button", { name: "Pick version 1" }));
        expect(screen.getByText("Version 1")).toBeInTheDocument();

        fireEvent.click(screen.getByRole("link", { name: "Open stock levels" }));

        expect(screen.getByRole("heading", { name: "stock-levels.json" })).toBeInTheDocument();
        expect(screen.getByText(/^Latest version · updated/)).toBeInTheDocument();
        expect(screen.getByText("Showing version 2")).toBeInTheDocument();
    });

    test("downloads the loaded content and disables Download while it runs", async () => {
        const fileContent = { name: "inventory-dashboard.html", content: "PGgxPg==" };
        artifactSource.mockReturnValue(source({ fileContent }));
        let finish: (ok: boolean) => void = () => {};
        downloadFile.mockImplementationOnce(() => new Promise<boolean>(resolve => (finish = resolve)));

        renderAt("/artifact/s1/inventory-dashboard.html");
        fireEvent.click(screen.getByRole("button", { name: "Download" }));

        expect(downloadFile).toHaveBeenCalledWith(fileContent, "s1");
        expect(screen.getByRole("button", { name: "Download" })).toBeDisabled();
        expect(screen.getByRole("button", { name: "Download File" })).toBeDisabled();

        await act(async () => finish(true));
        expect(screen.getByRole("button", { name: "Download" })).toBeEnabled();
    });

    test("downloads a file it cannot preview by its address", async () => {
        artifactSource.mockReturnValue(source({ canPreview: false, fileContent: null, availableVersions: [], currentVersion: null }));

        renderAt("/artifact/s1/inventory-dashboard.html");
        await act(async () => fireEvent.click(screen.getByRole("button", { name: "Download File" })));

        expect(downloadFile).toHaveBeenCalledWith({ name: "inventory-dashboard.html", mimeType: "text/html", uri: "artifact://s1/inventory-dashboard.html" }, "s1");
    });

    test("downloads an empty file by its address at the version on screen", async () => {
        artifactSource.mockReturnValue(source({ fileContent: { name: "inventory-dashboard.html", content: "" }, currentVersion: 1 }));

        renderAt("/artifact/s1/inventory-dashboard.html");
        await act(async () => fireEvent.click(screen.getByRole("button", { name: "Download" })));

        expect(downloadFile).toHaveBeenCalledWith({ name: "inventory-dashboard.html", mimeType: "text/html", uri: "artifact://s1/inventory-dashboard.html?version=1" }, "s1");
    });

    test("encodes a file name with spaces and a hash in its address", async () => {
        const report: ArtifactInfo = { ...dashboard, filename: "q3 report #2.html" };
        sessionArtifacts.mockReturnValue({ isLoading: false, isError: false, data: [report], refetch: vi.fn() });
        artifactSource.mockReturnValue(source({ fileContent: { name: report.filename, content: "" }, currentVersion: 1 }));

        renderAt(`/artifact/s1/${encodeURIComponent(report.filename)}`);
        await act(async () => fireEvent.click(screen.getByRole("button", { name: "Download" })));

        expect(downloadFile).toHaveBeenCalledWith({ name: "q3 report #2.html", mimeType: "text/html", uri: "artifact://s1/q3%20report%20%232.html?version=1" }, "s1");
    });

    test("says so when a download fails", async () => {
        downloadFile.mockImplementation(async () => false);

        renderAt("/artifact/s1/inventory-dashboard.html");
        await act(async () => fireEvent.click(screen.getByRole("button", { name: "Download" })));

        expect(screen.getByText("Couldn't download inventory-dashboard.html")).toBeInTheDocument();
    });

    test("offers Share only when artifact sharing is on", () => {
        renderAt("/artifact/s1/inventory-dashboard.html");
        expect(screen.queryByRole("button", { name: "Share" })).not.toBeInTheDocument();
    });

    test("opens the share dialog without pinning a version", () => {
        sharingEnabled.mockReturnValue(true);
        renderAt("/artifact/s1/inventory-dashboard.html");

        fireEvent.click(screen.getByRole("button", { name: "Share" }));

        const dialog = screen.getByText("share dialog for inventory-dashboard.html");
        expect(JSON.parse(dialog.getAttribute("data-props") ?? "[]")).not.toContain("version");
        sharingEnabled.mockReturnValue(false);
    });

    test("goes home from the header", () => {
        renderAt("/artifact/s1/inventory-dashboard.html");

        fireEvent.click(screen.getByRole("button", { name: "Home" }));

        expect(navigate).toHaveBeenCalledWith("/");
    });

    test("goes back to the chat that holds the artifact", () => {
        renderAt("/artifact/s1/inventory-dashboard.html");

        fireEvent.click(screen.getByRole("button", { name: "Go to chat" }));

        expect(sessionDetail).toHaveBeenCalledWith("s1");
        expect(navigate).toHaveBeenCalledWith("/chat/s1");
    });

    test("goes back to the Builder for a Builder session", () => {
        sessionDetail.mockReturnValue({ data: { id: "s1", agentId: "Builder" } });

        renderAt("/artifact/s1/inventory-dashboard.html");
        fireEvent.click(screen.getByRole("button", { name: "Go to chat" }));

        expect(navigate).toHaveBeenCalledWith("/builder/s1");
    });

    test("offers no chat link until the session is known", () => {
        sessionDetail.mockReturnValue({ data: undefined });

        renderAt("/artifact/s1/inventory-dashboard.html");

        expect(screen.queryByRole("button", { name: "Go to chat" })).not.toBeInTheDocument();
    });
});
