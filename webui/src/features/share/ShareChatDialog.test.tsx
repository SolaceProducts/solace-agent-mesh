// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { focusManager } from "@tanstack/react-query";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { http, HttpResponse } from "msw";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { queryClient } from "@/providers/query/QueryClient";

import { buildShareLink, buildShareUser, buildShareUsersResponse, SHARE_ID, SHARE_SESSION_ID } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { ShareChatDialog } from "./ShareChatDialog";
import { SharedChatShareControl } from "./SharedChatShareControl";
import { createShareStoryBackend } from "./shareStoryBackend";
import { formatFullSnapshotTime } from "./snapshotTime";

const clipboard = vi.hoisted(() => ({
    copyToClipboard: vi.fn(async (_text: string) => true),
    copyDeferredToClipboard: vi.fn(async (textPromise: Promise<string>) => {
        await textPromise;
        return true;
    }),
}));

vi.mock("@/utils/clipboard", () => clipboard);

const backend = createShareStoryBackend(() => ({ link: buildShareLink(), users: [buildShareUser("viewer@example.com")], canManage: true }));
const server = setupServer(
    ...backend.handlers,
    http.get("*/api/v1/config", () => HttpResponse.json({}))
);

const failWith = (method: "post" | "delete", path: string) => server.use(http[method](path, () => HttpResponse.json({ message: "boom" }, { status: 500 })));

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const withNobodyInvited = () => server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([]))));

function renderOwnerDialog(onNotify = vi.fn()) {
    renderWithProviders(<ShareChatDialog sessionId={SHARE_SESSION_ID} sessionTitle="My Chat Session" open onOpenChange={vi.fn()} onNotify={onNotify} />, { configContextValues: { identityServiceType: null } });
    return onNotify;
}

