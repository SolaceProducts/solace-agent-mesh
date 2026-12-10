// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React from "react";
import type { LucideIcon } from "lucide-react";

import type { Person } from "@/types";
import { cn } from "@/utils";

import { mentionOptionId } from "./mentionOptions";

interface MentionOptionListProps {
    listboxId: string;
    label: string;
    people: Person[];
    icon: LucideIcon;
    activeIndex: number;
    isKeyboardMode: boolean;
    onSelect: (person: Person) => void;
    onHover: (index: number) => void;
}

function isSelectKey(key: string): boolean {
    return key === "Enter" || key === " ";
}

export const MentionOptionList: React.FC<MentionOptionListProps> = ({ listboxId, label, people, icon: Icon, activeIndex, isKeyboardMode, onSelect, onHover }) => (
    <div className="flex flex-col p-2" id={listboxId} role="listbox" aria-label={label}>
        {people.map((person, index) => {
            const isActive = index === activeIndex;
            return (
                <div
                    key={person.id}
                    id={mentionOptionId(listboxId, index)}
                    role="option"
                    tabIndex={-1}
                    aria-selected={isActive}
                    onClick={() => onSelect(person)}
                    onKeyDown={event => {
                        if (isSelectKey(event.key)) {
                            event.preventDefault();
                            onSelect(person);
                        }
                    }}
                    onMouseEnter={() => onHover(index)}
                    className={cn("w-full cursor-pointer rounded-md p-3 text-left transition-colors", isActive && "bg-(--secondary-w40)", !isActive && !isKeyboardMode && "hover:bg-(--secondary-w40)")}
                >
                    <div className="flex items-start gap-3">
                        <Icon className="mt-0.5 size-4 flex-shrink-0 text-(--secondary-text-wMain)" />
                        <div className="min-w-0 flex-1">
                            <div className="flex flex-wrap items-center gap-2">
                                <span className="text-sm font-medium">{person.displayName}</span>
                                {person.jobTitle && <span className="rounded bg-(--secondary-w10) px-1.5 py-0.5 text-xs text-(--secondary-text-wMain)">{person.jobTitle}</span>}
                            </div>
                            <p className="mt-1 text-xs text-(--secondary-text-wMain)">{person.workEmail}</p>
                        </div>
                    </div>
                </div>
            );
        })}
    </div>
);
