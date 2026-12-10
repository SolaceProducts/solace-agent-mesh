// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

import { SystemUserFormDialog } from "./SystemUserFormDialog";

const createMutateAsync = vi.fn();
const updateMutateAsync = vi.fn();
const assignableRoles = vi.fn();
const saved = { id: "su-1", sub: "system:Legacy Bot", name: "Legacy Bot", displayName: "Legacy", roleIds: ["role-editor"] };

vi.mock("@/api/rbac", () => ({
    useAssignableRoles: () => assignableRoles(),
    useSystemUser: (id: string) => (id ? { data: saved } : {}),
    useCreateSystemUserMutation: () => ({ mutateAsync: createMutateAsync, isPending: false }),
    useUpdateSystemUserMutation: () => ({ mutateAsync: updateMutateAsync, isPending: false }),
}));

vi.mock("react-router-dom", () => ({ useNavigate: () => vi.fn() }));

async function fillAndSubmit(name: string, displayName = "Support Webhook") {
    const user = userEvent.setup();
    await user.type(screen.getByLabelText(/^Name/), name);
    if (displayName) await user.type(screen.getByLabelText(/^Display Name/), displayName);
    await user.click(screen.getByRole("button", { expanded: false }));
    await user.click(await screen.findByRole("button", { name: "Editor" }));
    await user.click(screen.getByRole("button", { name: "Create Service Account" }));
}

describe("SystemUserFormDialog", () => {
    beforeEach(() => {
        createMutateAsync.mockReset();
        createMutateAsync.mockResolvedValue(undefined);
        updateMutateAsync.mockReset();
        updateMutateAsync.mockResolvedValue(undefined);
        assignableRoles.mockReturnValue({ data: [{ id: "role-editor", name: "Editor" }], isSuccess: true });
    });

    test("creates the service account with its name, display name and roles, then closes", async () => {
        const onOpenChange = vi.fn();
        render(<SystemUserFormDialog open onOpenChange={onOpenChange} />);

        await fillAndSubmit("support-webhook");

        await waitFor(() => expect(createMutateAsync).toHaveBeenCalledWith({ name: "support-webhook", displayName: "Support Webhook", roleIds: ["role-editor"] }));
        expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    test.each([
        ["default", "Support Webhook", "This name belongs to a built-in service account"],
        ["Support Webhook", "Support Webhook", "Use lowercase letters, numbers, hyphens, and underscores, starting with a letter or number"],
        ["system:bot", "Support Webhook", "Use lowercase letters, numbers, hyphens, and underscores, starting with a letter or number"],
        ["support-webhook", "", "Display name is required"],
    ])("refuses the name %s with display name %j without calling the API", async (name, displayName, message) => {
        render(<SystemUserFormDialog open onOpenChange={vi.fn()} />);

        await fillAndSubmit(name, displayName);

        expect(await screen.findByText(message)).toBeInTheDocument();
        expect(createMutateAsync).not.toHaveBeenCalled();
    });

    test("keeps the dialog open with the API's error when the create fails", async () => {
        createMutateAsync.mockRejectedValue(new Error("A service account with this name already exists"));
        const onOpenChange = vi.fn();
        render(<SystemUserFormDialog open onOpenChange={onOpenChange} />);

        await fillAndSubmit("support-webhook");

        expect(await screen.findByText("A service account with this name already exists")).toBeInTheDocument();
        expect(onOpenChange).not.toHaveBeenCalledWith(false);
    });

    test("edits the saved display name and roles, leaving the name as it is", async () => {
        const onOpenChange = vi.fn();
        render(<SystemUserFormDialog systemUserId="su-1" open onOpenChange={onOpenChange} />);

        expect(screen.getByRole("heading", { name: "Edit Service Account" })).toBeInTheDocument();
        expect(screen.getByLabelText(/^Name/)).toHaveAttribute("readonly");
        const displayName = screen.getByLabelText(/^Display Name/);
        expect(displayName).toHaveValue("Legacy");
        await userEvent.clear(displayName);
        await userEvent.type(displayName, "Legacy Bot");
        await userEvent.click(screen.getByRole("button", { name: "Save" }));

        await waitFor(() => expect(updateMutateAsync).toHaveBeenCalledWith({ id: "su-1", changes: { displayName: "Legacy Bot", roleIds: ["role-editor"] } }));
        expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    test("says the roles failed to load rather than showing the service account with none", () => {
        assignableRoles.mockReturnValue({ data: undefined, isSuccess: false, isLoadingError: true, error: new Error("Roles are unavailable") });
        render(<SystemUserFormDialog systemUserId="su-1" open onOpenChange={vi.fn()} />);

        expect(screen.getByText("Roles are unavailable")).toBeInTheDocument();
        expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    });
});