describe("ShareChatDialog", () => {
    beforeEach(() => {
        backend.reset();
        queryClient.clear();
        vi.clearAllMocks();
    });

    test("closes from the close button", async () => {
        const onOpenChange = vi.fn();
        renderWithProviders(<ShareChatDialog sessionId={SHARE_SESSION_ID} sessionTitle="My Chat Session" open onOpenChange={onOpenChange} />, { configContextValues: { identityServiceType: null } });
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(within(dialog).getByRole("button", { name: "Close" }));

        expect(onOpenChange).toHaveBeenCalledWith(false);
    });

    test("names the chat in the dialog title, explains what people see and shows a Sharing Link card with the copy button", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).getByRole("heading", { name: /^Share\s“My Chat Session”$/ })).toBeInTheDocument();
        expect(dialog).toHaveAccessibleDescription("Users will see a snapshot of the shared chat, including files and conversation history.");

        const card = await within(dialog).findByRole("region", { name: "Sharing Link" });

        expect(within(card).queryByText(`https://example.com/#/share/${SHARE_ID}`)).toBeNull();
        const copy = await within(card).findByRole("button", { name: "Copy Link" });
        await waitFor(() => expect(copy).toBeEnabled());
    });

    test("shows the Sharing Link card with Copy Link before the chat has a link, without a snapshot or preview", async () => {
        server.use(http.get("*/api/v1/share/link/:sessionId", () => new HttpResponse(null, { status: 404 })));
        renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });

        expect(await within(card).findByRole("button", { name: "Copy Link" })).toBeEnabled();
        expect(within(card).getByTestId("shareLinkStatus")).toHaveTextContent("Only you can open this link");
        expect(within(card).queryByTestId("shareSnapshotTime")).toBeNull();
        expect(within(card).queryByRole("button", { name: "Link Actions" })).toBeNull();
    });

    test("names no audience and keeps copy and general access off until the people with access have loaded", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => new Promise<never>(() => {})));
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await waitFor(() => expect(within(dialog).getByRole("button", { name: "Copy Link" })).toBeDisabled());
        expect(within(dialog).getByRole("combobox", { name: "General access" })).toBeDisabled();
        expect(within(dialog).queryByText(/can open this link|with the link can view/)).toBeNull();
    });

    test("says the people with access could not load and offers no audience or access change", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json({ message: "forbidden" }, { status: 403 })));
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        expect(await within(dialog).findByText("Couldn't load who has access to this chat. Close and reopen Share to try again.")).toBeInTheDocument();
        expect(within(dialog).getByRole("button", { name: "Copy Link" })).toBeDisabled();
        await userEvent.type(within(dialog).getByLabelText("User Emails"), "someone@example.com");
        expect(within(dialog).getByRole("button", { name: "Add" })).toBeDisabled();
        expect(within(dialog).queryByRole("combobox", { name: "General access" })).toBeNull();
        expect(within(dialog).queryByText(/can open this link|with the link can view/)).toBeNull();
        expect(onNotify).not.toHaveBeenCalled();
    });

    test("reports a failure to add people and keeps them pending", async () => {
        failWith("post", "*/api/v1/share/:shareId/users");
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "new@example.com{Enter}");

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't add people/), "warning"));
        expect(within(dialog).getByRole("button", { name: "Remove new@example.com" })).toBeInTheDocument();
    });

    test("adds a typed email as soon as Enter is pressed", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "enter@example.com{Enter}");

        await waitFor(() =>
            expect(
                within(dialog)
                    .getAllByTestId("share-row")
                    .map(row => row.textContent)
            ).toEqual(expect.arrayContaining([expect.stringMatching(/^enter@example\.com.*Viewer$/)]))
        );
    });

    test("tags emails on space and comma, then Enter adds them all", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const input = within(dialog).getByLabelText("User Emails");

        await userEvent.type(input, "one@example.com two@example.com,three@example.com");
        expect(within(dialog).getByRole("button", { name: "Remove one@example.com" })).toBeInTheDocument();
        expect(within(dialog).getByRole("button", { name: "Remove two@example.com" })).toBeInTheDocument();
        expect(input).toHaveValue("three@example.com");
        await userEvent.type(input, "{Enter}");

        await waitFor(() =>
            expect(
                within(dialog)
                    .getAllByTestId("share-row")
                    .map(row => row.textContent)
            ).toEqual(expect.arrayContaining([expect.stringMatching(/^one@example\.com.*Viewer$/), expect.stringMatching(/^two@example\.com.*Viewer$/), expect.stringMatching(/^three@example\.com.*Viewer$/)]))
        );
    });

    test("tags every email in pasted text and drops the rest", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const input = within(dialog).getByLabelText("User Emails");

        await userEvent.click(input);
        await userEvent.paste('Ann Lee <ann@example.com>, "bo@example.com" cy@example.com.');

        for (const email of ["ann@example.com", "bo@example.com", "cy@example.com"]) {
            expect(within(dialog).getByRole("button", { name: `Remove ${email}` })).toBeInTheDocument();
        }
        expect(input).toHaveValue("");
    });

    test("ignores the owner and existing invitees when adding people", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        const input = within(dialog).getByLabelText("User Emails");
        await userEvent.type(input, "viewer@example.com{Enter}");

        expect(within(dialog).getByRole("alert")).toHaveTextContent("viewer@example.com already has access.");
        expect(input).toHaveAttribute("aria-invalid", "true");
    });

    test.each([
        ["Enter", "{Enter}"],
        ["Add", ""],
    ])("%s with a valid and an invalid address adds nobody and names the invalid one", async (_name, submitKeys) => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const rowCount = within(dialog).getAllByTestId("share-row").length;

        await userEvent.type(within(dialog).getByLabelText("User Emails"), `a@b.co abdef${submitKeys}`);
        if (submitKeys === "") await userEvent.click(within(dialog).getByRole("button", { name: "Add" }));

        expect(within(dialog).getByRole("alert")).toHaveTextContent("“abdef” is not a valid email address.");
        expect(within(dialog).getAllByTestId("share-row")).toHaveLength(rowCount);
        expect(within(dialog).getByRole("button", { name: "Remove a@b.co" })).toBeInTheDocument();
    });

    test("shows an error on the people field when Add is clicked with no email, and clears it on typing", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const input = within(dialog).getByLabelText("User Emails");
        const addButton = within(dialog).getByRole("button", { name: "Add" });
        const rowCount = within(dialog).getAllByTestId("share-row").length;

        expect(input).not.toHaveAttribute("placeholder", expect.stringMatching(/./));
        expect(addButton).toBeEnabled();
        await userEvent.click(addButton);

        expect(within(dialog).getByRole("alert")).toHaveTextContent("Enter at least one email address.");
        expect(input).toHaveAttribute("aria-describedby", "share-add-people-error");
        expect(within(dialog).getAllByTestId("share-row")).toHaveLength(rowCount);

        await userEvent.type(input, "not-an-email");
        expect(within(dialog).queryByRole("alert")).toBeNull();
        await userEvent.click(addButton);
        expect(within(dialog).getByRole("alert")).toHaveTextContent("“not-an-email” is not a valid email address.");
    });

    test("keeps typing in the people field after adding someone", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "first@example.com{Enter}");
        await waitFor(() =>
            expect(
                within(dialog)
                    .getAllByTestId("share-row")
                    .some(row => row.textContent?.includes("first@example.com"))
            ).toBe(true)
        );

        await waitFor(() => expect(within(dialog).getByLabelText("User Emails")).toHaveFocus());
    });

    test("adds a typed email from the people search without pressing Enter", async () => {
        server.use(http.get("*/api/v1/people/search", () => HttpResponse.json({ data: [] })));
        renderWithProviders(<ShareChatDialog sessionId={SHARE_SESSION_ID} sessionTitle="My Chat Session" open onOpenChange={vi.fn()} />, { configContextValues: { identityServiceType: "noop" } });
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const addButton = within(dialog).getByRole("button", { name: "Add" });

        await userEvent.type(within(dialog).getByLabelText("User Emails"), "typed@example.com");
        expect(addButton).toBeEnabled();
        await userEvent.click(addButton);

        await waitFor(() =>
            expect(
                within(dialog)
                    .getAllByTestId("share-row")
                    .some(row => row.textContent?.includes("typed@example.com"))
            ).toBe(true)
        );
        expect(within(dialog).getByLabelText("User Emails")).toHaveValue("");
        expect(addButton).toBeEnabled();
        expect(within(dialog).queryByRole("alert")).toBeNull();
    });

    test("lets a pending email be dropped before adding", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await userEvent.type(within(dialog).getByLabelText("User Emails"), "drop@example.com ");

        await userEvent.click(within(dialog).getByRole("button", { name: "Remove drop@example.com" }));

        expect(within(dialog).queryByText("drop@example.com")).toBeNull();
    });

    test("reports a failure to remove a person", async () => {
        failWith("delete", "*/api/v1/share/:shareId/users");
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: "Actions for viewer@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove viewer@example.com?" })).getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't remove viewer@example.com/), "warning"));
    });

    test("removes a person from their actions menu only after confirming they lose their snapshot", async () => {
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        expect(within(dialog).queryByRole("button", { name: "Remove viewer@example.com" })).toBeNull();

        await userEvent.click(await within(dialog).findByRole("button", { name: "Actions for viewer@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove viewer@example.com?" });
        expect(confirm).toHaveTextContent("viewer@example.com currently sees a snapshot of this chat. If you add them again later, they'll see the snapshot from that time, which may include newer messages if you've continued the chat.");

        await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
        expect(backend.requests.removeUsers).not.toHaveBeenCalled();

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for viewer@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove viewer@example.com?" })).getByRole("button", { name: "Remove" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("viewer@example.com removed", "success"));
        expect(backend.requests.removeUsers).toHaveBeenCalledWith({ userEmails: ["viewer@example.com"] });
    });

    test("removes everyone at once from the header menu only after confirming", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com"), buildShareUser("other@example.com")]))));
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));

        await userEvent.click(within(within(dialog).getByTestId("peopleColumnHeaders")).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        const confirm = await screen.findByRole("dialog", { name: "Remove All Users?" });
        expect(confirm).toHaveTextContent("These 2 people currently see a snapshot of this chat. If you add them again later, they'll see the snapshot from that time, which may include newer messages if you've continued the chat.");
        await userEvent.click(within(confirm).getByRole("button", { name: "Cancel" }));
        expect(backend.requests.removeUsers).not.toHaveBeenCalled();

        await userEvent.click(within(within(dialog).getByTestId("peopleColumnHeaders")).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove All Users?" })).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("2 people removed", "success"));
        expect(backend.requests.removeUsers).toHaveBeenCalledWith({ userEmails: ["other@example.com", "viewer@example.com"] });
    });

    test.each([
        [
            "one viewer",
            [buildShareUser("viewer@example.com")],
            "viewer@example.com currently sees a snapshot of this chat. If you add them again later, they'll see the snapshot from that time, which may include newer messages if you've continued the chat.",
        ],
        ["one editor", [buildShareUser("editor@example.com", { accessLevel: "resource_editor" })], "editor@example.com currently sees this chat as it continues. If you add them again later, they'll see a snapshot from that time."],
        [
            "two editors",
            [buildShareUser("editor@example.com", { accessLevel: "resource_editor" }), buildShareUser("other@example.com", { accessLevel: "resource_editor" })],
            "These 2 people currently see this chat as it continues. If you add them again later, they'll see a snapshot from that time.",
        ],
        [
            "a viewer and an editor",
            [buildShareUser("viewer@example.com"), buildShareUser("editor@example.com", { accessLevel: "resource_editor" })],
            "These 2 people currently see this chat: viewers see a snapshot, and editors see it as it continues. If you add them again later, they'll see a snapshot from that time, which may include newer messages if you've continued the chat.",
        ],
    ])("warns about snapshots before removing everyone: %s", async (_name, users, want) => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse(users))));
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(users.length));

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));

        expect(await screen.findByRole("dialog", { name: "Remove All Users?" })).toHaveTextContent(want);
    });

    test("tells the owner that people removed from an organization-wide link can still open it", async () => {
        server.use(
            http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess: "organization" }))),
            http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com"), buildShareUser("other@example.com")])))
        );
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));
        const stillOpens = "Anyone in your organization can still open the link, so after you remove them they'll see the link's snapshot instead.";

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        const removeAll = await screen.findByRole("dialog", { name: "Remove All Users?" });
        expect(removeAll).toHaveTextContent(stillOpens);
        await userEvent.click(within(removeAll).getByRole("button", { name: "Cancel" }));

        await userEvent.click(within(within(dialog).getAllByTestId("share-row")[0]).getByRole("button", { name: /actions/i }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));
        expect(await screen.findByRole("dialog", { name: /^Remove .+\?$/ })).toHaveTextContent(stillOpens);
    });

    test("reports a failure to remove everyone", async () => {
        failWith("delete", "*/api/v1/share/:shareId/users");
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for all people" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove All Users" }));
        await userEvent.click(within(await screen.findByRole("dialog", { name: "Remove All Users?" })).getByRole("button", { name: "Remove All" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't remove everyone/), "warning"));
    });

    test("offers no link preview when only invited people can open the link", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");
        const card = within(dialog).getByRole("region", { name: "Sharing Link" });

        expect(within(card).queryByRole("button", { name: "Link Actions" })).toBeNull();
    });

    test("previews what the organization sees in a new tab from the link actions", async () => {
        server.use(http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess: "organization" }))));
        const open = vi.spyOn(globalThis, "open").mockReturnValue(null);
        renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });

        await userEvent.click(await within(card).findByRole("button", { name: "Link Actions" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Preview Chat" }));

        expect(open).toHaveBeenCalledWith(`https://example.com/#/share/${SHARE_ID}`, "_blank", "noopener,noreferrer");
        open.mockRestore();
    });

    test.each([
        ["nobody is invited", "invited" as const, true],
        ["the organization can open the link", "organization" as const, false],
    ])("offers Update Snapshot only when the link snapshot is behind, when %s", async (_name, generalAccess, nobodyInvited) => {
        let hasUnsharedMessages = false;
        server.use(http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess, hasUnsharedMessages }))));
        if (nobodyInvited) withNobodyInvited();
        renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });
        await within(card).findByTestId("shareSnapshotTime");
        expect(within(card).getByTestId("shareLinkStatus")).toHaveTextContent(nobodyInvited ? /^Only you can open this link\. It shows the chat as of .+[AP]M\.$/ : /^Anyone in your organization with the link sees the chat as of /);
        expect(within(card).queryByRole("button", { name: "Update Snapshot" })).toBeNull();

        hasUnsharedMessages = true;
        await queryClient.invalidateQueries();

        await userEvent.hover(await within(card).findByRole("button", { name: "Update Snapshot" }));
        expect(await screen.findByRole("tooltip")).toHaveTextContent("Update Snapshot");
    });

    test("shares new messages with one call that names no invitee", async () => {
        let hasUnsharedMessages = true;
        const snapshotBodies: string[] = [];
        server.use(
            http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ hasUnsharedMessages }))),
            http.post("*/api/v1/share/:shareId/updateSnapshot", async ({ request }) => {
                snapshotBodies.push(await request.text());
                hasUnsharedMessages = false;
                return HttpResponse.json({ snapshotTime: "2024-02-01T00:00:00.000Z" });
            })
        );
        withNobodyInvited();
        const onNotify = renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });

        await userEvent.click(await within(card).findByRole("button", { name: "Update Snapshot" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Snapshot updated", "success"));
        expect(snapshotBodies).toEqual([""]);
    });

    test("reports a failure to update the snapshot", async () => {
        server.use(http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ hasUnsharedMessages: true }))));
        failWith("post", "*/api/v1/share/:shareId/updateSnapshot");
        withNobodyInvited();
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: "Update Snapshot" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/Couldn't update the snapshot/), "warning"));
    });

    test("leaves the snapshot out of the Sharing Link card once someone is invited", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        expect(within(within(dialog).getByRole("region", { name: "Sharing Link" })).queryByTestId("shareSnapshotTime")).toBeNull();
        expect(within(dialog).getByText("Snapshot From")).toBeInTheDocument();
    });

    test("keeps the link snapshot in the Sharing Link card when the organization can open the link, even with people invited", async () => {
        server.use(http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess: "organization" }))));
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await waitFor(() => expect(within(dialog).getByTestId("shareLinkStatus")).toHaveTextContent(/^Anyone in your organization with the link sees the chat as of \w{3} \d.+[AP]M\. People you invited see their own snapshots\.$/));
        expect(within(dialog).getByText("Snapshot From")).toBeInTheDocument();
    });

    test("leaves invitees out of the organization status when nobody is invited", async () => {
        server.use(http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess: "organization" }))));
        withNobodyInvited();
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await waitFor(() => expect(within(dialog).getByTestId("shareLinkStatus")).toHaveTextContent(/^Anyone in your organization with the link sees the chat as of /));
        expect(within(dialog).getByTestId("shareLinkStatus")).toHaveTextContent(/[AP]M$/);
    });

    test("names the User, Snapshot From and Role columns", async () => {
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        expect(within(dialog).getByTestId("peopleColumnHeaders")).toHaveTextContent(/^UserSnapshot FromRole$/);
    });

    test("shows an existing editor as an Editor of the live chat, with no snapshot to update and no role to pick", async () => {
        server.use(
            http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("editor@example.com", { accessLevel: "resource_editor", hasUnsharedMessages: true }), buildShareUser("viewer@example.com")])))
        );
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));
        const [editorRow, viewerRow] = within(dialog).getAllByTestId("share-row");

        expect(within(editorRow).getByTestId("role")).toHaveTextContent(/^Editor$/);
        expect(within(editorRow).getByTestId("personDetail")).toHaveTextContent(/^Live chat$/);
        expect(within(editorRow).queryByRole("button", { name: /Update Snapshot/ })).toBeNull();
        expect(within(editorRow).queryByRole("combobox")).toBeNull();
        expect(within(viewerRow).getByTestId("role")).toHaveTextContent(/^Viewer$/);
    });

    test("refreshes which snapshots are behind when the owner comes back to the tab", async () => {
        let isBehind = true;
        server.use(
            http.get("*/api/v1/share/link/:sessionId", () => HttpResponse.json(buildShareLink({ generalAccess: "organization", hasUnsharedMessages: isBehind }))),
            http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com", { hasUnsharedMessages: isBehind })])))
        );
        renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });
        expect(await within(card).findByRole("button", { name: "Update Snapshot" })).toBeInTheDocument();
        expect(await screen.findByRole("button", { name: "Update Snapshot for viewer@example.com" })).toBeInTheDocument();

        isBehind = false;
        focusManager.setFocused(false);
        focusManager.setFocused(true);

        await waitFor(() => expect(within(card).queryByRole("button", { name: "Update Snapshot" })).toBeNull());
        await waitFor(() => expect(screen.queryByRole("button", { name: "Update Snapshot for viewer@example.com" })).toBeNull());
        focusManager.setFocused(undefined);
    });

    test("shows the full date and time of the link snapshot on hover", async () => {
        withNobodyInvited();
        renderOwnerDialog();
        const card = await screen.findByRole("region", { name: "Sharing Link" });

        await userEvent.hover(await within(card).findByTestId("shareSnapshotTime"));

        expect(await screen.findByRole("tooltip")).toHaveTextContent(formatFullSnapshotTime(buildShareLink().snapshotTime));
    });

    test("shows the full date and time of an invitee's snapshot on hover", async () => {
        const invitee = buildShareUser("viewer@example.com");
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([invitee]))));
        renderOwnerDialog();
        const row = await screen.findByTestId("share-row");

        await userEvent.hover(within(row).getByTestId("shareSnapshotTime"));

        expect(await screen.findByRole("tooltip")).toHaveTextContent(new RegExp(`^${formatFullSnapshotTime(invitee.addedAt)}$`));
    });

    test("updates one invitee's snapshot from their Snapshot From cell when it is behind", async () => {
        server.use(
            http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com", { hasUnsharedMessages: true }), buildShareUser("current@example.com", { hasUnsharedMessages: false })])))
        );
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findAllByTestId("share-row");

        expect(within(dialog).queryByRole("button", { name: "Update Snapshot for current@example.com" })).toBeNull();
        await userEvent.click(await within(dialog).findByRole("button", { name: "Update Snapshot for viewer@example.com" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith("Snapshot updated for viewer@example.com", "success"));
        expect(backend.requests.updateSnapshot).toHaveBeenCalledWith({ userEmail: "viewer@example.com" });
    });

    test("reports a failure to update one invitee's snapshot", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com", { hasUnsharedMessages: true })]))));
        failWith("post", "*/api/v1/share/:shareId/updateSnapshot");
        const onNotify = renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: "Update Snapshot for viewer@example.com" }));

        await waitFor(() => expect(onNotify).toHaveBeenCalledWith(expect.stringMatching(/^Couldn't update the snapshot for viewer@example\.com/), "warning"));
    });

    test("previews what one invitee sees in a new tab", async () => {
        const open = vi.spyOn(globalThis, "open").mockReturnValue(null);
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await within(dialog).findByTestId("share-row");

        await userEvent.click(within(dialog).getByRole("button", { name: "Actions for viewer@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Preview Chat" }));

        expect(open).toHaveBeenCalledWith(`https://example.com/#/share/${SHARE_ID}?viewer=invitee-viewer%40example.com`, "_blank", "noopener,noreferrer");
        open.mockRestore();
    });
});

