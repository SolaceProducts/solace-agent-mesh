// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, test, vi } from "vitest";

import { getRecentMentions } from "@/utils/recentMentions";

import { MentionsCommand } from "@/features/chat/MentionsCommand";

import type { Person } from "@/types";

vi.mock("@/utils/recentMentions", () => ({
    getRecentMentions: vi.fn().mockReturnValue([]),
}));

const mockPerson: Person = {
    id: "person-1",
    displayName: "Alice Smith",
    workEmail: "alice@example.com",
    jobTitle: "Engineer",
};

const NO_RECENT_MENTIONS = /No recent mentions/;
const LISTBOX_ID = "mentions-listbox";

const secondPerson: Person = {
    id: "person-2",
    displayName: "Alan Turing",
    workEmail: "alan@example.com",
};

function findPopup(): Promise<HTMLElement> {
    return screen.findByTestId("mentionsPopover");
}

async function findInPopup(text: string | RegExp): Promise<HTMLElement> {
    return within(await findPopup()).findByText(text);
}

const defaultCursorRect = { top: 100, bottom: 120, left: 50, right: 200, width: 150, height: 20 };

function stubSelection(cursorRect = defaultCursorRect, viewportHeight = 800) {
    const mockRange = { getBoundingClientRect: () => cursorRect };
    vi.stubGlobal("getSelection", () => ({ rangeCount: 1, getRangeAt: () => mockRange }));
    vi.stubGlobal("innerWidth", 1200);
    vi.stubGlobal("innerHeight", viewportHeight);
}

function deferred<T>() {
    let resolve: (value: T) => void = noop;
    const promise = new Promise<T>(res => {
        resolve = res;
    });
    return { promise, resolve: (value: T) => resolve(value) };
}

function noop(): void {
    return undefined;
}

function waitMs(ms: number): Promise<void> {
    return new Promise(res => {
        setTimeout(res, ms);
    });
}

const mockFetch = vi.fn();
function makeTextBodyResponse(data: unknown) {
    return { ok: true, status: 200, text: async () => JSON.stringify(data) };
}
beforeEach(() => {
    vi.mocked(getRecentMentions).mockReturnValue([]);
    mockFetch.mockReset();
    mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [] }));
    vi.stubGlobal("fetch", mockFetch);
});

afterEach(() => {
    vi.unstubAllGlobals();
});

type MentionsProps = Partial<React.ComponentProps<typeof MentionsCommand>>;

function MentionsHarness(props: MentionsProps) {
    const textAreaRef = React.useRef<HTMLDivElement>(null);
    return (
        <>
            <div ref={textAreaRef} />
            <MentionsCommand onClose={vi.fn()} onPersonSelect={vi.fn()} searchQuery="" isOpen={true} listboxId={LISTBOX_ID} {...props} textAreaRef={textAreaRef} />
        </>
    );
}

function renderMentions(props: MentionsProps = {}, cursorRect = defaultCursorRect, viewportHeight = 800) {
    stubSelection(cursorRect, viewportHeight);
    const result = render(<MentionsHarness {...props} />);
    return { ...result, rerenderWith: (next: MentionsProps) => result.rerender(<MentionsHarness {...next} />) };
}

