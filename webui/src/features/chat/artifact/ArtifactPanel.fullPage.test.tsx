// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";
import type { ArtifactInfo } from "@/types";

const { openArtifactPage } = vi.hoisted(() => ({ openArtifactPage: vi.fn() }));

vi.mock("@/features/artifactPage/artifactPageUrl", () => ({ openArtifactPage }));
vi.mock("./ArtifactPreviewContent", () => ({ ArtifactPreviewContent: () => <div>preview body</div> }));

import { ArtifactPanel } from "./ArtifactPanel";

const report: ArtifactInfo = { filename: "report.html", mimeType: "text/html", size: 10, lastModified: "2026-12-01T00:00:00Z" };

const renderPanel = (previewArtifact: ArtifactInfo, sessionId = "s1", readOnly = false) => renderWithProviders(<ArtifactPanel readOnly={readOnly} />, { chatContextValues: { previewArtifact, sessionId } });

const fullPageButton = () => screen.queryByRole("button", { name: /open full page/i });

beforeEach(() => {
    openArtifactPage.mockClear();
});

describe("ArtifactPanel full page action", () => {
    it("opens the previewed artifact as a full page", () => {
        renderPanel(report);

        fireEvent.click(fullPageButton()!);

        expect(openArtifactPage).toHaveBeenCalledWith("s1", "report.html");
    });

    it("hides the action in a read-only panel", () => {
        renderPanel(report, "s1", true);

        expect(fullPageButton()).not.toBeInTheDocument();
    });

    it("hides the action for a project artifact", () => {
        renderPanel({ ...report, source: "project" });

        expect(fullPageButton()).not.toBeInTheDocument();
    });

    it("hides the action when there is no chat session", () => {
        renderPanel(report, "");

        expect(fullPageButton()).not.toBeInTheDocument();
    });

    it("hides the action while the artifact is still being written", () => {
        renderPanel({ ...report, creationStatus: "in-progress" });

        expect(fullPageButton()).not.toBeInTheDocument();
    });
});
