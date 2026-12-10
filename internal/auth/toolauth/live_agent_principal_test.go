// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package toolauth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const liveAgentPrincipal = rbac.LiveAgentSubPrefix + "0193a1c2-7d4e-7f00-8a00-0000000000cc"

func TestLiveAgentPrincipal_ReportsItsAuthWallAndNeverStartsOne(t *testing.T) {
	for _, trigger := range []string{a2a.TriggerScheduled, a2a.TriggerEvent, a2a.TriggerInteractive, ""} {
		if DelegationRefused(liveAgentPrincipal, trigger) {
			t.Errorf("trigger %q: a Live Agent principal must reach the report, not the terminal refusal", trigger)
		}
		if !AuthFlowClassifyOnly(liveAgentPrincipal, trigger) {
			t.Errorf("trigger %q: a Live Agent principal's wall must be classify-only", trigger)
		}
	}
	if !DelegationRefused("system:nightly", a2a.TriggerScheduled) || AuthFlowClassifyOnly("system:nightly", a2a.TriggerScheduled) {
		t.Error("a custom system user on a scheduled run must keep the terminal refusal")
	}
	if AuthFlowClassifyOnly("alice@example.com", a2a.TriggerScheduled) {
		t.Error("a person keeps the real sign-in")
	}
}

func TestGetOAuthToken_ProviderOutageForALiveAgent_NeverBecomesAReconnect(t *testing.T) {
	endpoint := newTokenEndpoint(t, http.StatusServiceUnavailable, `{"error":"server_error"}`)
	clock := &fakeClock{now: time.Now()}
	h := newOutageHandler(endpoint, clock)
	credSvc := newMockCredentialService()
	data, _ := json.Marshal(&OAuthToken{AccessToken: "expired-at", RefreshToken: "valid-rt", TokenType: "Bearer", ExpiresAt: time.Now().Add(-time.Hour).Unix()})
	_ = credSvc.Set(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, "test_key", string(data))
	toolCtx := testToolCtx(credSvc)
	toolCtx.UserID = liveAgentPrincipal

	if _, err := h.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrTransientRefresh) {
		t.Fatalf("first GetOAuthToken: got %v, want ErrTransientRefresh", err)
	}
	for range 2 {
		clock.advance(refreshEscalateAfter)
		_, err := h.GetOAuthToken(t.Context(), toolCtx)
		if !errors.Is(err, ErrTransientRefresh) || errors.Is(err, ErrAuthRequired) {
			t.Fatalf("GetOAuthToken after the escalation window: got %v, want ErrTransientRefresh without ErrAuthRequired", err)
		}
		requests := endpoint.requests.Load()
		_, err = h.GetOAuthToken(t.Context(), toolCtx)
		if !errors.Is(err, ErrTransientRefresh) || errors.Is(err, ErrAuthRequired) {
			t.Fatalf("GetOAuthToken inside the retry backoff after the escalation window: got %v, want ErrTransientRefresh without ErrAuthRequired", err)
		}
		if endpoint.requests.Load() != requests {
			t.Fatal("the call inside the retry backoff reached the provider, so it did not take the deferred path")
		}
	}
	if stored, _ := credSvc.Get(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, "test_key"); stored == "" {
		t.Fatal("an outage must keep the Live Agent's credential")
	}
}

func TestLiveAgentPrincipal_RunReportsTheWallWhileTheOwnersConnectGetsTheLink(t *testing.T) {
	t.Setenv("OAUTH_TOOL_REDIRECT_URI", "http://localhost:8000/api/v1/auth/tool/callback")
	h := NewAuthHandler(&AuthConfig{
		Type:          "oauth2",
		CredentialKey: "orders",
		Scheme: &OAuthScheme{
			AuthorizationURL: "https://auth.example.com/authorize",
			TokenURL:         "https://auth.example.com/token",
			Scopes:           []string{"read"},
		},
		Credential: &AuthCredential{ClientID: "orders-client", ClientSecret: "orders-secret"},
	}, slog.Default())
	credSvc := newMockCredentialService()

	for _, trigger := range []string{a2a.TriggerScheduled, a2a.TriggerEvent, ""} {
		run := testToolCtx(credSvc)
		run.UserID = liveAgentPrincipal
		run.Trigger = trigger
		credSvc.resetCounters()
		signal, err := h.BuildAuthSignal(t.Context(), run)
		if err != nil {
			t.Fatalf("trigger %q: BuildAuthSignal: %v", trigger, err)
		}
		if signal.AuthURI != "" || signal.CodeVerifier != "" || credSvc.setCount.Load() != 0 {
			t.Fatalf("trigger %q: a run as a Live Agent's principal got %+v and %d writes, want a report and nothing started", trigger, signal, credSvc.setCount.Load())
		}
	}

	connect := testToolCtx(credSvc)
	connect.UserID = liveAgentPrincipal
	signal, err := h.BeginConnectFlow(t.Context(), connect)
	if err != nil {
		t.Fatalf("BeginConnectFlow: %v", err)
	}
	link, err := url.Parse(signal.AuthURI)
	if err != nil {
		t.Fatalf("parse auth URI: %v", err)
	}
	query := link.Query()
	if query.Get("state") == "" || query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("connect link query = %v, want state and an S256 challenge", query)
	}
	if signal.UserID != liveAgentPrincipal || signal.CodeVerifier == "" {
		t.Fatalf("connect signal = %+v, want it bound to the Live Agent's principal with a verifier", signal)
	}
	rows, err := h.loadPending(t.Context(), connect, promptFlow(connect))
	pending := pendingForState(rows, query.Get("state"))
	if err != nil || pending == nil {
		t.Fatalf("pending row = %+v (%v), want the link's state stored under the Live Agent's principal", pending, err)
	}
}

