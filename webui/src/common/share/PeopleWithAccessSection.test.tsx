// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, test, vi } from "vitest";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { PeopleWithAccessSection } from "./PeopleWithAccessSection";
import type { SharePerson, ShareRoleOption } from "./types";

const OWNER = { email: "owner@example.com" };
const PEOPLE: SharePerson[] = [
    { email: "zed@example.com", role: "resource_viewer" },
    { email: "amy@example.com", role: "resource_editor" },
];
const ROLES: ShareRoleOption[] = [
    { value: "resource_viewer", label: "Viewer" },
    { value: "resource_editor", label: "Editor" },
];

type SectionProps = Parameters<typeof PeopleWithAccessSection>[0];

function renderSection(props: Partial<SectionProps> = {}) {
    renderWithProviders(<PeopleWithAccessSection owner={OWNER} people={PEOPLE} {...props} />, { authContextValues: { userInfo: { email: "owner@example.com" } } });
}

const openRemoveAll = async () => {
    await userEvent.click(screen.getByRole("button", { name: "Actions for all people" }));
    await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
    return screen.findByRole("dialog", { name: "Remove All Users?" });
};

describe("PeopleWithAccessSection", () => {
    test("lists the owner first, marked as you, then everyone else by email", () => {
        renderSection();

        expect(screen.getByTestId("owner-row")).toHaveTextContent("owner@example.com(you)Owner");
        expect(screen.getAllByTestId("share-row").map(row => row.textContent)).toEqual(["amy@example.comresource_editor", "zed@example.comresource_viewer"]);
    });

    test.each([
        ["no headers without a detail column or Remove All", {}, null],
        ["User and Role headers with Remove All", { onRemoveAll: vi.fn() }, "UserRole"],
        ["the detail column header when there is one", { detailHeader: "Snapshot From" }, "UserSnapshot FromRole"],
    ])("shows %s", (_name, props, want) => {
        renderSection(props);

        const headers = screen.queryByTestId("peopleColumnHeaders");
        if (want === null) {
            expect(headers).toBeNull();
            return;
        }
        expect(headers).toHaveTextContent(want);
    });

    test("offers no Remove All Users when only the owner has access", () => {
        renderSection({ people: [], onRemoveAll: vi.fn() });

        expect(screen.queryByRole("button", { name: "Actions for all people" })).toBeNull();
    });

    test("removes everyone only after confirming, with the default warning", async () => {
        const onRemoveAll = vi.fn();
        renderSection({ onRemoveAll });

        const confirm = await openRemoveAll();
        expect(confirm).toHaveTextContent("2 people will lose access. You can add them again later.");
        await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
        expect(onRemoveAll).not.toHaveBeenCalled();

        await userEvent.click(within(await openRemoveAll()).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(onRemoveAll).toHaveBeenCalledWith(["amy@example.com", "zed@example.com"]));
    });

    test("shows the dialog's own Remove All warning", async () => {
        renderSection({ onRemoveAll: vi.fn(), removeAllDescription: emails => `Custom warning for ${emails.join(", ")}` });

        expect(await openRemoveAll()).toHaveTextContent("Custom warning for amy@example.com, zed@example.com");
    });

    test("removes one person from their row's Remove button", async () => {
        const onRemove = vi.fn();
        renderSection({ onRemove });

        await userEvent.click(screen.getByRole("button", { name: "Remove zed@example.com" }));

        expect(onRemove).toHaveBeenCalledWith("zed@example.com");
    });

    test("removes one person from their row's menu", async () => {
        const onRemove = vi.fn();
        renderSection({ onRemove, removeFromMenu: true });

        await userEvent.click(screen.getByRole("button", { name: "Actions for zed@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));

        expect(onRemove).toHaveBeenCalledWith("zed@example.com");
    });

    test("changes a person's role", async () => {
        const onChangeRole = vi.fn();
        renderSection({ roles: ROLES, onChangeRole });

        await userEvent.click(screen.getByRole("combobox", { name: "Role for zed@example.com" }));
        await userEvent.click(await screen.findByRole("option", { name: "Editor" }));

        expect(onChangeRole).toHaveBeenCalledWith("zed@example.com", "resource_editor");
    });
});
