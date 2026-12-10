// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { AddPeopleField } from "./AddPeopleField";
import type { ShareRoleOption } from "./types";

const ROLES: ShareRoleOption[] = [
    { value: "resource_viewer", label: "Viewer" },
    { value: "resource_editor", label: "Editor" },
];

function renderField(props: Partial<Parameters<typeof AddPeopleField>[0]> = {}) {
    const onAdd = props.onAdd ?? vi.fn(async () => true);
    renderWithProviders(<AddPeopleField searchPeople={false} excludeEmails={["owner@example.com"]} {...props} onAdd={onAdd} />);
    return { onAdd, input: screen.getByLabelText("User Emails"), add: screen.getByRole("button", { name: "Add" }) };
}

describe("AddPeopleField", () => {
    test("labels the field and shows no placeholder", () => {
        const { input, add } = renderField();

        expect(input).toHaveAttribute("placeholder", "");
        expect(add).toBeEnabled();
    });

    test.each([
        ["an empty field, with Add", "", "Enter at least one email address."],
        ["an empty field, with Enter", "{Enter}", "Enter at least one email address."],
        ["text that is not an email, with Add", "abdef", "“abdef” is not a valid email address."],
        ["text that is not an email, with Enter", "abdef{Enter}", "“abdef” is not a valid email address."],
        ["a valid email and an invalid one, with Enter", "a@b.co abdef{Enter}", "“abdef” is not a valid email address."],
        ["someone who already has access, with Enter", "owner@example.com{Enter}", "owner@example.com already has access."],
    ])("refuses %s and says why", async (_name, keys, want) => {
        const { onAdd, input, add } = renderField();

        if (keys !== "") await userEvent.type(input, keys);
        if (!keys.endsWith("{Enter}")) await userEvent.click(add);

        expect(screen.getByRole("alert")).toHaveTextContent(want);
        expect(input).toHaveAttribute("aria-invalid", "true");
        expect(input).toHaveAttribute("aria-describedby", "share-add-people-error");
        expect(onAdd).not.toHaveBeenCalled();
    });

    test("clears the error as soon as the field changes", async () => {
        const { input, add } = renderField();
        await userEvent.click(add);

        await userEvent.type(input, "a");

        expect(screen.queryByRole("alert")).toBeNull();
        expect(input).not.toHaveAttribute("aria-invalid");
    });

    test("adds the entered and typed emails with the chosen role, then empties the field", async () => {
        const { onAdd, input } = renderField({ roles: ROLES });

        await userEvent.type(input, "a@b.co c@d.co");
        await userEvent.click(screen.getByRole("button", { name: "Add" }));

        await waitFor(() => expect(onAdd).toHaveBeenCalledWith(["a@b.co", "c@d.co"], "resource_viewer"));
        await waitFor(() => expect(screen.getByLabelText("User Emails")).toHaveValue(""));
        expect(screen.queryByRole("button", { name: "Remove a@b.co" })).toBeNull();
    });

    test("keeps the emails in the field when adding fails", async () => {
        const { onAdd, input } = renderField({ onAdd: vi.fn(async () => false) });

        await userEvent.type(input, "a@b.co{Enter}");

        await waitFor(() => expect(onAdd).toHaveBeenCalledWith(["a@b.co"], undefined));
        expect(await screen.findByRole("button", { name: "Remove a@b.co" })).toBeInTheDocument();
    });

    test("offers no Add while the field is disabled", () => {
        const { add } = renderField({ disabled: true });

        expect(add).toBeDisabled();
    });
});
