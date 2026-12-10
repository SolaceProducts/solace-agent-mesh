// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { fireEvent, render, screen, within } from "@testing-library/react";
import { Clock } from "lucide-react";
import { describe, expect, test, vi } from "vitest";

import type { Person } from "@/types";

import { MentionOptionList } from "./MentionOptionList";

const alice: Person = { id: "alice@example.com", displayName: "Alice Anderson", workEmail: "alice@example.com", jobTitle: "Engineer" };
const bob: Person = { id: "bob@example.com", displayName: "Bob Baker", workEmail: "bob@example.com" };

function renderList(props: Partial<React.ComponentProps<typeof MentionOptionList>> = {}) {
    const onSelect = vi.fn();
    const onHover = vi.fn();
    render(<MentionOptionList listboxId="lb" label="People" people={[alice, bob]} icon={Clock} activeIndex={0} isKeyboardMode={false} onSelect={onSelect} onHover={onHover} {...props} />);
    return { onSelect, onHover, listbox: screen.getByRole("listbox", { name: "People" }) };
}

describe("MentionOptionList", () => {
    test("renders one option per person with listbox-scoped ids, outside the tab order", () => {
        const { listbox } = renderList();
        expect(listbox).toHaveAttribute("id", "lb");
        const options = within(listbox).getAllByRole("option");
        expect(options.map(o => o.id)).toEqual(["lb-option-0", "lb-option-1"]);
        options.forEach(o => expect(o).toHaveAttribute("tabindex", "-1"));
    });

    test("marks only the active option selected and highlights it", () => {
        const { listbox } = renderList({ activeIndex: 1 });
        const [first, second] = within(listbox).getAllByRole("option");
        expect(first).toHaveAttribute("aria-selected", "false");
        expect(second).toHaveAttribute("aria-selected", "true");
        expect(second).toHaveClass("bg-(--secondary-w40)");
    });

    test("offers a hover highlight only outside keyboard mode", () => {
        const mouse = renderList({ activeIndex: 0 });
        expect(within(mouse.listbox).getAllByRole("option")[1]).toHaveClass("hover:bg-(--secondary-w40)");
    });

    test("drops the hover highlight in keyboard mode", () => {
        const { listbox } = renderList({ activeIndex: 0, isKeyboardMode: true });
        expect(within(listbox).getAllByRole("option")[1]).not.toHaveClass("hover:bg-(--secondary-w40)");
    });

    test("shows the job title only when the person has one", () => {
        renderList();
        expect(screen.getByText("Engineer")).toBeInTheDocument();
        expect(within(screen.getAllByRole("option")[1]).queryByText("Engineer")).not.toBeInTheDocument();
    });

    test("selects a person on click", () => {
        const { onSelect, listbox } = renderList();
        fireEvent.click(within(listbox).getAllByRole("option")[1]);
        expect(onSelect).toHaveBeenCalledWith(bob);
    });

    test.each(["Enter", " "])("selects a person with the %j key", key => {
        const { onSelect, listbox } = renderList();
        fireEvent.keyDown(within(listbox).getAllByRole("option")[0], { key });
        expect(onSelect).toHaveBeenCalledWith(alice);
    });

    test("ignores other keys", () => {
        const { onSelect, listbox } = renderList();
        fireEvent.keyDown(within(listbox).getAllByRole("option")[0], { key: "a" });
        expect(onSelect).not.toHaveBeenCalled();
    });

    test("reports the hovered index", () => {
        const { onHover, listbox } = renderList();
        fireEvent.mouseEnter(within(listbox).getAllByRole("option")[1]);
        expect(onHover).toHaveBeenCalledWith(1);
    });
});
