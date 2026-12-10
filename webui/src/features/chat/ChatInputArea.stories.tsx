// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

import type { Meta, StoryObj } from "@storybook/react-vite";
import { http, HttpResponse } from "msw";
import { expect, screen, userEvent, waitFor, within } from "storybook/test";

import { addRecentMention, clearRecentMentions } from "@/utils/recentMentions";

import { ChatInputArea } from "@/features/chat/ChatInputArea";

import { getEmptyResponse, withDefaults, withIdentityService } from "@/testing/helpers";
import type { AgentCardInfo } from "@/types";

const LIVE_AGENT = { name: "live-agent", displayName: "Live Agent" } as AgentCardInfo;

const handlers = withDefaults(
    getEmptyResponse("*/api/v1/prompts/groups/all"),
    http.get("*/api/v1/share/link/:sessionId", () => new HttpResponse(null, { status: 404 })),
    http.get("*/api/v1/sessions/:sessionId/contextUsage", () =>
        HttpResponse.json({
            sessionId: "mock-session-id",
            currentContextTokens: 0,
            promptTokens: 0,
            completionTokens: 0,
            cachedTokens: 0,
            maxInputTokens: null,
            usagePercentage: 0,
            model: "mock",
            totalEvents: 0,
            totalMessages: 0,
            totalTasks: 0,
            hasCompaction: false,
        })
    )
);

const meta = {
    title: "Chat/ChatInputArea",
    component: ChatInputArea,
    parameters: {
        layout: "padded",
        msw: { handlers },
    },
} satisfies Meta<typeof ChatInputArea>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
    args: { agents: [LIVE_AGENT] },
    parameters: {
        chatContext: { sessionId: "mock-session-id", messages: [], selectedAgentName: "live-agent" },
    },
    play: async ({ canvasElement }: { canvasElement: HTMLElement }) => {
        const canvas = within(canvasElement);
        const input = await canvas.findByTestId("chat-input");
        expect(input).toHaveAttribute("contenteditable", "true");
    },
};

export const AgentUnavailable: Story = {
    args: { agents: [LIVE_AGENT] },
    parameters: {
        chatContext: { sessionId: "mock-session-id", messages: [], selectedAgentName: "deleted-agent" },
    },
    play: async ({ canvasElement }: { canvasElement: HTMLElement }) => {
        const canvas = within(canvasElement);
        await canvas.findByText(/Select an agent to continue the conversation/);
        const input = await canvas.findByTestId("chat-input");
        expect(input).toHaveAttribute("contenteditable", "false");
        expect(input).toHaveClass("min-h-12");
    },
};

export const MentionsPopoverAboveInputAtViewportBottom: Story = {
    args: { agents: [LIVE_AGENT] },
    beforeEach: () => {
        clearRecentMentions();
        return clearRecentMentions;
    },
    decorators: [
        Story => (
            <div className="flex h-screen flex-col justify-end">
                <Story />
            </div>
        ),
    ],
    parameters: {
        layout: "fullscreen",
        chatContext: { sessionId: "mock-session-id", messages: [], selectedAgentName: "live-agent" },
        featureContext: { mentions: true },
        ...withIdentityService(),
    },
    play: async ({ canvasElement }: { canvasElement: HTMLElement }) => {
        const input = await within(canvasElement).findByTestId("chat-input");
        await userEvent.type(input, "@");

        const popover = await screen.findByTestId("mentionsPopover");
        await within(popover).findByText(/No recent mentions/);
        await expect(input).not.toHaveAttribute("aria-activedescendant");
        const caretLineTop = window.getSelection()!.getRangeAt(0).getBoundingClientRect().top;

        expect(caretLineTop - popover.getBoundingClientRect().bottom).toBeCloseTo(8, 0);
    },
};

export const MentionsKeyboardSelectionIsAnnounced: Story = {
    args: { agents: [LIVE_AGENT] },
    beforeEach: () => {
        clearRecentMentions();
        addRecentMention({ id: "bob@example.com", displayName: "Bob Baker", workEmail: "bob@example.com" });
        addRecentMention({ id: "alice@example.com", displayName: "Alice Anderson", workEmail: "alice@example.com" });
        return clearRecentMentions;
    },
    parameters: {
        chatContext: { sessionId: "mock-session-id", messages: [], selectedAgentName: "live-agent" },
        featureContext: { mentions: true },
        ...withIdentityService(),
    },
    play: async ({ canvasElement }: { canvasElement: HTMLElement }) => {
        const input = await within(canvasElement).findByRole("textbox", { name: "Message" });
        await userEvent.type(input, "@");

        const listbox = await screen.findByRole("listbox", { name: "Recent mentions" });
        const [first, second] = within(listbox).getAllByRole("option");
        await expect(input).toHaveAttribute("aria-controls", listbox.id);
        await expect(input).toHaveAttribute("aria-activedescendant", first.id);

        await userEvent.keyboard("{ArrowDown}");

        await waitFor(() => expect(input).toHaveAttribute("aria-activedescendant", second.id));
        await expect(second).toHaveAttribute("aria-selected", "true");

        await userEvent.keyboard("{Escape}");

        await waitFor(() => expect(input).not.toHaveAttribute("aria-activedescendant"));
    },
};
