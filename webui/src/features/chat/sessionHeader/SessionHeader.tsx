// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { ReactNode, RefObject } from "react";

import { useUIModeContext } from "@/providers/contexts";

import { Header } from "@/common";
import { useIsSchedulerEnabled } from "@/hooks";
import { Input, Tooltip, TooltipContent, TooltipTrigger } from "@/ui";
import { cn } from "@/utils";

import { ProjectBadge } from "../file/ProjectBadge";
import { SessionActionMenu, type SessionActionMenuProps } from "../recentChats/SessionActionMenu";

import { ScheduleBadge } from "./ScheduleBadge";

export interface SessionTitleRename {
    value: string;
    inputRef: RefObject<HTMLInputElement | null>;
    onChange: (value: string) => void;
    onCommit: () => void;
    onCancel: () => void;
}

export interface SessionHeaderProject {
    id?: string | null;
    name?: string | null;
}

export interface SessionHeaderSchedule {
    id?: string | null;
    name?: string | null;
}

export interface SessionHeaderProps {
    title: string;
    titleClassName?: string;
    rename?: SessionTitleRename | null;
    project?: SessionHeaderProject | null;
    schedule?: SessionHeaderSchedule | null;
    badges?: ReactNode;
    leadingAction?: ReactNode;
    buttons?: ReactNode[];
    menu?: SessionActionMenuProps | null;
    titleAsHeading?: boolean;
    showMobileNav?: boolean;
}

function SessionTitleInput({ value, inputRef, onChange, onCommit, onCancel }: Readonly<SessionTitleRename>) {
    return (
        <Input
            ref={inputRef}
            type="text"
            aria-label="Session name"
            value={value}
            onChange={e => onChange(e.target.value)}
            onKeyDown={e => {
                if (e.key === "Enter") {
                    e.preventDefault();
                    onCommit();
                } else if (e.key === "Escape") {
                    e.preventDefault();
                    onCancel();
                }
            }}
            onBlur={onCommit}
            className="font-inherit h-auto min-w-0 flex-1 rounded-none border-0 bg-transparent p-0 text-xl text-inherit shadow-none md:text-xl"
        />
    );
}

function SessionTitleText({ title, className }: Readonly<{ title: string; className?: string }>) {
    return (
        <Tooltip delayDuration={300}>
            <TooltipTrigger className={cn("font-inherit min-w-0 cursor-default truncate border-0 bg-transparent p-0 text-left text-inherit transition-opacity duration-300 hover:bg-transparent", className)}>{title}</TooltipTrigger>
            <TooltipContent side="bottom">
                <p>{title}</p>
            </TooltipContent>
        </Tooltip>
    );
}

const HEADER_CHIP_CLASS = "max-w-90 sm:max-w-90";

function HeaderProjectChip({ id, name }: Readonly<{ id?: string | null; name: string }>) {
    const { allowedSessionActions } = useUIModeContext();
    const canGoToProject = allowedSessionActions.includes("goToProject");
    return <ProjectBadge text={name} projectId={canGoToProject ? id : null} className={HEADER_CHIP_CLASS} />;
}

function HeaderScheduleChip({ id, name }: Readonly<{ id: string; name?: string | null }>) {
    const { allowedSessionActions } = useUIModeContext();
    const schedulerEnabled = useIsSchedulerEnabled();
    const canGoToSchedule = schedulerEnabled && allowedSessionActions.includes("goToSchedule");
    return <ScheduleBadge text={name} scheduledTaskId={id} interactive={canGoToSchedule} className={HEADER_CHIP_CLASS} />;
}

function SessionTitle({ title, className, rename, asHeading }: Readonly<{ title: string; className?: string; rename?: SessionTitleRename | null; asHeading: boolean }>) {
    if (rename) return <SessionTitleInput {...rename} />;
    const text = <SessionTitleText title={title} className={className} />;
    if (asHeading) return <h1 className="min-w-0 font-normal">{text}</h1>;
    return text;
}

export function SessionHeader({ title, titleClassName, rename, project, schedule, badges, leadingAction, buttons = [], menu, titleAsHeading = false, showMobileNav }: Readonly<SessionHeaderProps>) {
    const allButtons = menu ? [...buttons, <SessionActionMenu key="session-action-menu" {...menu} />] : buttons;
    return (
        <Header
            title={
                <div className={cn("flex min-w-0 items-center gap-3", rename && "w-full")}>
                    <SessionTitle title={title} className={titleClassName} rename={rename} asHeading={titleAsHeading} />
                    {project?.name && <HeaderProjectChip id={project.id} name={project.name} />}
                    {schedule?.id && <HeaderScheduleChip id={schedule.id} name={schedule.name} />}
                    {badges}
                </div>
            }
            leadingAction={leadingAction}
            buttons={allButtons.length > 0 ? allButtons : undefined}
            showMobileNav={showMobileNav}
            fillTitle
        />
    );
}
