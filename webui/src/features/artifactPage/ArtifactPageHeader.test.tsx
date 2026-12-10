// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

const { copyToClipboard } = vi.hoisted(() => ({ copyToClipboard: vi.fn<(text: string) => Promise<boolean>>(async () => true) }));
vi.mock("@/utils/clipboard", () => ({ copyToClipboard: (text: string) => copyToClipboard(text) }));

import { ArtifactPageHeader, type ArtifactPageHeaderProps } from "./ArtifactPageHeader";

const props = (overrides: Partial<ArtifactPageHeaderProps> = {}): ArtifactPageHeaderProps => ({
    title: "inventory-dashboard.html",
    detail: "Latest version · updated 1 minute ago",
    versions: [2, 1],
    currentVersion: 2,
    onVersionChange: vi.fn(),
    onHome: vi.fn(),
    onDownload: vi.fn(),
    onGoToChat: vi.fn(),
    ...overrides,
});

beforeEach(() => {
    copyToClipboard.mockClear();
});

describe("ArtifactPageHeader", () => {
    test("shows the title, the visible actions and a version picker", () => {
        render(<ArtifactPageHeader {...props()} />);

        expect(screen.getByRole("heading", { name: "inventory-dashboard.html" })).toBeInTheDocument();
        expect(screen.getByText("Latest version · updated 1 minute ago")).toBeInTheDocument();
        expect(screen.queryByRole("button", { name: /artifact menu/i })).not.toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Copy link" })).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Download" })).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Go to chat" })).toBeInTheDocument();
        expect(screen.getByRole("combobox", { name: "Version" })).toBeInTheDocument();
    });

    test("runs the visible actions", () => {
        const p = props();
        render(<ArtifactPageHeader {...p} />);

        fireEvent.click(screen.getByRole("button", { name: "Home" }));
        fireEvent.click(screen.getByRole("button", { name: "Download" }));
        fireEvent.click(screen.getByRole("button", { name: "Go to chat" }));

        expect(p.onHome).toHaveBeenCalled();
        expect(p.onDownload).toHaveBeenCalled();
        expect(p.onGoToChat).toHaveBeenCalled();
    });

    test("copies the page link and says so", async () => {
        render(<ArtifactPageHeader {...props()} />);

        fireEvent.click(screen.getByRole("button", { name: "Copy link" }));

        expect(copyToClipboard).toHaveBeenCalledWith(window.location.href);
        await waitFor(() => expect(screen.getByText("Link copied")).toBeInTheDocument());
    });

    test("leaves out the chat action and the version picker when they do not apply", () => {
        render(<ArtifactPageHeader {...props({ onGoToChat: undefined, versions: [1], currentVersion: 1 })} />);

        expect(screen.queryByRole("button", { name: "Go to chat" })).not.toBeInTheDocument();
        expect(screen.queryByRole("button", { name: "Share" })).not.toBeInTheDocument();
        expect(screen.queryByRole("combobox", { name: "Version" })).not.toBeInTheDocument();
    });

    test("opens sharing when Share is offered", () => {
        const onShare = vi.fn();
        render(<ArtifactPageHeader {...props({ onShare })} />);

        fireEvent.click(screen.getByRole("button", { name: "Share" }));

        expect(onShare).toHaveBeenCalled();
    });

    test("switches to the version the viewer picks", async () => {
        const p = props({ versions: [5, 3], currentVersion: 5 });
        render(<ArtifactPageHeader {...p} />);

        await userEvent.click(screen.getByRole("combobox", { name: "Version" }));
        await userEvent.click(await screen.findByRole("option", { name: "Version 3" }));

        expect(p.onVersionChange).toHaveBeenCalledWith(3);
    });

    test("keeps the copy notice up for its full time after a second copy", async () => {
        vi.useFakeTimers();
        try {
            render(<ArtifactPageHeader {...props()} />);

            await act(async () => fireEvent.click(screen.getByRole("button", { name: "Copy link" })));
            await act(async () => vi.advanceTimersByTime(2000));
            await act(async () => fireEvent.click(screen.getByRole("button", { name: "Copy link" })));
            await act(async () => vi.advanceTimersByTime(1000));

            expect(screen.getByText("Link copied")).toBeInTheDocument();

            await act(async () => vi.advanceTimersByTime(2000));

            expect(screen.queryByText("Link copied")).not.toBeInTheDocument();
        } finally {
            vi.useRealTimers();
        }
    });

    test("says so when the link cannot be copied", async () => {
        copyToClipboard.mockResolvedValueOnce(false);
        render(<ArtifactPageHeader {...props()} />);

        fireEvent.click(screen.getByRole("button", { name: "Copy link" }));

        await waitFor(() => expect(screen.getByText("Couldn't copy the link")).toBeInTheDocument());
    });
});
