// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

var chatPlatformDisplayNames = []string{"Google Chat", "Slack", "Microsoft Teams", "WhatsApp"}

func TestPerRequestContextNamesTheChatPlatform(t *testing.T) {
	t.Parallel()
	cases := []struct {
		channel string
		want    string
	}{
		{httputil.SurfaceGoogleChat, "Google Chat"},
		{httputil.SurfaceSlack, "Slack"},
		{httputil.SurfaceTeams, "Microsoft Teams"},
		{httputil.SurfaceWhatsApp, "WhatsApp"},
	}
	for _, tc := range cases {
		t.Run(tc.channel, func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newTestAgent()

			msgs := agent.perRequestContextMessages(gatewayContext{OriginChannel: tc.channel})

			if len(msgs) != 1 {
				t.Fatalf("got %d per-request messages, want 1", len(msgs))
			}
			got := msgs[0]
			if !strings.Contains(got.Content, "## Chat Platform") {
				t.Errorf("per-request context has no Chat Platform section: %q", got.Content)
			}
			if !strings.Contains(got.Content, "through "+tc.want+".") {
				t.Errorf("per-request context does not name %s: %q", tc.want, got.Content)
			}
			for _, other := range chatPlatformDisplayNames {
				if other != tc.want && strings.Contains(got.Content, other) {
					t.Errorf("a %s request mentions %s: %q", tc.want, other, got.Content)
				}
			}
			if got.Role != "user" || !got.NoCacheBreakpoint || !got.OmitFromTrace {
				t.Errorf("platform section left the uncached trailing reminder: role=%s noCache=%v omit=%v",
					got.Role, got.NoCacheBreakpoint, got.OmitFromTrace)
			}
		})
	}
}

func TestPerRequestContextOmitsChatPlatformOffChatEntrypoints(t *testing.T) {
	t.Parallel()
	channels := []string{
		httputil.SurfaceWebUI, httputil.SurfaceAPI, httputil.SurfaceCLI, "mcp",
		a2a.ChannelScheduler, a2a.ChannelEval, a2a.ChannelSystem,
		httputil.SurfaceEmail,
		"", "Slack", "GOOGLE_CHAT", "slack/x",
	}
	agent, _, _ := newTestAgent()
	for _, ch := range channels {
		if msgs := agent.perRequestContextMessages(gatewayContext{OriginChannel: ch}); msgs != nil {
			t.Errorf("channel %q got per-request context %q, want none", ch, msgs[0].Content)
		}
	}
}

func TestChatPlatformDeliveredWithoutUserProfileFlag(t *testing.T) {
	t.Parallel()
	agent, _, _ := newTestAgent()
	agent.cfg.InjectUserProfile = false
	gc := gatewayContext{
		OriginChannel:       httputil.SurfaceGoogleChat,
		UserProfile:         "Alice, engineering",
		ConversationContext: slackCtxFixture,
	}

	msgs := agent.perRequestContextMessages(gc)

	if len(msgs) != 1 {
		t.Fatalf("got %d per-request messages, want 1", len(msgs))
	}
	content := msgs[0].Content
	if !strings.Contains(content, "Google Chat") {
		t.Errorf("platform section missing when the user profile flag is off: %q", content)
	}
	if !strings.Contains(content, slackCtxFixture) {
		t.Errorf("conversation context dropped: %q", content)
	}
	if strings.Contains(content, "Alice, engineering") {
		t.Errorf("user profile injected although the flag is off: %q", content)
	}
	if strings.Index(content, "## Chat Platform") > strings.Index(content, "## Conversation Context") {
		t.Errorf("platform section should come before the conversation context: %q", content)
	}
}

func TestGatewayContextFromCarriesOriginChannel(t *testing.T) {
	t.Parallel()
	props := a2a.UserProperties{Origin: a2a.Origin{Channel: httputil.SurfaceGoogleChat}}

	gc := gatewayContextFrom(nil, props, false)

	if gc.OriginChannel != httputil.SurfaceGoogleChat {
		t.Errorf("OriginChannel = %q, want %q", gc.OriginChannel, httputil.SurfaceGoogleChat)
	}
}