describe("MentionsCommand", () => {
    test("renders no popover when isOpen is false", () => {
        const { container } = renderMentions({ isOpen: false });
        expect(screen.queryByTestId("mentionsPopover")).not.toBeInTheDocument();
        expect(container).toBeInTheDocument();
    });

    test("shows no header row for the recent list", async () => {
        renderMentions({ searchQuery: "" });
        await findInPopup(NO_RECENT_MENTIONS);
        expect(screen.queryByText("Recent mentions")).not.toBeInTheDocument();
    });

    test("shows no header row while searching", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson] }));
        renderMentions({ searchQuery: "alice" });
        await screen.findByText("Alice Smith");
        expect(screen.queryByText(/Searching for/)).not.toBeInTheDocument();
    });

    test("labels the recent list as a listbox of options", async () => {
        vi.mocked(getRecentMentions).mockReturnValueOnce([mockPerson]);
        renderMentions({ searchQuery: "" });
        const listbox = await screen.findByRole("listbox", { name: "Recent mentions" });
        expect(within(listbox).getByRole("option", { name: /Alice Smith/ })).toHaveAttribute("aria-selected", "true");
    });

    test("labels search results as a listbox and moves aria-selected with the arrow keys", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson, secondPerson] }));
        renderMentions({ searchQuery: "al" });
        const listbox = await screen.findByRole("listbox", { name: "People" });
        const [first, second] = within(listbox).getAllByRole("option");
        expect(first).toHaveAttribute("aria-selected", "true");
        expect(second).toHaveAttribute("aria-selected", "false");

        fireEvent.keyDown(window, { key: "ArrowDown" });

        await waitFor(() => expect(second).toHaveAttribute("aria-selected", "true"));
        expect(first).toHaveAttribute("aria-selected", "false");
    });

    test("shows 'No recent mentions' when recent list is empty and searchQuery is empty", async () => {
        renderMentions({ searchQuery: "" });
        expect(await findInPopup(NO_RECENT_MENTIONS)).toBeInTheDocument();
    });

    test("gives the listbox its id and each option a listbox-scoped id outside the tab order", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson, secondPerson] }));
        renderMentions({ searchQuery: "al" });
        const listbox = await screen.findByRole("listbox", { name: "People" });
        expect(listbox).toHaveAttribute("id", LISTBOX_ID);
        const options = within(listbox).getAllByRole("option");
        expect(options.map(o => o.id)).toEqual([`${LISTBOX_ID}-option-0`, `${LISTBOX_ID}-option-1`]);
        options.forEach(o => expect(o).toHaveAttribute("tabindex", "-1"));
    });

    test("reports the active option id as the selection moves", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson, secondPerson] }));
        const onActiveOptionChange = vi.fn();
        renderMentions({ searchQuery: "al", onActiveOptionChange });
        await screen.findByRole("listbox", { name: "People" });
        await waitFor(() => expect(onActiveOptionChange).toHaveBeenLastCalledWith(`${LISTBOX_ID}-option-0`));

        fireEvent.keyDown(window, { key: "ArrowDown" });

        await waitFor(() => expect(onActiveOptionChange).toHaveBeenLastCalledWith(`${LISTBOX_ID}-option-1`));
    });

    test("reports no active option while the list is empty", async () => {
        const onActiveOptionChange = vi.fn();
        renderMentions({ searchQuery: "", onActiveOptionChange });
        await findInPopup(NO_RECENT_MENTIONS);
        expect(onActiveOptionChange).not.toHaveBeenCalledWith(expect.any(String));
    });

    test("reports no active option once closed", async () => {
        vi.mocked(getRecentMentions).mockReturnValue([mockPerson]);
        const onActiveOptionChange = vi.fn();
        const { rerenderWith } = renderMentions({ isOpen: true, onActiveOptionChange });
        await screen.findByRole("listbox", { name: "Recent mentions" });
        await waitFor(() => expect(onActiveOptionChange).toHaveBeenLastCalledWith(`${LISTBOX_ID}-option-0`));

        rerenderWith({ isOpen: false, onActiveOptionChange });

        await waitFor(() => expect(onActiveOptionChange).toHaveBeenLastCalledWith(undefined));
    });

    test("announces the empty recent list as a status", async () => {
        renderMentions({ searchQuery: "" });
        expect(await screen.findByRole("status")).toHaveTextContent(NO_RECENT_MENTIONS);
    });

    test("announces an empty search as a status", async () => {
        renderMentions({ searchQuery: "zz" });
        await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent('No people found matching "zz"'));
    });

    test("announces a running search as a status", async () => {
        mockFetch.mockReturnValue(new Promise(() => {}));
        renderMentions({ searchQuery: "al" });
        expect(await screen.findByRole("status")).toHaveTextContent("Searching people");
    });

    test("announces how many people were found", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson, secondPerson] }));
        renderMentions({ searchQuery: "al" });
        await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("2 people found"));
    });

    test("announces how many recent mentions there are", async () => {
        vi.mocked(getRecentMentions).mockReturnValue([mockPerson]);
        renderMentions({ searchQuery: "" });
        await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent("1 recent mention"));
    });

    test("keeps one live region mounted and empty while closed", () => {
        renderMentions({ isOpen: false });
        expect(screen.getByRole("status").tagName).toBe("OUTPUT");
        expect(screen.getByRole("status")).toHaveTextContent("");
    });

    test("hides the visible empty-state text from assistive tech so it is announced once", async () => {
        renderMentions({ searchQuery: "" });
        const visible = await findInPopup(NO_RECENT_MENTIONS);
        expect(visible.closest("[aria-hidden='true']")).not.toBeNull();
    });

    test("does not show or announce 'No people found' before the search for the query has finished", async () => {
        const pendingFetch = deferred<unknown>();
        mockFetch.mockReturnValue(pendingFetch.promise);
        const { container } = renderMentions({ searchQuery: "zz" });
        await findPopup();

        expect(screen.queryByText(/No people found/)).not.toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent("Searching people");

        await act(() => waitMs(300));

        expect(screen.queryByText(/No people found/)).not.toBeInTheDocument();
        expect(container.ownerDocument.querySelector("svg.animate-spin")).toBeInTheDocument();

        await act(async () => pendingFetch.resolve(makeTextBodyResponse({ data: [] })));

        expect(await findInPopup('No people found matching "zz"')).toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent('No people found matching "zz"');
    });

    test("ArrowDown on an empty list never reports an active option", async () => {
        const onActiveOptionChange = vi.fn();
        renderMentions({ searchQuery: "", onActiveOptionChange });
        await findInPopup(NO_RECENT_MENTIONS);

        fireEvent.keyDown(window, { key: "ArrowDown" });
        await act(async () => {});

        expect(onActiveOptionChange).not.toHaveBeenCalledWith(expect.any(String));
    });

    test("clears the status text when the popover closes", async () => {
        const { rerenderWith } = renderMentions({ searchQuery: "" });
        await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(NO_RECENT_MENTIONS));

        rerenderWith({ isOpen: false });

        await waitFor(() => expect(screen.getByRole("status")).toHaveTextContent(""));
    });

    test("treats an edited query as searching until its own search finishes", async () => {
        mockFetch.mockResolvedValueOnce(makeTextBodyResponse({ data: [] }));
        const { rerenderWith } = renderMentions({ searchQuery: "zz" });
        expect(await findInPopup('No people found matching "zz"')).toBeInTheDocument();

        mockFetch.mockReturnValue(new Promise(() => {}));
        rerenderWith({ searchQuery: "zzz" });

        expect(screen.queryByText(/No people found/)).not.toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent("Searching people");
    });

    test("treats a cleared and retyped query as searching again", async () => {
        mockFetch.mockResolvedValueOnce(makeTextBodyResponse({ data: [] }));
        const { rerenderWith } = renderMentions({ searchQuery: "zz" });
        expect(await findInPopup('No people found matching "zz"')).toBeInTheDocument();

        rerenderWith({ searchQuery: "" });
        await findInPopup(NO_RECENT_MENTIONS);
        mockFetch.mockReturnValue(new Promise(() => {}));
        rerenderWith({ searchQuery: "zz" });

        expect(screen.queryByText(/No people found/)).not.toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent("Searching people");
    });

    test("ignores a late response for a superseded query", async () => {
        const oldFetch = deferred<unknown>();
        mockFetch.mockReturnValueOnce(oldFetch.promise);
        const { rerenderWith } = renderMentions({ searchQuery: "a" });
        await waitFor(() => expect(mockFetch).toHaveBeenCalledTimes(1));

        mockFetch.mockResolvedValueOnce(makeTextBodyResponse({ data: [mockPerson] }));
        rerenderWith({ searchQuery: "al" });
        await findInPopup("Alice Smith");

        await act(async () => oldFetch.resolve(makeTextBodyResponse({ data: [] })));

        expect(within(await findPopup()).getByText("Alice Smith")).toBeInTheDocument();
        expect(screen.getByRole("status")).toHaveTextContent("1 person found");
    });

    test("pressing Escape calls onClose", async () => {
        const onClose = vi.fn();
        renderMentions({ onClose });
        await findInPopup(NO_RECENT_MENTIONS);
        fireEvent.keyDown(window, { key: "Escape" });
        expect(onClose).toHaveBeenCalled();
    });

    test("backdrop click calls onClose", async () => {
        const onClose = vi.fn();
        renderMentions({ onClose });
        await findInPopup(NO_RECENT_MENTIONS);
        const backdrop = document.querySelector('[role="presentation"]')!;
        fireEvent.click(backdrop);
        expect(onClose).toHaveBeenCalled();
    });

    test("renders search results when people are returned from API", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson] }));
        renderMentions({ searchQuery: "alice" });
        await screen.findByText("Alice Smith");
        expect(screen.getByText("alice@example.com")).toBeInTheDocument();
    });

    test("clicking a person result calls onPersonSelect and onClose", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson] }));
        const onPersonSelect = vi.fn();
        const onClose = vi.fn();
        renderMentions({ searchQuery: "alice", onPersonSelect, onClose });

        const nameEl = await screen.findByText("Alice Smith");
        fireEvent.click(nameEl.closest<HTMLElement>("[role='option']")!);

        expect(onPersonSelect).toHaveBeenCalledWith(mockPerson);
        expect(onClose).toHaveBeenCalled();
    });

    test("Enter key selects the first person from search results", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson] }));
        const onPersonSelect = vi.fn();
        renderMentions({ searchQuery: "alice", onPersonSelect });

        await screen.findByText("Alice Smith");
        await act(async () => {});
        fireEvent.keyDown(window, { key: "Enter" });
        await waitFor(() => expect(onPersonSelect).toHaveBeenCalledWith(mockPerson));
    });

    test("hovering a search result does not throw (mouseEnter handler)", async () => {
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [mockPerson] }));
        renderMentions({ searchQuery: "alice" });
        const nameEl = await screen.findByText("Alice Smith");
        const btn = nameEl.closest<HTMLElement>("[role='option']")!;
        fireEvent.mouseEnter(btn);
        expect(btn).toBeInTheDocument();
    });

    test("renders search results for a multi-word query and URL-encodes the space", async () => {
        const multiWordPerson: Person = {
            id: "maria.de.souza@example.com",
            displayName: "Maria De Souza",
            workEmail: "maria.de.souza@example.com",
            jobTitle: "Engineer",
        };
        mockFetch.mockClear();
        mockFetch.mockResolvedValue(makeTextBodyResponse({ data: [multiWordPerson] }));
        renderMentions({ searchQuery: "maria de" });

        await screen.findByText("Maria De Souza");

        const calledUrl = mockFetch.mock.calls.find(call => typeof call[0] === "string" && call[0].includes("/api/v1/people/search"))?.[0] as string | undefined;
        expect(calledUrl).toBeDefined();
        expect(calledUrl).toContain("q=maria%20de");
    });

    test("anchors a popup opened above the cursor to the cursor line, whatever its height", async () => {
        renderMentions({ searchQuery: "" }, { top: 700, bottom: 720, left: 50, right: 200, width: 150, height: 20 });
        const popup = await findPopup();

        expect(popup.style.bottom).toBe("108px");
        expect(popup.style.top).toBe("");
    });

    test("places a popup with room below the cursor under the cursor line", async () => {
        renderMentions({ searchQuery: "" });
        const popup = await findPopup();

        expect(popup.style.top).toBe("128px");
        expect(popup.style.bottom).toBe("");
        expect(popup.style.left).toBe("50px");
        expect((popup.firstElementChild as HTMLElement).style.maxHeight).toBe("300px");
    });

    test("keeps a popup opened above the cursor inside the viewport when space above is short", async () => {
        renderMentions({ searchQuery: "" }, { top: 200, bottom: 220, left: 50, right: 200, width: 150, height: 20 }, 400);
        const popup = await findPopup();

        const bottomEdgeFromViewportTop = 400 - parseFloat(popup.style.bottom);
        const maxHeight = parseFloat((popup.firstElementChild as HTMLElement).style.maxHeight);
        expect(bottomEdgeFromViewportTop - maxHeight).toBeGreaterThanOrEqual(16);
        expect(maxHeight).toBe(176);
    });

    test("pulls a popup near the right edge back inside the viewport", async () => {
        renderMentions({ searchQuery: "" }, { top: 100, bottom: 120, left: 1000, right: 1010, width: 10, height: 20 });
        const popup = await findPopup();

        expect(popup.style.left).toBe("784px");
    });

    test("shows the standard circular Spinner while searching", async () => {
        mockFetch.mockReturnValue(new Promise(() => {}));
        const { container } = renderMentions({ searchQuery: "al" });
        await waitFor(() => expect(container.querySelector("svg.animate-spin")).toBeInTheDocument());
    });
});
