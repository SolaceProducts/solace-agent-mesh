// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	mcpclient "github.com/mark3labs/mcp-go/client"
	mcplib "github.com/mark3labs/mcp-go/mcp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
)

const (
	billingCardName  = "agent_019e9445_4061_7104_87a5_3e29ad2fe999"
	billingPrefix    = "agent_ad2fe999"
	notificationWait = 10 * time.Second
)

func billingCard() *a2a.AgentCard {
	return cardWithDisplayName(billingCardName, "Billing Desk", "Refund")
}

func productionMCPURL(t *testing.T, gw *conversationGateway) string {
	t.Helper()
	gw.a.httpServer = newStreamableHTTPServer(gw.a.mcpServer, gw.a.cfg.streamableRequestBodyLimit())
	srv := httptest.NewServer(gw.a.buildHTTPHandler())
	t.Cleanup(srv.Close)
	return srv.URL
}

func subscribeToToolListChanges(t *testing.T, gw *conversationGateway) (*mcpclient.Client, <-chan string) {
	t.Helper()
	c := startMCPClient(t, productionMCPURL(t, gw))
	if got := c.ProtocolVersion(); got != mcplib.LATEST_PROTOCOL_VERSION {
		t.Fatalf("client negotiated protocol %q, want %q", got, mcplib.LATEST_PROTOCOL_VERSION)
	}
	received := make(chan string, 32)
	c.OnNotification(func(n mcplib.JSONRPCNotification) {
		select {
		case received <- n.Method:
		default:
		}
	})
	listenDone := make(chan struct{})
	go func() {
		defer close(listenDone)
		_ = c.Listen(t.Context(), mcplib.SubscriptionFilter{ToolsListChanged: true})
	}()
	t.Cleanup(func() {
		select {
		case <-listenDone:
		case <-time.After(notificationWait):
			t.Error("Listen did not return after the test context ended")
		}
	})
	waitForNotification(t, received, mcplib.MethodNotificationSubscriptionsAcknowledged)
	return c, received
}

func waitForNotification(t *testing.T, received <-chan string, want string) {
	t.Helper()
	deadline := time.After(notificationWait)
	for {
		select {
		case got := <-received:
			if got == want {
				return
			}
		case <-deadline:
			t.Fatalf("no %s notification within %s", want, notificationWait)
		}
	}
}

func listedToolNames(t *testing.T, c *mcpclient.Client) []string {
	t.Helper()
	result, err := c.ListTools(t.Context(), mcplib.ListToolsRequest{})
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	names := make([]string, 0, len(result.Tools))
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestAModernClientIsToldWhenAnAgentsToolsAppear(t *testing.T) {
	gw := newConversationGateway(t)
	c, received := subscribeToToolListChanges(t, gw)
	wantBefore := []string{alphaPrefix + "_search"}
	if diff := cmp.Diff(wantBefore, listedToolNames(t, c)); diff != "" {
		t.Fatalf("ListTools() before the agent registers mismatch (-want +got):\n%s", diff)
	}

	gw.a.registerAgentTools(billingCard())

	waitForNotification(t, received, mcplib.MethodNotificationToolsListChanged)
	wantAfter := []string{alphaPrefix + "_search", billingPrefix + "_refund"}
	if diff := cmp.Diff(wantAfter, listedToolNames(t, c)); diff != "" {
		t.Errorf("ListTools() after the tools/list_changed notification mismatch (-want +got):\n%s", diff)
	}
}

func TestAModernClientIsToldWhenAnAgentsToolsGo(t *testing.T) {
	gw := newConversationGateway(t)
	gw.a.registerAgentTools(billingCard())
	c, received := subscribeToToolListChanges(t, gw)
	wantBefore := []string{alphaPrefix + "_search", billingPrefix + "_refund"}
	if diff := cmp.Diff(wantBefore, listedToolNames(t, c)); diff != "" {
		t.Fatalf("ListTools() while the agent is registered mismatch (-want +got):\n%s", diff)
	}

	gw.a.deregisterAgentTools(billingCardName)

	waitForNotification(t, received, mcplib.MethodNotificationToolsListChanged)
	wantAfter := []string{alphaPrefix + "_search"}
	if diff := cmp.Diff(wantAfter, listedToolNames(t, c)); diff != "" {
		t.Errorf("ListTools() after the tools/list_changed notification mismatch (-want +got):\n%s", diff)
	}
}
