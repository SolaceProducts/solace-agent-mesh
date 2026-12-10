// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, test, vi } from "vitest";

const { openArtifactPage } = vi.hoisted(() => ({ openArtifactPage: vi.fn() }));
vi.mock("@/features/artifactPage/artifactPageUrl", () => ({ openArtifactPage }));
vi.mock("./useFileAttachmentSource", () => ({
    useArtifactSource: () => ({ fileContent: null, isLoading: false, error: null, setError: vi.fn(), canPreview: false, rendererType: null, availableVersions: [], currentVersion: null, setCurrentVersion: vi.fn() }),
}));

import type { ArtifactWithSession } from "@/api/artifacts";

import { StandaloneArtifactPreview } from "./StandaloneArtifactPreview";

const chatArtifact: ArtifactWithSession = { filename: "inventory-dashboard.html", mimeType: "text/html", size: 10, lastModified: "2026-11-27T00:00:00Z", sessionId: "s1", sessionName: "Banff" };

beforeEach(() => {
    openArtifactPage.mockClear();
});

describe("StandaloneArtifactPreview full page action", () => {
    test("opens a chat artifact as a full page", () => {
        render(<StandaloneArtifactPreview artifact={chatArtifact} onClose={vi.fn()} onDownload={vi.fn()} onGoToChat={vi.fn()} />);

        fireEvent.click(screen.getByRole("button", { name: /full page/i }));

        expect(openArtifactPage).toHaveBeenCalledWith("s1", "inventory-dashboard.html");
    });

    test("offers no full page for a project artifact", () => {
        const projectArtifact = { ...chatArtifact, source: "project", projectId: "p1", projectName: "Docs" };
        render(<StandaloneArtifactPreview artifact={projectArtifact} onClose={vi.fn()} onDownload={vi.fn()} onGoToChat={vi.fn()} onGoToProject={vi.fn()} />);

        expect(screen.queryByRole("button", { name: /full page/i })).not.toBeInTheDocument();
    });
});
