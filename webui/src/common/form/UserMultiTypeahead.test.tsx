// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import * as peopleService from "@/api/people/service";

import { computeVisibleChipCount, UserMultiTypeahead } from "./UserMultiTypeahead";

const fakePeople = [
    { id: "1", workEmail: "olive@example.org", displayName: "Olive" },
    { id: "2", workEmail: "oliver@example.org", displayName: "Oliver" },
    { id: "3", workEmail: "olly@example.org", displayName: "Olly" },
];

function renderWithClient(ui: React.ReactNode) {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>);
}

vi.spyOn(peopleService, "searchPeople").mockImplementation(async (query: string) => {
    const q = query.toLowerCase();
    const matches = fakePeople.filter(p => p.workEmail.toLowerCase().includes(q));
    return {
        data: matches,
        meta: { pagination: { pageNumber: 1, pageSize: matches.length, totalPages: 1, count: matches.length, nextPage: null } },
    };
});

describe("UserMultiTypeahead", () => {
    test("renders selected emails as chips", () => {
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={["a@example.com", "b@example.com"]} onAdd={vi.fn()} onRemove={vi.fn()} excludeEmails={[]} />);
        expect(screen.getByText("a@example.com")).toBeInTheDocument();
        expect(screen.getByText("b@example.com")).toBeInTheDocument();
    });

    test("clicking the chip X calls onRemove with that email", async () => {
        const user = userEvent.setup();
        const onRemove = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={["a@example.com"]} onAdd={vi.fn()} onRemove={onRemove} excludeEmails={[]} />);
        await user.click(screen.getByLabelText(/remove a@example.com/i));
        expect(onRemove).toHaveBeenCalledWith("a@example.com");
    });

    test("typing shows matching people and clicking adds them as a chip", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "oli");
        const option = await screen.findByText("olive@example.org");
        await user.click(option);
        expect(onAdd).toHaveBeenCalledWith("olive@example.org");
    });

    test("free-entry: pressing Enter on a typed email that does not match any user still adds it", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "stranger@external.com{Enter}");
        expect(onAdd).toHaveBeenCalledWith("stranger@external.com");
    });

    test("Enter picks the highlighted person once the results for the typed text are showing", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, "oli");
        await screen.findByText("olive@example.org");
        await user.keyboard("{ArrowDown}{Enter}");
        expect(onAdd.mock.calls).toEqual([["oliver@example.org"]]);
    });

    test("Enter adds the typed email, not a suggestion left over from earlier text", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, "oli");
        await screen.findByText("olive@example.org");
        await user.type(input, "x@external.com{Enter}");
        expect(onAdd.mock.calls).toEqual([["olix@external.com"]]);
    });

    test("Enter adds a typed email rather than a different person the list highlights", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "olive@example.or");
        await screen.findByText("olive@example.org");
        await user.keyboard("{Enter}");
        expect(onAdd.mock.calls).toEqual([["olive@example.or"]]);
    });

    test("Enter adds the person the user arrowed to, even when the typed text is an email", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "olive@example.or");
        await screen.findByText("olive@example.org");
        await user.keyboard("{ArrowDown}{Enter}");
        expect(onAdd.mock.calls).toEqual([["olive@example.org"]]);
    });

    test("typing after arrowing through the list makes Enter add the typed email again", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, "oli");
        await screen.findByText("olive@example.org");
        await user.keyboard("{ArrowDown}");
        await user.type(input, "x@external.com{Enter}");
        expect(onAdd.mock.calls).toEqual([["olix@external.com"]]);
    });

    test("Enter adds the listed address when the typed email matches it in another case", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "Olly@Example.org");
        await screen.findByText("olly@example.org");
        await user.keyboard("{Enter}");
        expect(onAdd.mock.calls).toEqual([["olly@example.org"]]);
    });

    test("Enter does not pick a suggestion the closed list no longer shows", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, "oli");
        await screen.findByText("olive@example.org");
        await user.keyboard("{Escape}{Enter}");
        expect(onAdd).not.toHaveBeenCalled();
    });

    test("free-entry: pressing Enter on a typed string that is NOT a valid email does nothing", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "not an email{Enter}");
        expect(onAdd).not.toHaveBeenCalled();
    });

    test("excludeEmails removes those people from the search results", async () => {
        const user = userEvent.setup();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={vi.fn()} onRemove={vi.fn()} excludeEmails={["olive@example.org"]} />);
        await user.type(screen.getByPlaceholderText(/search/i), "oli");
        await screen.findByText("oliver@example.org");
        expect(screen.queryByText("olive@example.org")).not.toBeInTheDocument();
    });

    test("pasting comma-separated emails adds each as a separate chip", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        input.focus();
        await user.paste("a@example.com, b@example.com, c@example.com");
        expect(onAdd).toHaveBeenCalledWith("a@example.com");
        expect(onAdd).toHaveBeenCalledWith("b@example.com");
        expect(onAdd).toHaveBeenCalledWith("c@example.com");
    });

    test("pasting newline-separated emails adds each as a separate chip", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        input.focus();
        await user.paste("a@example.com\nb@example.com;c@example.com");
        expect(onAdd).toHaveBeenCalledWith("a@example.com");
        expect(onAdd).toHaveBeenCalledWith("b@example.com");
        expect(onAdd).toHaveBeenCalledWith("c@example.com");
    });

    describe("computeVisibleChipCount", () => {
        test("returns full length when container has no width measurement (e.g. jsdom)", () => {
            expect(computeVisibleChipCount([60, 60, 60], 0)).toBe(3);
        });

        test("returns 1 when no chips fit so a single chip always stays visible", () => {
            expect(computeVisibleChipCount([200, 200, 200], 250)).toBe(1);
        });

        test("returns the count that fits before the input and pill reserves bite", () => {
            const widths = [60, 60, 60, 60, 60, 60, 60, 60];
            const count = computeVisibleChipCount(widths, 600);
            expect(count).toBeGreaterThan(0);
            expect(count).toBeLessThan(widths.length);
        });

        test("returns full length when every chip fits and pill is not needed", () => {
            expect(computeVisibleChipCount([50], 400)).toBe(1);
        });
    });

    test.each([
        ["a single email", "a@example.com", ["a@example.com"]],
        ["space-separated emails", "a@example.com b@example.com", ["a@example.com", "b@example.com"]],
        ["names, brackets, quotes and trailing punctuation", 'Ann <a@example.com>, "b@example.com" (c@example.com).', ["a@example.com", "b@example.com", "c@example.com"]],
        ["a repeated email", "a@example.com a@example.com", ["a@example.com"]],
    ])("pasting %s tags only the emails", async (_name, pasted, want) => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        input.focus();
        await user.paste(pasted);
        expect(onAdd.mock.calls.map(call => call[0])).toEqual(want);
        expect((input as HTMLInputElement).value).toBe("");
    });

    test("pasting text with no email falls through to normal typing", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        input.focus();
        await user.paste("ann lee");
        expect(onAdd).not.toHaveBeenCalled();
        expect((input as HTMLInputElement).value).toBe("ann lee");
    });

    test.each([" ", ",", ";"])("typing %j after an email tags it", async key => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, `a@example.com${key}`);
        expect(onAdd).toHaveBeenCalledWith("a@example.com");
        expect((input as HTMLInputElement).value).toBe("");
    });

    test("a space inside a name search is typed, not a tag", async () => {
        const user = userEvent.setup();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} searchPeople={false} />);
        const input = screen.getByPlaceholderText(/search/i);
        await user.type(input, "ann lee");
        expect(onAdd).not.toHaveBeenCalled();
        expect((input as HTMLInputElement).value).toBe("ann lee");
    });

    test.each([
        ["a typed email", "a@example.com{Enter}", ["a@example.com"]],
        ["an empty field", "{Enter}", [undefined]],
        ["text that is not an email", "ann{Enter}", [undefined]],
    ])("Enter on %s submits when the field submits on Enter", async (_name, keys, want) => {
        const user = userEvent.setup();
        const onSubmit = vi.fn();
        const onAdd = vi.fn();
        renderWithClient(<UserMultiTypeahead id="t1" selectedEmails={[]} onAdd={onAdd} onRemove={vi.fn()} excludeEmails={[]} onSubmit={onSubmit} searchPeople={false} />);
        await user.type(screen.getByPlaceholderText(/search/i), keys);
        expect(onSubmit.mock.calls.map(call => call[0])).toEqual(want);
        expect(onAdd).not.toHaveBeenCalled();
    });
});
