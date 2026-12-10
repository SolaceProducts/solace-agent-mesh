// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, test, vi } from "vitest";

import { type ChatMessageData, ChatMessageDataContext } from "@/providers/contexts/ChatMessageDataContext";

import type { Citation } from "@/utils/citations";

import { useCitationClick } from "./useCitationClick";

const citation = (filename?: string): Citation => ({
    marker: "[1]",
    type: "document",
    sourceId: 1,
    position: 0,
    citationId: "s1r1",
    source: filename ? ({ filename } as Citation["source"]) : undefined,
});

function withChatMessageData() {
    const data = {
        setTaskIdInSidePanel: vi.fn(),
        setExpandedDocumentFilename: vi.fn(),
        openSidePanelTab: vi.fn(),
    };
    const wrapper = ({ children }: { children: ReactNode }) => <ChatMessageDataContext.Provider value={data as unknown as ChatMessageData}>{children}</ChatMessageDataContext.Provider>;
    return { data, wrapper };
}

describe("useCitationClick", () => {
    test("opens the sources panel on the cited document for the task", () => {
        const { data, wrapper } = withChatMessageData();
        const { result } = renderHook(() => useCitationClick("task-1"), { wrapper });

        result.current(citation("notes.md"));

        expect(data.setTaskIdInSidePanel).toHaveBeenCalledWith("task-1");
        expect(data.setExpandedDocumentFilename).toHaveBeenCalledWith("notes.md");
        expect(data.openSidePanelTab).toHaveBeenCalledWith("rag");
    });

    test("opens the sources panel without expanding a document when the citation names none", () => {
        const { data, wrapper } = withChatMessageData();
        const { result } = renderHook(() => useCitationClick("task-1"), { wrapper });

        result.current(citation());

        expect(data.setExpandedDocumentFilename).not.toHaveBeenCalled();
        expect(data.openSidePanelTab).toHaveBeenCalledWith("rag");
    });

    test("does nothing without a task", () => {
        const { data, wrapper } = withChatMessageData();
        const { result } = renderHook(() => useCitationClick(undefined), { wrapper });

        result.current(citation("notes.md"));

        expect(data.setTaskIdInSidePanel).not.toHaveBeenCalled();
        expect(data.openSidePanelTab).not.toHaveBeenCalled();
    });

    test("does nothing outside a chat message provider", () => {
        const { result } = renderHook(() => useCitationClick("task-1"));

        expect(() => result.current(citation("notes.md"))).not.toThrow();
    });

    test("keeps the same handler when other chat message data changes", () => {
        const { data } = withChatMessageData();
        let value = { ...data, messages: [] } as unknown as ChatMessageData;
        const wrapper = ({ children }: { children: ReactNode }) => <ChatMessageDataContext.Provider value={value}>{children}</ChatMessageDataContext.Provider>;
        const { result, rerender } = renderHook(() => useCitationClick("task-1"), { wrapper });
        const first = result.current;

        value = { ...data, messages: [{}] } as unknown as ChatMessageData;
        rerender();

        expect(result.current).toBe(first);
    });
});
