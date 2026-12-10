// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import { useState } from "react";

import { useStartNewChat } from "@/providers/chat/useChatSessionNavigation";
import { useConfigContext } from "@/providers/contexts";

import { ConfirmationDialog, NewSessionButton } from "@/common";

const NEW_CHAT_TOOLTIP = "New Chat";

const NewChatButton: React.FC<{ text?: string; onClick?: () => void }> = ({ text, onClick }) => <NewSessionButton data-testid="startNewChat" tooltip={NEW_CHAT_TOOLTIP} text={text} onClick={onClick} />;

interface ChatSessionDialogProps {
    buttonText?: string;
}
export const ChatSessionDialog: React.FC<ChatSessionDialogProps> = ({ buttonText }) => {
    const startNewChat = useStartNewChat();
    const { persistenceEnabled } = useConfigContext();
    const [isOpen, setIsOpen] = useState(false);

    return persistenceEnabled ? (
        <NewChatButton text={buttonText} onClick={() => startNewChat()} />
    ) : (
        <ConfirmationDialog
            open={isOpen}
            onOpenChange={setIsOpen}
            title="Start a New Chat?"
            description="Starting a new chat session will clear the current chat history and files. Are you sure you want to proceed?"
            actionLabels={{ confirm: "New Chat" }}
            onConfirm={startNewChat}
            trigger={<NewChatButton text={buttonText} />}
        />
    );
};