func TestLiveAgentPrincipal_ASignInAnsweredAfterADisconnectIsNotStored(t *testing.T) {
	t.Setenv("OAUTH_TOOL_REDIRECT_URI", "http://localhost:8000/api/v1/auth/tool/callback")
	for _, tc := range []struct {
		name       string
		principal  string
		disconnect bool
		wantStored bool
	}{
		{name: "a Live Agent's sign-in completes while it is under way", principal: liveAgentPrincipal, wantStored: true},
		{name: "a Live Agent's sign-in answered after a disconnect is refused", principal: liveAgentPrincipal, disconnect: true},
		{name: "a person's sign-in answered after a disconnect still lands", principal: "alice@example.com", disconnect: true, wantStored: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newTokenEndpoint(t, http.StatusOK, `{"access_token":"late-at","refresh_token":"late-rt","token_type":"Bearer","expires_in":3600}`)
			h := NewAuthHandler(&AuthConfig{
				Type:          "oauth2",
				CredentialKey: "orders",
				Scheme: &OAuthScheme{
					AuthorizationURL: "https://auth.example.com/authorize",
					TokenURL:         endpoint.srv.URL + "/token",
					Scopes:           []string{"read"},
				},
				Credential: &AuthCredential{ClientID: "orders-client", ClientSecret: "orders-secret"},
			}, slog.Default())
			credSvc := newMockCredentialService()
			connect := testToolCtx(credSvc)
			connect.UserID = tc.principal
			signal, err := h.BeginConnectFlow(t.Context(), connect)
			if err != nil {
				t.Fatalf("BeginConnectFlow: %v", err)
			}
			link, err := url.Parse(signal.AuthURI)
			if err != nil {
				t.Fatalf("parse auth URI: %v", err)
			}
			if tc.disconnect {
				if err = h.ClearCredential(t.Context(), &tool.Context{UserID: tc.principal, AgentName: connect.AgentName, CredentialService: credSvc}); err != nil {
					t.Fatalf("ClearCredential: %v", err)
				}
			}

			err = h.HandleAuthResponse(t.Context(), &a2a.AuthResponseData{
				TargetAgentTaskID: connect.ParentTaskID, FunctionCallID: connect.ToolCallID, CredentialKey: "orders",
				Code: "late-code", CodeVerifier: signal.CodeVerifier, State: link.Query().Get("state"),
			}, &tool.Context{UserID: tc.principal, AgentName: connect.AgentName, CredentialService: credSvc})

			stored, _ := credSvc.Get(t.Context(), connect.AgentName, connect.AgentName, tc.principal, "orders")
			if tc.wantStored {
				if err != nil || stored == "" {
					t.Fatalf("HandleAuthResponse = %v, stored %q; want the token stored", err, stored)
				}
				return
			}
			if !errors.Is(err, errNoSignInUnderWay) || stored != "" || endpoint.requests.Load() != 0 {
				t.Fatalf("HandleAuthResponse = %v, stored %q, %d token requests; want refused before the code exchange", err, stored, endpoint.requests.Load())
			}
		})
	}
}

