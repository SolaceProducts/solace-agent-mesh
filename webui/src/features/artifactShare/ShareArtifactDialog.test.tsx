// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, test, vi } from "vitest";

import * as artifactShareService from "@/api/artifactShare/service";
import { api } from "@/api/client";

import { PRIVATE_LINK_COPIED_MESSAGE } from "@/common/share/generalAccess";

import { copyDeferredToClipboard, copyToClipboard } from "@/utils/clipboard";

import type { ArtifactShare } from "@/types/artifactShare";

import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ShareArtifactDialog } from "./ShareArtifactDialog";

vi.mock("@/api/artifactShare/service", async importOriginal => ({
    ...(await importOriginal<typeof import("@/api/artifactShare/service")>()),
    listArtifactShares: vi.fn(),
    createArtifactShare: vi.fn(),
    updateArtifactShare: vi.fn(),
    listArtifactShareUsers: vi.fn(),
    addArtifactShareUsers: vi.fn(),
    removeArtifactShareUsers: vi.fn(),
}));

vi.mock("@/utils/clipboard", () => ({
    copyToClipboard: vi.fn(),
    copyDeferredToClipboard: vi.fn(),
}));

const service = vi.mocked(artifactShareService);

const SESSION_ID = "sess-1";
const FILENAME = "report.html";

const share: ArtifactShare = {
    id: "abcdefghijklmnopqrstu",
    filename: FILENAME,
    title: "",
    mimeType: "text/html",
    version: 3,
    followLatest: false,
    allowedDomains: [],
    generalAccess: "invited",
    revocationId: "rev-1",
    shareUrl: "https://sam.example/#/artifactShare/abcdefghijklmnopqrstu",
    isOwner: true,
    sessionId: SESSION_ID,
    owner: { name: "Owner Person", email: "owner@example.com" },
    revision: "0",
    createdAt: "2026-01-01T00:00:00.000+00:00",
    updatedAt: "2026-01-01T00:00:00.000+00:00",
};

const orgShare: ArtifactShare = { ...share, generalAccess: "organization" };

const viewer = { userEmail: "viewer@example.com", accessLevel: "resource_viewer" as const, addedAt: "2026-01-02T00:00:00.000+00:00" };
const otherViewer = { ...viewer, userEmail: "other@example.com" };

const STILL_OPENS = "Anyone in your organization can still open the link, so they can still view this file.";

function page<T>(data: T[]) {
    return { data, meta: { pagination: { pageNumber: 1, count: data.length, pageSize: data.length, nextPage: null, totalPages: 1 } } };
}

function renderDialog() {
    const onNotify = vi.fn();
    renderWithProviders(<ShareArtifactDialog open onOpenChange={vi.fn()} sessionId={SESSION_ID} filename={FILENAME} onNotify={onNotify} />, { configContextValues: { identityServiceType: null } });
    return { onNotify };
}

async function linkCard() {
    return within(await screen.findByTestId("artifactShareLinkCard"));
}

async function status() {
    return (await linkCard()).getByTestId("artifactShareLinkStatus");
}

async function openLinkActions(user: ReturnType<typeof userEvent.setup>) {
    await user.click(await (await linkCard()).findByRole("button", { name: "Link Actions" }));
}

async function chooseGeneralAccess(user: ReturnType<typeof userEvent.setup>, option: string) {
    const card = await linkCard();
    await waitFor(() => expect(card.getByRole("combobox", { name: "General access" })).toBeEnabled());
    await user.click(card.getByRole("combobox", { name: "General access" }));
    await user.click(await screen.findByRole("option", { name: option }));
}

