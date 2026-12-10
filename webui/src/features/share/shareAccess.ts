// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

export const VIEWER_ROLE = "Viewer";
export const EDITOR_ROLE = "Editor";
export const EDITOR_ACCESS_LEVEL = "resource_editor";
export const LIVE_CHAT_DETAIL = "Live chat";

export function isChatEditor(accessLevel: string | undefined): boolean {
    return accessLevel === EDITOR_ACCESS_LEVEL;
}

export function chatRoleLabel(accessLevel: string | undefined): string {
    return isChatEditor(accessLevel) ? EDITOR_ROLE : VIEWER_ROLE;
}
export const SHARE_CHAT_DESCRIPTION = "Users will see a snapshot of the shared chat, including files and conversation history.";
export const SNAPSHOT_FROM_HEADER = "Snapshot From";
export const ORGANIZATION_SNAPSHOT_STATUS = "Anyone in your organization with the link sees the chat as of";
export const INVITEES_OWN_SNAPSHOTS_STATUS = "People you invited see their own snapshots";
export const PRIVATE_SNAPSHOT_STATUS = "Only you can open this link. It shows the chat as of";
export const PREVIEW_CHAT_LABEL = "Preview Chat";
export const UPDATE_SNAPSHOT_LABEL = "Update Snapshot";
export const SHARE_UNAVAILABLE_TITLE = "Shared session not found";
export const SHARE_UNAVAILABLE_MESSAGE = "The shared session either doesn’t exist or you don’t have permission to access it.";
