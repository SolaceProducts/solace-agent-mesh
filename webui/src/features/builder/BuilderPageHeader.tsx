// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useMemo } from "react";
import { MessageCircle, Workflow } from "lucide-react";
import { useNavigate } from "react-router-dom";

import { useSessionDetail } from "@/api/sessions";

import { useChatContext } from "@/providers/contexts";

import { BUILDER_PATH } from "@/utils/chatRoutes";

import { Button } from "@/ui/button";
import { LifecycleBadge } from "@/ui/lifecycleBadge";

import { SessionHeader, useSessionHeaderActions } from "@/features/chat/sessionHeader";
import { SessionShareButton } from "@/features/share/SessionShareButton";

import { NewSessionButton } from "@/common";
import type { Session } from "@/types";

import { buildTitle } from "./buildTitle";
import type { CanvasViewToggle } from "./hooks/useBuilderSplitLayout";
import type { BuilderPageState } from "./useBuilderPageState";

const NEW_BUILD_TOOLTIP = "New Quick Build";

interface BuilderPageHeaderProps {
    state: BuilderPageState;
    canvasViewToggle?: CanvasViewToggle | null;
}

export function BuilderPageHeader({ state, canvasViewToggle = null }: Readonly<BuilderPageHeaderProps>) {
    const { handleNewSession, sessionId } = useChatContext();
    const navigate = useNavigate();
    const startNewBuild = useCallback(async () => {
        navigate(BUILDER_PATH, { replace: !sessionId });
        await handleNewSession();
    }, [navigate, handleNewSession, sessionId]);
    const { data: storedSession } = useSessionDetail(sessionId ?? "");
    const title = buildTitle(storedSession?.name, state.rootName);
    const project = storedSession?.project ?? null;

    const headerSession = useMemo<Session | null>(() => (sessionId ? { id: sessionId, name: storedSession?.name ?? null, createdAt: "", updatedAt: "", project } : null), [sessionId, storedSession?.name, project]);
    const actions = useSessionHeaderActions(headerSession);

    const buttons = [<SessionShareButton key="share" sessionId={sessionId || null} sessionTitle={title} />];
    if (canvasViewToggle) buttons.push(<CanvasViewToggleButton key="canvas-view" toggle={canvasViewToggle} />);

    return (
        <SessionHeader
            title={title}
            rename={actions.rename}
            project={project}
            badges={<LifecycleBadge>EXPERIMENTAL</LifecycleBadge>}
            leadingAction={<NewSessionButton data-testid="newQuickBuild" tooltip={NEW_BUILD_TOOLTIP} onClick={startNewBuild} />}
            buttons={buttons}
            menu={actions.menu}
        />
    );
}

function CanvasViewToggleButton({ toggle }: Readonly<{ toggle: CanvasViewToggle }>) {
    return (
        <Button variant="outline" size="sm" onClick={toggle.onToggle} className="shrink-0 gap-2">
            {toggle.showingCanvas ? (
                <>
                    <MessageCircle className="size-4" />
                    Back to chat
                </>
            ) : (
                <>
                    <Workflow className="size-4" />
                    View diagram
                </>
            )}
        </Button>
    );
}
