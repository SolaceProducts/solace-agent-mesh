// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import React, { useCallback, useEffect, useRef, useState } from "react";
import { Clock, User } from "lucide-react";

import { api } from "@/api/client";

import { getRecentMentions } from "@/utils/recentMentions";

import { Spinner } from "@/ui/spinner";

import type { PeopleSearchResponse, Person } from "@/types";

import { MentionOptionList } from "./MentionOptionList";
import { mentionOptionId } from "./mentionOptions";

interface MentionsCommandProps {
    isOpen: boolean;
    onClose: () => void;
    textAreaRef: React.RefObject<HTMLDivElement | HTMLTextAreaElement | null>;
    onPersonSelect: (person: Person) => void;
    searchQuery: string;
    listboxId: string;
    onActiveOptionChange?: (optionId: string | undefined) => void;
}

const POPUP_WIDTH = 400;
const MAX_POPUP_HEIGHT = 300;
const POPUP_CURSOR_GAP = 8;
const POPUP_VIEWPORT_MARGIN = 16;

interface PopupPosition {
    left: number;
    maxHeight: number;
    top?: number;
    bottom?: number;
}

function computePopupPosition(cursor: DOMRect, viewportWidth: number, viewportHeight: number): PopupPosition {
    const spaceBelow = viewportHeight - cursor.bottom;
    const spaceAbove = cursor.top;
    const fitsRightOfCursor = viewportWidth - cursor.left >= POPUP_WIDTH;
    const left = Math.max(POPUP_VIEWPORT_MARGIN, fitsRightOfCursor ? cursor.left : viewportWidth - POPUP_WIDTH - POPUP_VIEWPORT_MARGIN);

    if (spaceBelow >= MAX_POPUP_HEIGHT || spaceBelow > spaceAbove) {
        return { left, maxHeight: MAX_POPUP_HEIGHT, top: Math.max(POPUP_VIEWPORT_MARGIN, cursor.bottom + POPUP_CURSOR_GAP) };
    }

    const roomAbove = cursor.top - POPUP_CURSOR_GAP - POPUP_VIEWPORT_MARGIN;
    return { left, maxHeight: Math.max(0, Math.min(MAX_POPUP_HEIGHT, roomAbove)), bottom: viewportHeight - cursor.top + POPUP_CURSOR_GAP };
}

interface MentionStatusState {
    isOpen: boolean;
    isBusy: boolean;
    showingRecent: boolean;
    recentCount: number;
    peopleCount: number;
    searchQuery: string;
}

const NO_RECENT_MENTIONS_MESSAGE = "No recent mentions. Start typing to search...";

function noPeopleFoundMessage(searchQuery: string): string {
    return `No people found matching "${searchQuery}"`;
}

function countLabel(count: number, singular: string, plural: string): string {
    const noun = count === 1 ? singular : plural;
    return `${count} ${noun}`;
}

function mentionStatusMessage({ isOpen, isBusy, showingRecent, recentCount, peopleCount, searchQuery }: MentionStatusState): string {
    if (!isOpen) return "";
    if (isBusy) return "Searching people";
    if (showingRecent) {
        if (recentCount === 0) return NO_RECENT_MENTIONS_MESSAGE;
        return countLabel(recentCount, "recent mention", "recent mentions");
    }
    if (peopleCount === 0) return noPeopleFoundMessage(searchQuery);
    return `${countLabel(peopleCount, "person", "people")} found`;
}

function visibleOptionCount(isBusy: boolean, showingRecent: boolean, recentCount: number, peopleCount: number): number {
    if (isBusy) return 0;
    return showingRecent ? recentCount : peopleCount;
}