func TestLiveAgentPrincipal_ADisconnectDropsOnlyThatCredentialsPendingSignIns(t *testing.T) {
	h := NewAuthHandler(&AuthConfig{Type: "oauth2", CredentialKey: "orders"}, slog.Default())
	credSvc := newMockCredentialService()
	for _, key := range []string{"orders", "orders:task-1:call-1.pending", "orders:call-2.pending", "invoices:task-1:call-1.pending", "orders2:task-1:call-1.pending"} {
		_ = credSvc.Set(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, key, "{}")
	}

	if err := h.ClearCredential(t.Context(), &tool.Context{UserID: liveAgentPrincipal, AgentName: "TestAgent", CredentialService: credSvc}); err != nil {
		t.Fatalf("ClearCredential: %v", err)
	}

	left, _ := credSvc.List(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal)
	slices.Sort(left)
	if !slices.Equal(left, []string{"invoices:task-1:call-1.pending", "orders2:task-1:call-1.pending"}) {
		t.Fatalf("after the disconnect the store holds %v, want only the other credentials' pending sign-ins", left)
	}
}

func TestLiveAgentPrincipal_ARejectedAccessTokenDeletesTheGrantLikeAPersons(t *testing.T) {
	unexpired := time.Now().Add(time.Hour).Unix()
	for _, tc := range []struct {
		name   string
		userID string
		grant  OAuthToken
	}{
		{name: "live agent", userID: liveAgentPrincipal, grant: OAuthToken{AccessToken: "tok", RefreshToken: "refresh", ExpiresAt: unexpired}},
		{name: "live agent with no expiry", userID: liveAgentPrincipal, grant: OAuthToken{AccessToken: "tok", RefreshToken: "refresh"}},
		{name: "live agent without a refresh token", userID: liveAgentPrincipal, grant: OAuthToken{AccessToken: "tok"}},
		{name: "person", userID: "alice@example.com", grant: OAuthToken{AccessToken: "tok", RefreshToken: "refresh", ExpiresAt: unexpired}},
		{name: "service account", userID: "system:nightly", grant: OAuthToken{AccessToken: "tok", RefreshToken: "refresh", ExpiresAt: unexpired}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newTokenEndpoint(t, http.StatusOK, "")
			endpoint.answerWithFreshToken()
			h := newOutageHandler(endpoint, &fakeClock{now: time.Now()})
			credSvc := newMockCredentialService()
			toolCtx := testToolCtx(credSvc)
			toolCtx.UserID = tc.userID
			toolCtx.Trigger = a2a.TriggerScheduled
			data, _ := json.Marshal(&tc.grant)
			if err := credSvc.Set(t.Context(), "TestAgent", "TestAgent", tc.userID, "test_key", string(data)); err != nil {
				t.Fatalf("store the grant: %v", err)
			}

			if err := h.ClearCredentialForReauth(t.Context(), toolCtx, "tok"); err != nil {
				t.Fatalf("ClearCredentialForReauth: %v", err)
			}

			if stored, _ := credSvc.Get(t.Context(), "TestAgent", "TestAgent", tc.userID, "test_key"); stored != "" {
				t.Errorf("grant kept after its access token was rejected: %s", stored)
			}
			if h.CheckStoredCredential(t.Context(), toolCtx).Connected {
				t.Error("a grant whose access token was rejected still reads as connected")
			}
			token, err := h.GetOAuthToken(t.Context(), toolCtx)
			if !errors.Is(err, ErrAuthRequired) {
				t.Errorf("next GetOAuthToken = %+v, %v; want ErrAuthRequired, not the rejected token again", token, err)
			}
			if got := endpoint.requests.Load(); got != 0 {
				t.Errorf("token endpoint requests after the rejection = %d, want 0", got)
			}
		})
	}
}

func TestLiveAgentPrincipal_ARefreshTokenTheProviderRejectsIsDeletedLikeAPersons(t *testing.T) {
	for _, userID := range []string{liveAgentPrincipal, "alice@example.com"} {
		t.Run(userID, func(t *testing.T) {
			endpoint := newTokenEndpoint(t, http.StatusBadRequest, `{"error":"invalid_grant"}`)
			h := newOutageHandler(endpoint, &fakeClock{now: time.Now()})
			credSvc := newMockCredentialService()
			data, _ := json.Marshal(&OAuthToken{AccessToken: "expired-at", RefreshToken: "revoked-rt", TokenType: "Bearer", ExpiresAt: time.Now().Add(-time.Hour).Unix()})
			if err := credSvc.Set(t.Context(), "TestAgent", "TestAgent", userID, "test_key", string(data)); err != nil {
				t.Fatalf("store the grant: %v", err)
			}
			toolCtx := testToolCtx(credSvc)
			toolCtx.UserID = userID
			toolCtx.Trigger = a2a.TriggerScheduled

			if _, err := h.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
				t.Fatalf("GetOAuthToken with a rejected refresh token: got %v, want ErrAuthRequired", err)
			}
			if got := endpoint.requests.Load(); got != 1 {
				t.Fatalf("token endpoint requests for the refresh = %d, want 1", got)
			}
			if stored, _ := credSvc.Get(t.Context(), "TestAgent", "TestAgent", userID, "test_key"); stored != "" {
				t.Fatalf("a grant whose refresh token the provider rejected was kept: %s", stored)
			}
			if h.CheckStoredCredential(t.Context(), toolCtx).Connected {
				t.Error("a grant whose refresh token the provider rejected still reads as connected")
			}
			requests := endpoint.requests.Load()
			if _, err := h.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
				t.Fatalf("GetOAuthToken after the grant was deleted: got %v, want ErrAuthRequired", err)
			}
			if got := endpoint.requests.Load(); got != requests {
				t.Errorf("token endpoint requests after the grant was deleted = %d, want %d: a revoked refresh token was posted again", got, requests)
			}
		})
	}
}

