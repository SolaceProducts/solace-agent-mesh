// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router-dom";
import { beforeEach, describe, expect, test, vi } from "vitest";

import type { ArtifactSharedWithMe } from "@/types/artifactShare";

const useArtifactSharesSharedWithMe = vi.fn();
const sharingEnabled = vi.fn(() => true);
const navigate = vi.fn();

vi.mock("@/api/artifactShare", () => ({ useArtifactSharesSharedWithMe: (o: unknown) => useArtifactSharesSharedWithMe(o) }));
vi.mock("@/hooks", async importActual => ({ ...(await importActual<typeof import("@/hooks")>()), useIsArtifactSharingEnabled: () => sharingEnabled() }));
vi.mock("react-router-dom", async importOriginal => ({ ...(await importOriginal<typeof import("react-router-dom")>()), useNavigate: () => navigate }));

import { SharedWithMeSection } from "./SharedWithMeSection";

const item = (overrides: Partial<ArtifactSharedWithMe> = {}): ArtifactSharedWithMe => ({
    id: "abcdefghijklmnopqrstu",
    filename: "inventory-dashboard.html",
    title: "",
    owner: { name: "Alice", email: "alice@example.com" },
    sharedAt: "2026-11-27T00:00:00.000Z",
    shareUrl: "http://x/#/artifactShare/abcdefghijklmnopqrstu",
    ...overrides,
});

const renderSection = (searchQuery?: string) =>
    render(
        <MemoryRouter>
            <SharedWithMeSection searchQuery={searchQuery} />
        </MemoryRouter>
    );

beforeEach(() => {
    vi.clearAllMocks();
    sharingEnabled.mockReturnValue(true);
    useArtifactSharesSharedWithMe.mockReturnValue({ data: [item()] });
});

describe("SharedWithMeSection", () => {
    test("lists what was shared with the caller, naming the owner, and opens the shared page", () => {
        renderSection();

        expect(screen.getByRole("heading", { name: "Shared with me (1)" })).toBeInTheDocument();
        expect(screen.getByText(/Shared by Alice/)).toBeInTheDocument();
        fireEvent.click(screen.getByRole("button", { name: /inventory-dashboard\.html/ }));

        expect(navigate).toHaveBeenCalledWith("/artifactShare/abcdefghijklmnopqrstu");
    });

    test("prefers the link title and falls back to the owner email, then to someone", () => {
        useArtifactSharesSharedWithMe.mockReturnValue({
            data: [item({ title: "Q4 numbers" }), item({ id: "b".repeat(21), owner: { name: "", email: "bob@example.com" } }), item({ id: "c".repeat(21), owner: { name: "", email: "" } })],
        });

        renderSection();

        expect(screen.getByText("Q4 numbers")).toBeInTheDocument();
        expect(screen.getByText(/Shared by bob@example\.com/)).toBeInTheDocument();
        expect(screen.getByText(/Shared by someone/)).toBeInTheDocument();
    });

    test("narrows to the page's search text", () => {
        useArtifactSharesSharedWithMe.mockReturnValue({ data: [item(), item({ id: "b".repeat(21), filename: "notes.md" })] });

        renderSection("notes");

        expect(screen.getByRole("heading", { name: "Shared with me (1)" })).toBeInTheDocument();
        expect(screen.queryByText("inventory-dashboard.html")).not.toBeInTheDocument();
    });

    test("shows nothing when nothing is shared or the search matches nothing", () => {
        useArtifactSharesSharedWithMe.mockReturnValue({ data: [] });
        const { container, rerender } = renderSection();
        expect(container).toBeEmptyDOMElement();

        useArtifactSharesSharedWithMe.mockReturnValue({ data: [item()] });
        rerender(
            <MemoryRouter>
                <SharedWithMeSection searchQuery="zzz" />
            </MemoryRouter>
        );
        expect(container).toBeEmptyDOMElement();
    });

    test("stays off, and does not load, when artifact sharing is off", () => {
        sharingEnabled.mockReturnValue(false);

        const { container } = renderSection();

        expect(container).toBeEmptyDOMElement();
        expect(useArtifactSharesSharedWithMe).toHaveBeenCalledWith({ enabled: false });
    });
});
