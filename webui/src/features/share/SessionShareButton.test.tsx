// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { setupServer } from "msw/node";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, test, vi } from "vitest";

import { queryClient } from "@/providers/query/QueryClient";

import type { SharedLinkUserInfo, ShareLink } from "@/types/share";

import { buildShareLink, buildShareUser, SHARE_SESSION_ID } from "@/testing/data";
import { renderWithProviders } from "@/testing/helpers/renderWithProviders";

import { SessionShareButton } from "./SessionShareButton";
import { createShareStoryBackend } from "./shareStoryBackend";

const sharing = { link: null as ShareLink | null, users: [] as SharedLinkUserInfo[] };
const backend = createShareStoryBackend(() => ({ link: sharing.link, users: sharing.users, canManage: true }));
const server = setupServer(...backend.handlers);

beforeAll(() => server.listen({ onUnhandledFrame: "bypass" }));
afterEach(() => server.resetHandlers());
afterAll(() => server.close());

const sharingOn = { featureFlags: { chat_sharing: true }, configContextValues: { identityServiceType: "noop", persistenceEnabled: true } };

function setSharing(link: ShareLink | null, users: SharedLinkUserInfo[] = []) {
    sharing.link = link;
    sharing.users = users;
    backend.reset();
}

describe("SessionShareButton", () => {
    beforeEach(() => {
        queryClient.clear();
        setSharing(null);
    });

    test.each([
        { name: "a chat nobody can see", link: null, users: [], hint: "Only you can see this chat. Share it" },
        { name: "a link with nobody invited", link: buildShareLink({ generalAccess: "invited" }), users: [], hint: "Only you can see this chat. Share it" },
        { name: "a chat shared with the organization", link: buildShareLink({ generalAccess: "organization" }), users: [], hint: "Anyone in your organization can view. Manage sharing" },
        { name: "a chat shared with specific people", link: buildShareLink({ generalAccess: "invited" }), users: [buildShareUser("viewer@example.com")], hint: "Shared with specific people. Manage sharing" },
    ])('keeps the Share label with hint "$hint" for $name', async ({ link, users, hint }) => {
        setSharing(link, users);

        renderWithProviders(<SessionShareButton sessionId={SHARE_SESSION_ID} sessionTitle="Weather build" />, sharingOn);

        expect(await screen.findByTitle(hint)).toHaveTextContent("Share");
    });

    test("opens the share dialog for the session with its title", async () => {
        const opened = vi.fn();
        const listener = (event: Event) => opened((event as CustomEvent).detail.session);
        globalThis.addEventListener("open-share-session-dialog", listener);

        renderWithProviders(<SessionShareButton sessionId={SHARE_SESSION_ID} sessionTitle="Weather build" />, sharingOn);
        await userEvent.click(await screen.findByRole("button", { name: "Share" }));

        globalThis.removeEventListener("open-share-session-dialog", listener);
        expect(opened).toHaveBeenCalledWith({ id: SHARE_SESSION_ID, name: "Weather build", createdAt: "", updatedAt: "" });
    });

    test.each([
        { name: "sharing is off", sessionId: SHARE_SESSION_ID, options: { featureFlags: { chat_sharing: false }, configContextValues: sharingOn.configContextValues } },
        { name: "there is no session yet", sessionId: null, options: sharingOn },
    ])("shows nothing when $name", ({ sessionId, options }) => {
        renderWithProviders(<SessionShareButton sessionId={sessionId} sessionTitle="Weather build" />, options);

        expect(screen.queryByRole("button")).not.toBeInTheDocument();
    });
});