type failingPendingCredentials struct {
	*mockCredentialService
	failGet, failSet, failDelete, failList bool
}

var errCredentialStoreDown = errors.New("credential store unavailable")

func (p failingPendingCredentials) Get(ctx context.Context, agentName, appName, userID, key string) (string, error) {
	if p.failGet && strings.HasSuffix(key, pendingAuthKeySuffix) {
		return "", errCredentialStoreDown
	}
	return p.mockCredentialService.Get(ctx, agentName, appName, userID, key)
}

func (p failingPendingCredentials) Set(ctx context.Context, agentName, appName, userID, key, value string) error {
	if p.failSet && strings.HasSuffix(key, pendingAuthKeySuffix) {
		return errCredentialStoreDown
	}
	return p.mockCredentialService.Set(ctx, agentName, appName, userID, key, value)
}

func (p failingPendingCredentials) Delete(ctx context.Context, agentName, appName, userID, key string) error {
	if p.failDelete && strings.HasSuffix(key, pendingAuthKeySuffix) {
		return errCredentialStoreDown
	}
	return p.mockCredentialService.Delete(ctx, agentName, appName, userID, key)
}

func (p failingPendingCredentials) List(ctx context.Context, agentName, appName, userID string) ([]string, error) {
	if p.failList {
		return nil, errCredentialStoreDown
	}
	return p.mockCredentialService.List(ctx, agentName, appName, userID)
}

func TestLiveAgentPrincipal_ADisconnectThatCannotDropItsPendingSignInsFails(t *testing.T) {
	for name, svc := range map[string]func(*mockCredentialService) failingPendingCredentials{
		"a pending sign-in cannot be deleted": func(m *mockCredentialService) failingPendingCredentials {
			return failingPendingCredentials{mockCredentialService: m, failDelete: true}
		},
		"the stored keys cannot be listed": func(m *mockCredentialService) failingPendingCredentials {
			return failingPendingCredentials{mockCredentialService: m, failList: true}
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := NewAuthHandler(&AuthConfig{Type: "oauth2", CredentialKey: "orders"}, slog.Default())
			credSvc := newMockCredentialService()
			for _, key := range []string{"orders", "orders:task-1:call-1.pending"} {
				_ = credSvc.Set(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, key, "{}")
			}

			err := h.ClearCredential(t.Context(), &tool.Context{UserID: liveAgentPrincipal, AgentName: "TestAgent", CredentialService: svc(credSvc)})

			if !errors.Is(err, errCredentialStoreDown) {
				t.Errorf("ClearCredential = %v, want the store failure", err)
			}
			if pending, _ := credSvc.Get(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, "orders:task-1:call-1.pending"); pending == "" {
				t.Error("the pending sign-in is gone although the disconnect failed")
			}
			if stored, _ := credSvc.Get(t.Context(), "TestAgent", "TestAgent", liveAgentPrincipal, "orders"); stored == "" {
				t.Error("the credential was deleted although its pending sign-ins could not be dropped")
			}
		})
	}
}

