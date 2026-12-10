// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useMemo } from "react";

import type { Session } from "@/types";

import { useSessionActions } from "../hooks/useSessionActions";
import type { SessionActionMenuProps } from "../recentChats/SessionActionMenu";

import type { SessionTitleRename } from "./SessionHeader";

export interface SessionHeaderActions {
    rename: SessionTitleRename | null;
    menu: SessionActionMenuProps | null;
    share: () => void;
}

export function useSessionHeaderActions(session: Session | null): SessionHeaderActions {
    const { editingSessionId, editingSessionName, setEditingSessionName, inputRef, beginRename, commitRename, cancelRename, renameWithAI, regeneratingTitleForSession, move, remove, goToProject, goToSchedule, share } = useSessionActions();

    return useMemo(() => {
        if (!session?.id) return { rename: null, menu: null, share: () => {} };
        const isRenaming = editingSessionId === session.id;
        return {
            rename: isRenaming ? { value: editingSessionName, inputRef, onChange: setEditingSessionName, onCommit: commitRename, onCancel: cancelRename } : null,
            menu: {
                session,
                onRename: beginRename,
                onRenameWithAI: renameWithAI,
                onMove: move,
                onDelete: remove,
                onGoToProject: goToProject,
                onGoToSchedule: goToSchedule,
                isRegeneratingTitle: regeneratingTitleForSession === session.id,
            },
            share: () => share(session),
        };
    }, [session, editingSessionId, editingSessionName, inputRef, setEditingSessionName, commitRename, cancelRename, beginRename, renameWithAI, move, remove, goToProject, goToSchedule, regeneratingTitleForSession, share]);
}
