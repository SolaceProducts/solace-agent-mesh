// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { http, type HttpHandler, HttpResponse } from "msw";
import { fn } from "storybook/test";

import type { SharedLinkUserInfo, ShareGeneralAccess, ShareLink } from "@/types/share";

import { buildShareLink, buildShareUser, buildShareUsersResponse, SHARE_NEXT_SNAPSHOT_TIME, SHARE_OWNER_EMAIL } from "@/testing/data";

interface ShareStoryState {
    link: ShareLink | null;
    users: SharedLinkUserInfo[];
    canManage: boolean;
}

export interface ShareStoryBackend {
    handlers: HttpHandler[];
    reset: () => void;
    requests: {
        create: ReturnType<typeof fn>;
        patch: ReturnType<typeof fn>;
        removeUsers: ReturnType<typeof fn>;
        addUsers: ReturnType<typeof fn>;
        updateSnapshot: ReturnType<typeof fn>;
        deleteLink: ReturnType<typeof fn>;
    };
}

export function createShareStoryBackend(initial: () => ShareStoryState): ShareStoryBackend {
    let state = initial();
    const requests = { create: fn(), patch: fn(), removeUsers: fn(), addUsers: fn(), updateSnapshot: fn(), deleteLink: fn() };
    const usersResponse = () => buildShareUsersResponse(state.users, state.link?.generalAccess ?? "invited", state.canManage);

    const handlers: HttpHandler[] = [
        http.get("*/api/v1/sessions/:sessionId", ({ params }) => HttpResponse.json({ id: params.sessionId, name: "My Chat Session", createdAt: "2024-01-01T00:00:00.000Z", updatedAt: "2024-01-03T00:00:00.000Z", ownerEmail: SHARE_OWNER_EMAIL })),
        http.get("*/api/v1/share/link/:sessionId", () => (state.link ? HttpResponse.json(state.link) : HttpResponse.json({ message: "not found" }, { status: 404 }))),
        http.get("*/api/v1/share/:shareId/users", () => HttpResponse.json(usersResponse())),
        http.post("*/api/v1/share/:shareId/users", async ({ request }) => {
            const body = (await request.json()) as { shares: Array<{ userEmail: string }> };
            requests.addUsers(body);
            const added = body.shares.map(s => buildShareUser(s.userEmail));
            state = { ...state, users: [...state.users, ...added] };
            return HttpResponse.json({ addedCount: added.length, users: added });
        }),
        http.delete("*/api/v1/share/:shareId/users", async ({ request }) => {
            const body = (await request.json()) as { userEmails: string[] };
            requests.removeUsers(body);
            state = { ...state, users: state.users.filter(u => !body.userEmails.includes(u.userEmail)) };
            return HttpResponse.json({ deletedCount: body.userEmails.length });
        }),
        http.post("*/api/v1/share/:shareId/updateSnapshot", async ({ request }) => {
            const text = await request.text();
            const body = text ? (JSON.parse(text) as { userEmail?: string }) : null;
            requests.updateSnapshot(body);
            state = body?.userEmail
                ? { ...state, users: state.users.map(u => (u.userEmail === body.userEmail ? { ...u, addedAt: SHARE_NEXT_SNAPSHOT_TIME, hasUnsharedMessages: false } : u)) }
                : { ...state, link: state.link ? { ...state.link, snapshotTime: SHARE_NEXT_SNAPSHOT_TIME, hasUnsharedMessages: false } : null };
            return HttpResponse.json({ snapshotTime: SHARE_NEXT_SNAPSHOT_TIME });
        }),
        http.post("*/api/v1/share/:sessionId", async ({ request }) => {
            const body = (await request.json()) as { generalAccess?: ShareGeneralAccess };
            requests.create(body);
            state = { ...state, link: state.link ?? buildShareLink({ generalAccess: body.generalAccess ?? "invited" }) };
            return HttpResponse.json(state.link);
        }),
        http.delete("*/api/v1/share/:shareId", ({ params }) => {
            requests.deleteLink(params.shareId);
            state = { ...state, link: null, users: [] };
            return HttpResponse.json({ success: true, message: "Share link deleted successfully" });
        }),
        http.patch("*/api/v1/share/:shareId", async ({ request }) => {
            const body = (await request.json()) as { generalAccess: ShareGeneralAccess };
            requests.patch(body);
            state = { ...state, link: state.link ? { ...state.link, generalAccess: body.generalAccess } : null };
            return HttpResponse.json(state.link);
        }),
    ];

    const reset = () => {
        state = initial();
        Object.values(requests).forEach(r => r.mockClear());
    };

    return { handlers, reset, requests };
}