func TestLiveAgentPrincipal_AConnectWhosePendingSignInCannotBeStoredFails(t *testing.T) {
	t.Setenv("OAUTH_TOOL_REDIRECT_URI", "http://localhost:8000/api/v1/auth/tool/callback")
	for _, tc := range []struct {
		principal string
		wantLink  bool
	}{
		{principal: liveAgentPrincipal},
		{principal: "alice@example.com", wantLink: true},
	} {
		t.Run(tc.principal, func(t *testing.T) {
			h := NewAuthHandler(&AuthConfig{
				Type:          "oauth2",
				CredentialKey: "orders",
				Scheme: &OAuthScheme{
					AuthorizationURL: "https://auth.example.com/authorize",
					TokenURL:         "https://auth.example.com/token",
					Scopes:           []string{"read"},
				},
				Credential: &AuthCredential{ClientID: "orders-client", ClientSecret: "orders-secret"},
			}, slog.Default())
			connect := testToolCtx(newMockCredentialService())
			connect.UserID = tc.principal
			connect.CredentialService = failingPendingCredentials{mockCredentialService: newMockCredentialService(), failSet: true}

			signal, err := h.BeginConnectFlow(t.Context(), connect)

			if gotLink := err == nil && signal != nil && signal.AuthURI != ""; gotLink != tc.wantLink {
				t.Errorf("BeginConnectFlow = %+v, %v; want a link: %v", signal, err, tc.wantLink)
			}
			if !tc.wantLink && !errors.Is(err, errCredentialStoreDown) {
				t.Errorf("BeginConnectFlow error = %v, want the pending sign-in write failure %v", err, errCredentialStoreDown)
			}
		})
	}
}

func TestLiveAgentPrincipal_APersonsDisconnectLeavesTheirPendingSignIns(t *testing.T) {
	h := NewAuthHandler(&AuthConfig{Type: "oauth2", CredentialKey: "orders"}, slog.Default())
	credSvc := newMockCredentialService()
	for _, key := range []string{"orders", "orders:task-1:call-1.pending"} {
		_ = credSvc.Set(t.Context(), "TestAgent", "TestAgent", "alice@example.com", key, "{}")
	}

	if err := h.ClearCredential(t.Context(), &tool.Context{UserID: "alice@example.com", AgentName: "TestAgent", CredentialService: credSvc}); err != nil {
		t.Fatalf("ClearCredential: %v", err)
	}

	left, _ := credSvc.List(t.Context(), "TestAgent", "TestAgent", "alice@example.com")
	if !slices.Equal(left, []string{"orders:task-1:call-1.pending"}) {
		t.Fatalf("after a person's disconnect the store holds %v, want their pending sign-in kept", left)
	}
}

func TestLiveAgentPrincipal_ASignInAnswerWithoutStateOrWithUnreadableSignInsIsRefused(t *testing.T) {
	t.Setenv("OAUTH_TOOL_REDIRECT_URI", "http://localhost:8000/api/v1/auth/tool/callback")
	for _, tc := range []struct {
		name       string
		dropState  bool
		unreadable bool
		want       error
	}{
		{name: "no state", dropState: true, want: errSignInStateMissing},
		{name: "the sign-ins under way cannot be read", unreadable: true, want: errSignInsUnreadable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			endpoint := newTokenEndpoint(t, http.StatusOK, `{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_in":3600}`)
			h := NewAuthHandler(&AuthConfig{
				Type:          "oauth2",
				CredentialKey: "orders",
				Scheme: &OAuthScheme{
					AuthorizationURL: "https://auth.example.com/authorize",
					TokenURL:         endpoint.srv.URL + "/token",
					Scopes:           []string{"read"},
				},
				Credential: &AuthCredential{ClientID: "orders-client", ClientSecret: "orders-secret"},
			}, slog.Default())
			credSvc := newMockCredentialService()
			connect := testToolCtx(credSvc)
			connect.UserID = liveAgentPrincipal
			signal, err := h.BeginConnectFlow(t.Context(), connect)
			if err != nil {
				t.Fatalf("BeginConnectFlow: %v", err)
			}
			link, err := url.Parse(signal.AuthURI)
			if err != nil {
				t.Fatalf("parse auth URI: %v", err)
			}
			state := link.Query().Get("state")
			if tc.dropState {
				state = ""
			}
			answer := &tool.Context{UserID: liveAgentPrincipal, AgentName: connect.AgentName, CredentialService: credSvc}
			if tc.unreadable {
				answer.CredentialService = failingPendingCredentials{mockCredentialService: credSvc, failGet: true}
			}

			err = h.HandleAuthResponse(t.Context(), &a2a.AuthResponseData{
				TargetAgentTaskID: connect.ParentTaskID, FunctionCallID: connect.ToolCallID, CredentialKey: "orders",
				Code: "code", CodeVerifier: signal.CodeVerifier, State: state,
			}, answer)

			stored, _ := credSvc.Get(t.Context(), connect.AgentName, connect.AgentName, liveAgentPrincipal, "orders")
			if !errors.Is(err, tc.want) || errors.Is(err, errNoSignInUnderWay) || stored != "" || endpoint.requests.Load() != 0 {
				t.Fatalf("HandleAuthResponse = %v, stored %q, %d token requests; want %v before the code exchange", err, stored, endpoint.requests.Load(), tc.want)
			}
		})
	}
}