describe("ShareArtifactDialog", () => {
    beforeEach(() => {
        vi.clearAllMocks();
        service.listArtifactShares.mockResolvedValue(page([]));
        service.listArtifactShareUsers.mockResolvedValue(page([]));
        service.createArtifactShare.mockResolvedValue(share);
        service.updateArtifactShare.mockResolvedValue(orgShare);
        service.addArtifactShareUsers.mockResolvedValue(undefined);
        service.removeArtifactShareUsers.mockResolvedValue(undefined);
        vi.mocked(copyToClipboard).mockResolvedValue(true);
        vi.mocked(copyDeferredToClipboard).mockImplementation(text => text.then(() => true));
        vi.spyOn(api.webui, "get").mockResolvedValue({ data: { id: SESSION_ID, ownerEmail: "owner@example.com" } } as never);
    });

    test("looks up the caller's link for this file, badges the title as experimental and says only the owner can open a link nobody was invited to", async () => {
        renderDialog();

        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByText("EXPERIMENTAL")).toBeInTheDocument();
        expect(within(dialog).getByText("People you share with see the latest version of this file as a full page.")).toBeInTheDocument();
        await waitFor(() => expect(service.listArtifactShares).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME }));
        await waitFor(async () => expect(await status()).toHaveTextContent("Only you can open this link"));
        const card = await linkCard();
        expect(card.getByRole("combobox", { name: "General access" })).toHaveTextContent("Only people invited");
        expect(card.queryByText(/Shows (the latest )?version/)).not.toBeInTheDocument();
        expect(card.queryByRole("button", { name: "Link Actions" })).not.toBeInTheDocument();
    });

    test("Copy Link creates an invite-only link and tells the owner it is private", async () => {
        const user = userEvent.setup();
        const { onNotify } = renderDialog();

        const copy = await (await linkCard()).findByRole("button", { name: "Copy Link" });
        await waitFor(() => expect(copy).toBeEnabled());
        await user.click(copy);

        await waitFor(() => expect(service.createArtifactShare).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME }));
        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(PRIVATE_LINK_COPIED_MESSAGE, "info"));
    });

    test("reports a link that could not be created", async () => {
        const user = userEvent.setup();
        service.createArtifactShare.mockRejectedValue(new Error("boom"));
        vi.mocked(copyDeferredToClipboard).mockImplementation(text => text.then(() => true).catch(() => false));
        const { onNotify } = renderDialog();

        const copy = await (await linkCard()).findByRole("button", { name: "Copy Link" });
        await waitFor(() => expect(copy).toBeEnabled());
        await user.click(copy);

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't create the link: boom", "warning"));
    });

    test("warns when the clipboard refuses the link", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        vi.mocked(copyDeferredToClipboard).mockResolvedValue(false);
        vi.mocked(copyToClipboard).mockResolvedValue(false);
        const { onNotify } = renderDialog();

        const copy = await (await linkCard()).findByRole("button", { name: "Copy Link" });
        await waitFor(() => expect(copy).toBeEnabled());
        await user.click(copy);

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't copy the link to the clipboard", "warning"));
        expect(service.createArtifactShare).not.toHaveBeenCalled();
    });

    test("an organization-wide link says anyone in the organization can view it and copies without creating another", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        const { onNotify } = renderDialog();

        const card = await linkCard();
        await waitFor(async () => expect(await status()).toHaveTextContent("Anyone in your organization with the link can view"));
        expect(card.getByRole("combobox", { name: "General access" })).toHaveTextContent("Anyone in your organization");
        await user.click(card.getByRole("button", { name: "Copy Link" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Link copied", "success"));
        expect(service.createArtifactShare).not.toHaveBeenCalled();
    });

    test("names the allowed domain when the organization-wide link is limited to one", async () => {
        service.listArtifactShares.mockResolvedValue(page([{ ...orgShare, allowedDomains: ["example.com"] }]));
        renderDialog();

        await waitFor(async () => expect((await linkCard()).getByRole("combobox", { name: "General access" })).toHaveTextContent("Anyone at example.com"));
    });

    test("lists invited people as viewers and says only they can open the link", async () => {
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        renderDialog();

        expect(await screen.findByText("viewer@example.com")).toBeInTheDocument();
        expect(screen.getByText("owner@example.com")).toBeInTheDocument();
        await waitFor(async () => expect(await status()).toHaveTextContent("Only people invited can open this link"));
        expect((await linkCard()).getByRole("combobox", { name: "General access" })).toHaveTextContent("Only people invited");
    });

    test("opening the link to the organization updates the link and the status", async () => {
        const user = userEvent.setup();
        let current = share;
        service.listArtifactShares.mockImplementation(async () => page([current]));
        service.updateArtifactShare.mockImplementation(async (_id, patch) => {
            current = { ...current, generalAccess: patch.generalAccess ?? current.generalAccess };
            return current;
        });
        const { onNotify } = renderDialog();

        await chooseGeneralAccess(user, "Anyone in your organization");

        await waitFor(() => expect(service.updateArtifactShare).toHaveBeenCalledWith(share.id, { generalAccess: "organization" }));
        await waitFor(async () => expect(await status()).toHaveTextContent("Anyone in your organization with the link can view"));
        expect(onNotify).toHaveBeenCalledWith("Anyone in your organization with the link can view now", "success");
    });

    test("narrowing an organization-wide link back to invited people updates the link", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        service.updateArtifactShare.mockResolvedValue(share);
        const { onNotify } = renderDialog();

        await chooseGeneralAccess(user, "Only people invited");

        await waitFor(() => expect(service.updateArtifactShare).toHaveBeenCalledWith(share.id, { generalAccess: "invited" }));
        expect(onNotify).toHaveBeenCalledWith("Only people invited can open this link now", "success");
    });

    test("choosing organization access before a link exists creates the link with it", async () => {
        const user = userEvent.setup();
        service.createArtifactShare.mockResolvedValue(orgShare);
        const { onNotify } = renderDialog();

        await chooseGeneralAccess(user, "Anyone in your organization");

        await waitFor(() => expect(service.createArtifactShare).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME, generalAccess: "organization" }));
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Anyone in your organization with the link can view now", "success"));
    });

    test("reports a general access change that failed", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.updateArtifactShare.mockRejectedValue(new Error("nope"));
        const { onNotify } = renderDialog();

        await chooseGeneralAccess(user, "Anyone in your organization");

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't change general access: nope", "warning"));
        expect((await linkCard()).getByRole("combobox", { name: "General access" })).toHaveTextContent("Only people invited");
    });

    test("adding people creates an invite-only link first when none exists and leaves general access alone", async () => {
        const user = userEvent.setup();
        const { onNotify } = renderDialog();

        await user.type(await screen.findByLabelText("User Emails"), "new@example.com{Enter}");
        await user.click(screen.getByRole("button", { name: "Add" }));

        await waitFor(() => expect(service.addArtifactShareUsers).toHaveBeenCalledWith(share.id, ["new@example.com"]));
        expect(service.createArtifactShare).toHaveBeenCalledWith({ sessionId: SESSION_ID, filename: FILENAME });
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
        expect(onNotify).toHaveBeenCalledWith("1 person added", "success");
    });

    test("reports people that could not be added", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.addArtifactShareUsers.mockRejectedValue(new Error("nope"));
        const { onNotify } = renderDialog();

        await user.type(await screen.findByLabelText("User Emails"), "new@example.com{Enter}");
        await user.click(screen.getByRole("button", { name: "Add" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't add people: nope", "warning"));
    });

    test("adds nobody when the link cannot be created", async () => {
        const user = userEvent.setup();
        service.createArtifactShare.mockRejectedValue(new Error("boom"));
        const { onNotify } = renderDialog();

        await user.type(await screen.findByLabelText("User Emails"), "new@example.com{Enter}");
        await user.click(screen.getByRole("button", { name: "Add" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't create the link: boom", "warning"));
        expect(service.addArtifactShareUsers).not.toHaveBeenCalled();
    });

    test("removes one person after confirming that they lose access", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        const { onNotify } = renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for viewer@example.com" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove viewer@example.com?" });
        expect(confirm).toHaveTextContent("viewer@example.com will lose access to this file.");
        expect(confirm).not.toHaveTextContent(STILL_OPENS);
        expect(service.removeArtifactShareUsers).not.toHaveBeenCalled();
        await user.click(within(confirm).getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(service.removeArtifactShareUsers).toHaveBeenCalledWith(share.id, ["viewer@example.com"]));
        expect(onNotify).toHaveBeenCalledWith("viewer@example.com removed", "success");
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
    });

    test("cancelling the removal keeps the person", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for viewer@example.com" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove" }));
        await user.click(within(await screen.findByRole("dialog", { name: "Remove viewer@example.com?" })).getByRole("button", { name: "Cancel" }));

        await waitFor(() => expect(screen.queryByRole("dialog", { name: "Remove viewer@example.com?" })).not.toBeInTheDocument());
        expect(service.removeArtifactShareUsers).not.toHaveBeenCalled();
    });

    test("reports a person that could not be removed", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        service.removeArtifactShareUsers.mockRejectedValue(new Error("gone"));
        const { onNotify } = renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for viewer@example.com" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove" }));
        await user.click(within(await screen.findByRole("dialog", { name: "Remove viewer@example.com?" })).getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't remove people: gone", "warning"));
    });

    test("tells the owner that a person removed from an organization-wide link can still open it", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for viewer@example.com" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove" }));

        const confirm = await screen.findByRole("dialog", { name: "Remove viewer@example.com?" });
        expect(confirm).toHaveTextContent(`viewer@example.com will lose access to this file. ${STILL_OPENS}`);
    });

    test("removes everyone after confirming they lose access, and reports a failed removal", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer, otherViewer]));
        service.removeArtifactShareUsers.mockRejectedValue(new Error("gone"));
        const { onNotify } = renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for all people" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove All Users?" });
        expect(confirm).toHaveTextContent("2 people will lose access to this file.");
        expect(confirm).not.toHaveTextContent(STILL_OPENS);
        await user.click(within(confirm).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(service.removeArtifactShareUsers).toHaveBeenCalledWith(share.id, ["other@example.com", "viewer@example.com"]));
        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Couldn't remove people: gone", "warning"));
    });

    test("removing everyone from an organization-wide link says it stays open to the organization", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer, otherViewer]));
        const { onNotify } = renderDialog();

        await user.click(await screen.findByRole("button", { name: "Actions for all people" }));
        await user.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove All Users?" });
        expect(confirm).toHaveTextContent(`2 people will lose access to this file. ${STILL_OPENS}`);
        await user.click(within(confirm).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("2 people removed", "success"));
        expect(service.updateArtifactShare).not.toHaveBeenCalled();
    });

    test("previews the shared page from the link menu of an organization-wide link", async () => {
        const user = userEvent.setup();
        const open = vi.fn();
        vi.stubGlobal("open", open);
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        renderDialog();

        await openLinkActions(user);
        await user.click(await screen.findByRole("menuitem", { name: "Preview Artifact" }));

        expect(open).toHaveBeenCalledWith(share.shareUrl, "_blank", "noopener,noreferrer");
        vi.unstubAllGlobals();
    });

    test("offers no Remove Link action in the link menu", async () => {
        const user = userEvent.setup();
        service.listArtifactShares.mockResolvedValue(page([orgShare]));
        renderDialog();

        await openLinkActions(user);

        expect(await screen.findByRole("menuitem", { name: "Preview Artifact" })).toBeInTheDocument();
        expect(screen.queryByRole("menuitem", { name: "Remove Link" })).not.toBeInTheDocument();
    });

    test("offers no link menu while the link is limited to invited people", async () => {
        service.listArtifactShares.mockResolvedValue(page([share]));
        service.listArtifactShareUsers.mockResolvedValue(page([viewer]));
        renderDialog();

        await screen.findByText("viewer@example.com");
        expect((await linkCard()).queryByRole("button", { name: "Link Actions" })).not.toBeInTheDocument();
    });

    test("says when people cannot be loaded and offers no audience or access change", async () => {
        service.listArtifactShares.mockRejectedValue(Object.assign(new Error("forbidden"), { status: 403 }));
        renderDialog();

        expect(await screen.findByText(/Couldn't load who has access to this file/)).toBeInTheDocument();
        const card = await linkCard();
        expect(card.getByRole("button", { name: "Copy Link" })).toBeDisabled();
        expect(card.queryByRole("combobox", { name: "General access" })).not.toBeInTheDocument();
        expect(card.queryByTestId("artifactShareLinkStatus")).not.toBeInTheDocument();
    });
});
