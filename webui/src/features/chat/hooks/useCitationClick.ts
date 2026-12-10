// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useCallback, useContext } from "react";

import { ChatMessageDataContext } from "@/providers/contexts/ChatMessageDataContext";

import type { Citation } from "@/utils/citations";

export function useCitationClick(taskId?: string) {
    const chatMessageData = useContext(ChatMessageDataContext);
    const setTaskIdInSidePanel = chatMessageData?.setTaskIdInSidePanel;
    const setExpandedDocumentFilename = chatMessageData?.setExpandedDocumentFilename;
    const openSidePanelTab = chatMessageData?.openSidePanelTab;

    return useCallback(
        (citation: Citation) => {
            if (!taskId || !setTaskIdInSidePanel || !setExpandedDocumentFilename || !openSidePanelTab) return;
            setTaskIdInSidePanel(taskId);
            if (citation.source?.filename) {
                setExpandedDocumentFilename(citation.source.filename);
            }
            openSidePanelTab("rag");
        },
        [taskId, setTaskIdInSidePanel, setExpandedDocumentFilename, openSidePanelTab]
    );
}
