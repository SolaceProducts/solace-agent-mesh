// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";
import { AlertTriangle, CopyPlus, MoreHorizontal, PanelLeftClose, PanelLeftOpen, Trash2 } from "lucide-react";

import { cn } from "@/utils/cnTailwind";

import { SearchInput } from "@/ui/search-input";
import { Tooltip, TooltipContent, TooltipTrigger } from "@/ui/tooltip";

import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/ui";

import { draftAddress, draftTitle, type RuleDraft } from "./eventRuleDraft";

interface EventRuleRailProps {
    drafts: RuleDraft[];
    selectedId: string | null;
    problems: Record<string, string>;
    readOnly: boolean;
    onSelect: (id: string) => void;
    onAdd: () => void;
    onClone: (id: string) => void;
    onRequestDelete: (id: string) => void;
}

const matchesSearch = (draft: RuleDraft, query: string): boolean => !query || draftTitle(draft).toLowerCase().includes(query) || draftAddress(draft).toLowerCase().includes(query);

export const EventRuleRail = ({ drafts, selectedId, problems, readOnly, onSelect, onAdd, onClone, onRequestDelete }: Readonly<EventRuleRailProps>) => {
    const [search, setSearch] = useState("");
    const [collapsed, setCollapsed] = useState(false);
    const [openMenuId, setOpenMenuId] = useState<string | null>(null);

    if (collapsed) {
        return (
            <div className="flex h-full w-12 shrink-0 flex-col items-center border-r bg-(--background-w10) py-3">
                <Button type="button" size="sm" variant="ghost" onClick={() => setCollapsed(false)} aria-label="Expand event rules panel" data-testid="expandEventRules">
                    <PanelLeftOpen className="size-4" />
                </Button>
            </div>
        );
    }

    const query = search.trim().toLowerCase();
    const rows = drafts.filter(draft => matchesSearch(draft, query));

    return (
        <aside className="flex h-full w-75 shrink-0 flex-col border-r bg-(--background-w10)" data-testid="eventRuleRail">
            <div className="flex h-10 items-center justify-between border-b">
                {readOnly ? (
                    <div className="ml-4 text-sm leading-5 font-medium">Event Rules</div>
                ) : (
                    <Button type="button" size="sm" variant="ghost" onClick={onAdd} className="ml-2 text-sm leading-5 text-(--primary-wMain)" data-testid="createEventRule">
                        Create Event Rule
                    </Button>
                )}
                <Button type="button" size="sm" variant="ghost" className="h-full w-10 rounded-none text-(--secondary-text-wMain)" onClick={() => setCollapsed(true)} aria-label="Collapse event rules panel" data-testid="collapseEventRules">
                    <PanelLeftClose className="size-4.5" />
                </Button>
            </div>
            <div className="border-b px-2 py-2">
                <SearchInput value={search} onChange={setSearch} placeholder="Search" className="max-w-none" testid="eventRuleSearch" />
            </div>
            <ul className="min-h-0 flex-1 divide-y overflow-y-auto overscroll-contain" data-testid="eventRuleList">
                {rows.length === 0 && <li className="px-3 py-4 text-center text-xs leading-4 text-(--secondary-text-wMain)">{drafts.length === 0 ? "No event rules configured" : "No event rules match your search."}</li>}
                {rows.map(draft => {
                    const title = draftTitle(draft);
                    const isSelected = draft.id === selectedId;
                    const problem = problems[draft.id];
                    return (
                        <li key={draft.id} data-testid="eventRuleItem" data-selected={isSelected} className={cn("group relative", isSelected ? "bg-(--secondary-w10)" : "bg-(--background-w10)")}>
                            <Button
                                type="button"
                                variant="ghost"
                                dense
                                onClick={() => onSelect(draft.id)}
                                aria-current={isSelected}
                                className="min-h-18 w-full items-start justify-start gap-2 rounded-none px-5 py-3 pr-10 text-left font-normal whitespace-normal focus-visible:ring-2 focus-visible:ring-(--primary-wMain) focus-visible:outline-none focus-visible:ring-inset"
                            >
                                <span className="min-w-0 flex-1">
                                    <span className="flex items-center gap-1.5">
                                        <span className="truncate text-sm leading-normal font-medium text-(--primary-wMain)">{title}</span>
                                        {problem && (
                                            <Tooltip>
                                                <TooltipTrigger asChild>
                                                    <span className="inline-flex shrink-0" data-testid="eventRuleProblem">
                                                        <AlertTriangle className="size-3.5 text-(--error-w100)" aria-label="This event rule has validation errors" />
                                                    </span>
                                                </TooltipTrigger>
                                                <TooltipContent>{problem}</TooltipContent>
                                            </Tooltip>
                                        )}
                                    </span>
                                    <span className="mt-1 block text-sm leading-normal font-normal break-all text-(--secondary-text-wMain)">{draftAddress(draft)}</span>
                                </span>
                            </Button>
                            {!readOnly && (
                                <div className="absolute top-3 right-2">
                                    <DropdownMenu open={openMenuId === draft.id} onOpenChange={open => setOpenMenuId(open ? draft.id : null)}>
                                        <DropdownMenuTrigger asChild>
                                            <Button type="button" size="sm" variant="ghost" className="size-7 p-0 text-(--secondary-text-wMain)" aria-label={`Actions for ${title}`}>
                                                <MoreHorizontal className="size-4" strokeWidth={2.5} />
                                            </Button>
                                        </DropdownMenuTrigger>
                                        <DropdownMenuContent align="end">
                                            <DropdownMenuItem onClick={() => onClone(draft.id)}>
                                                <CopyPlus className="mr-2 size-4" />
                                                Clone
                                            </DropdownMenuItem>
                                            <DropdownMenuItem disabled={drafts.length === 1} onClick={() => onRequestDelete(draft.id)}>
                                                <Trash2 className="mr-2 size-4" />
                                                Delete
                                            </DropdownMenuItem>
                                        </DropdownMenuContent>
                                    </DropdownMenu>
                                </div>
                            )}
                        </li>
                    );
                })}
            </ul>
        </aside>
    );
};
