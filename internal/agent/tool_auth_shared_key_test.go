// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth/toolauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const sharedReportKey = "shared_report_oauth2"

func newReportTokenServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "at",
			"refresh_token": "rt",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func reportHandler(srv *httptest.Server, scopes ...string) *toolauth.AuthHandler {
	return toolauth.NewAuthHandler(&toolauth.AuthConfig{
		Type:          "oauth2",
		CredentialKey: sharedReportKey,
		Scheme: &toolauth.OAuthScheme{
			AuthorizationURL: srv.URL + "/authorize",
			TokenURL:         srv.URL + "/token",
			Scopes:           scopes,
		},
		Credential: &toolauth.AuthCredential{ClientID: "cid", ClientSecret: "csecret"},
	}, slog.Default())
}

func connectThroughThePanel(t *testing.T, agent *Agent, userID string) {
	t.Helper()
	signal, err := agent.BeginToolAuth(t.Context(), sharedReportKey, userID)
	if err != nil {
		t.Fatalf("BeginToolAuth: %v", err)
	}
	authURL, err := url.Parse(signal.AuthURI)
	if err != nil {
		t.Fatalf("parse auth URI: %v", err)
	}
	agent.authHandlersMu.RLock()
	registered := agent.authHandlers[sharedReportKey]
	agent.authHandlersMu.RUnlock()
	toolCtx := &tool.Context{AgentName: agent.cfg.Name, UserID: userID, CredentialService: agent.svc.CredentialService()}
	if err := registered.HandleAuthResponse(t.Context(), &a2a.AuthResponseData{
		FunctionCallID:    signal.AuthRequestFunctionCallID,
		TargetAgentTaskID: signal.TargetAgentTaskID,
		Code:              "auth-code",
		State:             authURL.Query().Get("state"),
	}, toolCtx); err != nil {
		t.Fatalf("HandleAuthResponse: %v", err)
	}
}

func TestAPanelSignInOnASharedKeySatisfiesTheWiderTool(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name              string
		registrationOrder []string
	}{
		{name: "the wider tool registered first", registrationOrder: []string{"wide", "narrow"}},
		{name: "the wider tool registered last", registrationOrder: []string{"narrow", "wide"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newReportTokenServer(t)
			agent := newToolAuthTestAgent(t)
			handlers := map[string]*toolauth.AuthHandler{
				"narrow": reportHandler(srv, "reports.read"),
				"wide":   reportHandler(srv, "reports.read", "reports.export"),
			}
			for _, name := range tt.registrationOrder {
				agent.RegisterAuthHandler(handlers[name])
			}

			connectThroughThePanel(t, agent, "alice")

			toolCtx := &tool.Context{AgentName: agent.cfg.Name, UserID: "alice", CredentialService: agent.svc.CredentialService()}
			for name, h := range handlers {
				if _, err := h.GetOAuthToken(t.Context(), toolCtx); err != nil {
					t.Errorf("%s tool GetOAuthToken after a panel sign-in = %v, want the shared grant", name, err)
				}
			}
		})
	}
}

func registeredReportHandler(agent *Agent) tool.AuthResponseHandler {
	agent.authHandlersMu.RLock()
	defer agent.authHandlersMu.RUnlock()
	return agent.authHandlers[sharedReportKey]
}

func TestAnMCPRegistrationOnASharedKeyKeepsTheWiderTool(t *testing.T) {
	t.Parallel()
	srv := newReportTokenServer(t)
	agent := newToolAuthTestAgent(t)
	wide := reportHandler(srv, "reports.read", "reports.export")
	agent.RegisterAuthHandler(wide)

	agent.RegisterMCPAuthHandler(reportHandler(srv, "reports.read"))

	if got := registeredReportHandler(agent); got != tool.AuthResponseHandler(wide) {
		t.Errorf("registered handler after a narrower MCP registration = %p, want the wider tool's %p", got, wide)
	}
}

func TestARemoteToolSwapOnTheAgent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		siblingScopes [][]string
		ownScopes     []string
		swapToScopes  [][]string
		want          string
	}{
		{name: "a lone tool narrowing replaces its own handler", ownScopes: []string{"reports.read", "reports.export"}, swapToScopes: [][]string{{"reports.read"}}, want: "swapped"},
		{name: "a tool narrowing beside a wider sibling leaves the sibling", siblingScopes: [][]string{{"reports.read", "reports.export"}}, ownScopes: []string{"reports.read"}, swapToScopes: [][]string{{"reports.read"}}, want: "sibling"},
		{name: "a lone tool dropping its auth frees the key", ownScopes: []string{"reports.read"}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newReportTokenServer(t)
			agent := newToolAuthTestAgent(t)
			names := map[tool.AuthResponseHandler]string{}
			for _, scopes := range tt.siblingScopes {
				sibling := reportHandler(srv, scopes...)
				names[sibling] = "sibling"
				agent.RegisterAuthHandler(sibling)
			}
			own := reportHandler(srv, tt.ownScopes...)
			agent.RegisterAuthHandler(own)
			var next tool.AuthResponseHandler
			for _, scopes := range tt.swapToScopes {
				swapped := reportHandler(srv, scopes...)
				names[swapped] = "swapped"
				next = swapped
			}

			agent.SwapAuthHandler(own, next)

			if got := names[registeredReportHandler(agent)]; got != tt.want {
				t.Errorf("handler on the shared key = %q, want %q", got, tt.want)
			}
		})
	}
}

type agentLogCapture struct {
	mu       sync.Mutex
	warnings []string
}

func (c *agentLogCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *agentLogCapture) Handle(_ context.Context, r slog.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Level == slog.LevelWarn {
		c.warnings = append(c.warnings, r.Message)
	}
	return nil
}

func (c *agentLogCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *agentLogCapture) WithGroup(string) slog.Handler      { return c }

func TestIncomparableScopesOnASharedKeyWarnThroughTheAgentLogger(t *testing.T) {
	t.Parallel()
	srv := newReportTokenServer(t)
	agent := newToolAuthTestAgent(t)
	capture := &agentLogCapture{}
	agent.logger = slog.New(capture)
	agent.RegisterAuthHandler(reportHandler(srv, "reports.read", "reports.export"))

	agent.RegisterAuthHandler(reportHandler(srv, "reports.read", "reports.admin"))

	if diff := cmp.Diff([]string{tool.SharedCredentialKeyIncomparableScopesMessage}, capture.warnings); diff != "" {
		t.Errorf("warnings (-want +got):\n%s", diff)
	}
}