export const MentionsCommand: React.FC<MentionsCommandProps> = ({ isOpen, onClose, textAreaRef, onPersonSelect, searchQuery, listboxId, onActiveOptionChange }) => {
    const [activeIndex, setActiveIndex] = useState(0);
    const [people, setPeople] = useState<Person[]>([]);
    const [recentMentions, setRecentMentions] = useState<Person[]>([]);
    const [isLoading, setIsLoading] = useState(false);
    const [completedQuery, setCompletedQuery] = useState<string | null>(null);
    const [isKeyboardMode, setIsKeyboardMode] = useState(false);
    const [showingRecent, setShowingRecent] = useState(false);
    const [popupPosition, setPopupPosition] = useState<PopupPosition | null>(null);

    const popoverRef = useRef<HTMLDivElement>(null);
    const backdropRef = useRef<HTMLDivElement>(null);
    const prevPeopleCountRef = useRef<number>(0);

    useEffect(() => {
        if (isOpen && textAreaRef.current) {
            const selection = window.getSelection();
            if (selection && selection.rangeCount > 0) {
                const cursor = selection.getRangeAt(0).getBoundingClientRect();
                setPopupPosition(computePopupPosition(cursor, window.innerWidth, window.innerHeight));
            }
        }
    }, [isOpen, textAreaRef]);

    useEffect(() => {
        if (isOpen) {
            const recent = getRecentMentions();
            setRecentMentions(recent);
        }
    }, [isOpen]);

    useEffect(() => {
        if (!isOpen) return;

        if (searchQuery.length === 0) {
            setPeople([]);
            setCompletedQuery(null);
            setShowingRecent(true);
            setIsLoading(false);
            return;
        }

        setShowingRecent(false);

        let superseded = false;

        const fetchPeople = async () => {
            setIsLoading(true);
            let results: Person[] = [];
            try {
                const data: PeopleSearchResponse = await api.webui.get(`/api/v1/people/search?q=${encodeURIComponent(searchQuery.trim())}&pageSize=10`);
                results = data.data || [];
            } catch (error) {
                console.error("Failed to fetch people:", error);
            }
            if (superseded) return;
            setPeople(results);
            setCompletedQuery(searchQuery);
            setIsLoading(false);
        };

        const timeoutId = setTimeout(fetchPeople, 200);
        return () => {
            superseded = true;
            clearTimeout(timeoutId);
        };
    }, [isOpen, searchQuery]);

    const handlePersonSelect = useCallback(
        (person: Person) => {
            onPersonSelect(person);
            onClose();
        },
        [onPersonSelect, onClose]
    );

    useEffect(() => {
        if (!isOpen) return;

        const handleKeyDown = (e: KeyboardEvent) => {
            const currentList = showingRecent ? recentMentions : people;

            if (e.key === "Escape") {
                e.preventDefault();
                e.stopPropagation();
                onClose();
                textAreaRef.current?.focus();
            } else if (e.key === "ArrowDown") {
                e.preventDefault();
                setIsKeyboardMode(true);
                setActiveIndex(prev => Math.max(0, Math.min(prev + 1, currentList.length - 1)));
            } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setIsKeyboardMode(true);
                setActiveIndex(prev => Math.max(prev - 1, 0));
            } else if (e.key === "Enter" || e.key === "Tab") {
                if (currentList.length > 0 && currentList[activeIndex]) {
                    e.preventDefault();
                    handlePersonSelect(currentList[activeIndex]);
                }
            }
        };

        window.addEventListener("keydown", handleKeyDown);
        return () => window.removeEventListener("keydown", handleKeyDown);
    }, [isOpen, people, recentMentions, showingRecent, activeIndex, handlePersonSelect, onClose, textAreaRef]);

    useEffect(() => {
        setActiveIndex(0);
    }, [isOpen, showingRecent]);

    useEffect(() => {
        if (!showingRecent && people.length > 0 && people.length !== prevPeopleCountRef.current) {
            setActiveIndex(0);
            prevPeopleCountRef.current = people.length;
        }
    }, [people, showingRecent]);

    const isSearchPending = !showingRecent && completedQuery !== searchQuery && people.length === 0;
    const isBusy = isLoading || isSearchPending;
    const visibleCount = visibleOptionCount(isBusy, showingRecent, recentMentions.length, people.length);
    const statusMessage = mentionStatusMessage({ isOpen, isBusy, showingRecent, recentCount: recentMentions.length, peopleCount: people.length, searchQuery });
    const activeOptionId = isOpen && popupPosition && activeIndex >= 0 && activeIndex < visibleCount ? mentionOptionId(listboxId, activeIndex) : undefined;

    useEffect(() => {
        onActiveOptionChange?.(activeOptionId);
    }, [activeOptionId, onActiveOptionChange]);

    useEffect(() => {
        if (!activeOptionId) return;
        const activeElement = document.getElementById(activeOptionId);
        if (activeElement) {
            activeElement.scrollIntoView({ behavior: "smooth", block: "nearest" });
        }
    }, [activeOptionId]);

    const handleOptionHover = (index: number) => {
        setIsKeyboardMode(false);
        setActiveIndex(index);
    };

    const renderEmptyState = (message: string) => (
        <div className="flex flex-col items-center justify-center gap-4 p-8 text-center" aria-hidden="true">
            <p className="text-sm text-(--secondary-text-wMain)">{message}</p>
        </div>
    );

    const renderContent = () => {
        if (isBusy) {
            return (
                <div className="flex items-center justify-center p-8">
                    <Spinner className="size-6" variant="secondary" />
                </div>
            );
        }
        const list = showingRecent ? recentMentions : people;
        if (list.length === 0) {
            return renderEmptyState(showingRecent ? NO_RECENT_MENTIONS_MESSAGE : noPeopleFoundMessage(searchQuery));
        }
        return (
            <MentionOptionList
                listboxId={listboxId}
                label={showingRecent ? "Recent mentions" : "People"}
                people={list}
                icon={showingRecent ? Clock : User}
                activeIndex={activeIndex}
                isKeyboardMode={isKeyboardMode}
                onSelect={handlePersonSelect}
                onHover={handleOptionHover}
            />
        );
    };

    const liveRegion = (
        <output aria-live="polite" className="sr-only" data-testid="mentionsStatus">
            {statusMessage}
        </output>
    );

    if (!isOpen || !popupPosition) return liveRegion;

    return (
        <>
            {liveRegion}
            <div ref={backdropRef} className="fixed inset-0 z-40 bg-transparent" role="presentation" onClick={onClose} />

            <div
                className="fixed z-50 w-[400px]"
                data-testid="mentionsPopover"
                style={{
                    top: popupPosition.top,
                    bottom: popupPosition.bottom,
                    left: popupPosition.left,
                }}
            >
                <div ref={popoverRef} className="flex flex-col rounded-lg border bg-(--background-w10) shadow-lg" style={{ maxHeight: popupPosition.maxHeight }}>
                    <div className="min-h-0 flex-1 overflow-y-auto">{renderContent()}</div>
                </div>
            </div>
        </>
    );
};