func TestGatewayContextFromOmitsChatPlatformForAgentCallers(t *testing.T) {
	t.Parallel()
	googleChat := a2a.Origin{Channel: httputil.SurfaceGoogleChat}
	cases := map[string]a2a.UserProperties{
		"delegated by a peer agent": {Origin: googleChat, DelegatingAgentName: "orchestrator"},
		"workflow or sub-task hop":  {Origin: googleChat, CallDepth: 1},
	}
	for name, props := range cases {
		if got := gatewayContextFrom(nil, props, false).OriginChannel; got != "" {
			t.Errorf("%s: OriginChannel = %q, want empty: the caller is an agent, not the user in the chat app", name, got)
		}
	}
}

func TestPerRequestContextLeavesOtherAppsOpen(t *testing.T) {
	t.Parallel()
	agent, _, _ := newTestAgent()

	msgs := agent.perRequestContextMessages(gatewayContext{OriginChannel: httputil.SurfaceGoogleChat})

	if len(msgs) != 1 || !strings.Contains(msgs[0].Content, "unless they ask about another app") {
		t.Errorf("a Google Chat user asking how to do something in Slack would be steered to Google Chat: %+v", msgs)
	}
}

func TestChatPlatformOncePerCallAndNeverSaved(t *testing.T) {
	t.Parallel()
	agent, mock, store := newTestAgent(
		&llm.ChatResponse{ToolCalls: []llm.ToolCall{{ID: "c1", Name: "test_tool", Arguments: "{}"}}},
		&llm.ChatResponse{Content: "done"},
	)
	agent.cfg.MaxLLMCalls = 2
	props := a2a.UserProperties{ClientID: "user-1", UserID: "user-1", Origin: a2a.Origin{Channel: httputil.SurfaceGoogleChat}}

	if _, err := agent.HandleTask(t.Context(), "task-loop", newUserMessage("question"), props); err != nil {
		t.Fatalf("HandleTask on google_chat: %v", err)
	}

	calls := mock.getCalls()
	if len(calls) < 2 {
		t.Fatalf("expected a tool loop of >=2 calls, got %d", len(calls))
	}
	for n, call := range calls {
		seen := 0
		for _, m := range call.Messages {
			seen += strings.Count(m.Content, "## Chat Platform")
		}
		if seen != 1 {
			t.Errorf("call %d carried the platform section %d times, want exactly 1 (0 = dropped, >1 = compounding)", n+1, seen)
		}
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	for _, sess := range store.sessions {
		for _, m := range sess.Messages {
			if strings.Contains(m.Content, "## Chat Platform") {
				t.Errorf("the platform section was saved to session history (role=%s)", m.Role)
			}
		}
	}
}

func TestChatPlatformReachesTheLLMWithAnIdenticalSystemPrompt(t *testing.T) {
	t.Parallel()
	messagesFor := func(channel string) []llm.ChatMessage {
		t.Helper()
		agent, mock, _ := newTestAgent(&llm.ChatResponse{Content: "answer"})
		props := a2a.UserProperties{ClientID: "user-1", UserID: "user-1", Origin: a2a.Origin{Channel: channel}}
		if _, err := agent.HandleTask(t.Context(), "task-gc",
			newUserMessage("who is in this direct message?"), props); err != nil {
			t.Fatalf("HandleTask on %s: %v", channel, err)
		}
		calls := mock.getCalls()
		if len(calls) == 0 {
			t.Fatal("no LLM call recorded")
		}
		return calls[0].Messages
	}
	systemOf := func(msgs []llm.ChatMessage) string {
		t.Helper()
		for _, m := range msgs {
			if m.Role == "system" {
				return m.Content
			}
		}
		t.Fatal("no system message sent")
		return ""
	}

	googleChat := messagesFor(httputil.SurfaceGoogleChat)
	slack := messagesFor(httputil.SurfaceSlack)

	gcSystem, slackSystem := systemOf(googleChat), systemOf(slack)
	if gcSystem != slackSystem {
		t.Error("the system prompt differs per entrypoint, so the cached prefix is not shared")
	}
	for _, sys := range []string{gcSystem, slackSystem} {
		if strings.Contains(sys, "Google Chat") || strings.Contains(sys, "## Chat Platform") {
			t.Error("the chat platform leaked into the cached system prompt")
		}
	}
	gcLast := googleChat[len(googleChat)-1].Content
	if !strings.Contains(gcLast, "through Google Chat.") || strings.Contains(gcLast, "Slack") {
		t.Errorf("Google Chat request's last message does not name only Google Chat: %q", gcLast)
	}
	if slackLast := slack[len(slack)-1].Content; !strings.Contains(slackLast, "through Slack.") {
		t.Errorf("Slack request's last message does not name Slack: %q", slackLast)
	}
}
