// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React, { useRef } from "react";
import { CalendarDays, FolderInput, MoreHorizontal, PanelsTopLeft, Pencil, Share2, Sparkles, Trash2 } from "lucide-react";

import { type SessionAction, useUIModeContext } from "@/providers/contexts";

import type { Session } from "@/types";
import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/ui";
import { cn } from "@/utils";

export interface SessionActionMenuProps {
    session: Session;
    onRename: (session: Session) => void;
    onRenameWithAI: (session: Session) => void;
    onMove: (session: Session) => void;
    onDelete: (session: Session) => void;
    onGoToProject?: (session: Session) => void;
    onGoToSchedule?: (session: Session) => void;
    onShare?: (session: Session) => void;
    isRegeneratingTitle?: boolean;
    triggerClassName?: string;
}

type GoToItemsProps = Readonly<Pick<SessionActionMenuProps, "session" | "onGoToProject" | "onGoToSchedule"> & { allowedSessionActions: ReadonlyArray<SessionAction> }>;

function GoToItems({ session, onGoToProject, onGoToSchedule, allowedSessionActions }: GoToItemsProps) {
    const goToProject = allowedSessionActions.includes("goToProject") && session.project?.id ? onGoToProject : undefined;
    const goToSchedule = allowedSessionActions.includes("goToSchedule") && session.scheduledTaskId ? onGoToSchedule : undefined;
    if (!goToProject && !goToSchedule) {
        return null;
    }
    return (
        <>
            {goToProject && (
                <DropdownMenuItem
                    onClick={e => {
                        e.stopPropagation();
                        goToProject(session);
                    }}
                >
                    <PanelsTopLeft size={16} className="mr-2" />
                    Go to Project
                </DropdownMenuItem>
            )}
            {goToSchedule && (
                <DropdownMenuItem
                    onClick={e => {
                        e.stopPropagation();
                        goToSchedule(session);
                    }}
                >
                    <CalendarDays size={16} className="mr-2" />
                    Go to Schedule
                </DropdownMenuItem>
            )}
            <DropdownMenuSeparator />
        </>
    );
}

export const SessionActionMenu: React.FC<SessionActionMenuProps> = ({ session, onRename, onRenameWithAI, onMove, onDelete, onGoToProject, onGoToSchedule, onShare, isRegeneratingTitle = false, triggerClassName }) => {
    const { allowedSessionActions } = useUIModeContext();
    const showShare = allowedSessionActions.includes("share") && !!onShare;
    const renameChosenRef = useRef(false);

    const handleCloseAutoFocus = (event: Event) => {
        if (!renameChosenRef.current) return;
        renameChosenRef.current = false;
        event.preventDefault();
        onRename(session);
    };

    return (
        <DropdownMenu>
            <DropdownMenuTrigger asChild>
                <Button
                    variant="ghost"
                    size="sm"
                    aria-label="Session actions"
                    className={cn("h-8 w-8 p-0", triggerClassName)}
                    onClick={e => {
                        e.preventDefault();
                        e.stopPropagation();
                    }}
                    onKeyDown={e => {
                        if (e.key === "Enter" || e.key === " ") {
                            e.stopPropagation();
                        }
                    }}
                >
                    <MoreHorizontal size={16} />
                </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-max min-w-48" onCloseAutoFocus={handleCloseAutoFocus}>
                <GoToItems session={session} onGoToProject={onGoToProject} onGoToSchedule={onGoToSchedule} allowedSessionActions={allowedSessionActions} />
                {allowedSessionActions.includes("rename") && (
                    <DropdownMenuItem
                        onClick={e => {
                            e.stopPropagation();
                            renameChosenRef.current = true;
                        }}
                    >
                        <Pencil size={16} className="mr-2" />
                        Rename
                    </DropdownMenuItem>
                )}
                {allowedSessionActions.includes("renameWithAI") && (
                    <DropdownMenuItem
                        onClick={e => {
                            e.stopPropagation();
                            onRenameWithAI(session);
                        }}
                        disabled={isRegeneratingTitle}
                    >
                        <Sparkles size={16} className={cn("mr-2", isRegeneratingTitle && "animate-pulse")} />
                        Rename with AI
                    </DropdownMenuItem>
                )}
                {allowedSessionActions.includes("move") && (
                    <DropdownMenuItem
                        onClick={e => {
                            e.stopPropagation();
                            onMove(session);
                        }}
                    >
                        <FolderInput size={16} className="mr-2" />
                        Move to Project
                    </DropdownMenuItem>
                )}
                {showShare && (
                    <DropdownMenuItem
                        onClick={e => {
                            e.stopPropagation();
                            onShare?.(session);
                        }}
                    >
                        <Share2 size={16} className="mr-2" />
                        Share
                    </DropdownMenuItem>
                )}
                {allowedSessionActions.includes("delete") && (
                    <>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem
                            onClick={e => {
                                e.stopPropagation();
                                onDelete(session);
                            }}
                        >
                            <Trash2 size={16} className="mr-2" />
                            Delete
                        </DropdownMenuItem>
                    </>
                )}
            </DropdownMenuContent>
        </DropdownMenu>
    );
};