describe("ShareChatDialog people list", () => {
    beforeEach(() => {
        backend.reset();
        queryClient.clear();
        vi.clearAllMocks();
    });

    test.each([
        ["the owner, matched by username in any case", { username: "OWNER@example.com" }, ["owner@example.com"]],
        ["nobody when no one is signed in", null, []],
    ])("marks only the signed-in user as (you): %s", async (_name, userInfo, wantYou) => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("viewer@example.com"), buildShareUser("other@example.com")]))));
        renderWithProviders(<ShareChatDialog sessionId={SHARE_SESSION_ID} sessionTitle="Chat" open onOpenChange={vi.fn()} />, { configContextValues: { identityServiceType: null }, authContextValues: { userInfo } });
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));

        const rows = [within(dialog).getByTestId("owner-row"), ...within(dialog).getAllByTestId("share-row")];
        const markedYou = rows.filter(row => row.textContent?.includes("(you)")).map(row => row.textContent?.replace(/\(you\).*/, ""));
        expect(markedYou).toEqual(wantYou);
    });

    test("tells the owner that removing an existing editor ends their view of the live chat", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("editor@example.com", { accessLevel: "resource_editor" })]))));
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");

        await userEvent.click(await within(dialog).findByRole("button", { name: "Actions for editor@example.com" }));
        await userEvent.click(await screen.findByRole("menuitem", { name: "Remove" }));

        expect(await screen.findByRole("dialog", { name: "Remove editor@example.com?" })).toHaveTextContent("editor@example.com currently sees this chat as it continues. If you add them again later, they'll see a snapshot from that time.");
    });

    test("names each person's role, Editor for an existing editor and Viewer for everyone else", async () => {
        server.use(http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(buildShareUsersResponse([buildShareUser("editor@example.com", { accessLevel: "resource_editor" }), buildShareUser("viewer@example.com")]))));
        renderOwnerDialog();
        const dialog = await screen.findByRole("dialog");
        await waitFor(() => expect(within(dialog).getAllByTestId("share-row")).toHaveLength(2));

        expect(
            within(dialog)
                .getAllByTestId("share-row")
                .map(row => within(row).getByTestId("role").textContent)
        ).toEqual(["Editor", "Viewer"]);
    });
});

describe("SharedChatShareControl", () => {
    beforeEach(() => {
        backend.reset();
        queryClient.clear();
    });

    test("shows no Share button to someone who does not own the chat", () => {
        renderWithProviders(<SharedChatShareControl chatTitle="Chat" />);

        expect(screen.queryByRole("button", { name: /Share/ })).toBeNull();
    });

    test("opens the owner dialog when the signed-in user owns the chat", async () => {
        renderWithProviders(<SharedChatShareControl chatTitle="Chat" ownedSessionId={SHARE_SESSION_ID} />, { configContextValues: { identityServiceType: null } });

        await userEvent.click(screen.getByRole("button", { name: /Share/ }));

        const dialog = await screen.findByRole("dialog");
        expect(await within(dialog).findByRole("button", { name: "Add" })).toBeInTheDocument();
    });
});
