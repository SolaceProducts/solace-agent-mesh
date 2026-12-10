// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	coreauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/oidcauth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/trust"
)

const (
	chatAdapterGatewayID = "chat-oauth-adapter-gw"
	chatAdapterAppOrigin = "https://chat.example.com"
	chatAdapterClientID  = "chat-app"
)

func newChatOAuthAdapter(t *testing.T) http.Handler {
	t.Helper()
	dbURL := testDBURL(t, "chatoauth")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	km, err := trust.NewKeyManager(chatAdapterGatewayID)
	if err != nil {
		t.Fatalf("trust.NewKeyManager() = %v", err)
	}
	oidcauth.RegisterFactoryForGateway(chatAdapterGatewayID, chatAdapterGatewayID,
		map[string]*oidcauth.OIDCConfig{"idp": {Issuer: "https://idp.example.com/", ClientID: "sam", ClientSecret: "secret"}},
		oidcauth.FactoryDeps{
			Signer:      trust.NewSigner(km, chatAdapterGatewayID, time.Hour, 2*time.Hour),
			AuditLogger: coreauth.NoopAuditLogger{},
			Logger:      logger,
		})
	t.Cleanup(func() { oidcauth.UnregisterFactoryForGateway(chatAdapterGatewayID) })

	brk := broker.NewDevBroker()
	if err := brk.Connect(context.Background()); err != nil {
		t.Fatalf("DevBroker.Connect() = %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })

	adapter := NewHTTPSSEAdapter()
	core := entrypoint.NewGatewayCore(adapter, map[string]any{
		"namespace":                  "test-ns",
		"session_secret_key":         "test-secret",
		"gateway_id":                 chatAdapterGatewayID,
		"fastapi_host":               "127.0.0.1",
		"fastapi_port":               0,
		"frontend_use_authorization": true,
		"external_auth_provider":     "idp",
		"cors_allowed_origins":       []any{"https://sam.example.com"},
		"session_service":            map[string]any{"type": "sql", "database_url": dbURL},
		"chat_clients": []any{map[string]any{
			"client_id":     chatAdapterClientID,
			"redirect_uris": []any{chatAdapterAppOrigin + "/callback"},
		}},
	})
	core.SetServices(runtime.NewRuntime(brk, nil, runtime.WithLogger(logger)).Services())
	if err := core.Init(context.Background(), nil); err != nil {
		t.Fatalf("Init() = %v", err)
	}
	t.Cleanup(func() { _ = core.Store().Close() })
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	return adapter.Handler()
}

func fromChatApp(req *http.Request) *http.Request {
	req.Header.Set("Origin", chatAdapterAppOrigin)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	return req
}

func TestChatOAuthThroughTheGatewayChain(t *testing.T) {
	h := newChatOAuthAdapter(t)

	preflight := fromChatApp(httptest.NewRequest(http.MethodOptions, "/api/v2/chat/oauth/token", nil))
	preflight.Header.Set("Access-Control-Request-Method", http.MethodPost)
	preflight.Header.Set("Access-Control-Request-Headers", "Content-Type")

	tokenForm := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {chatAdapterClientID},
		"code":          {"never-issued"},
		"redirect_uri":  {chatAdapterAppOrigin + "/callback"},
		"code_verifier": {"dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"},
	}
	token := fromChatApp(httptest.NewRequest(http.MethodPost, "/api/v2/chat/oauth/token", strings.NewReader(tokenForm.Encode())))
	token.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	authorize := fromChatApp(httptest.NewRequest(http.MethodGet,
		"/api/v2/chat/oauth/authorize?client_id=unregistered&response_type=code", nil))

	signedOut := fromChatApp(httptest.NewRequest(http.MethodGet, "/api/v2/chat/config", nil))

	for name, tc := range map[string]struct {
		req        *http.Request
		wantStatus int
		wantError  string
	}{
		"preflight for the token endpoint":            {req: preflight, wantStatus: http.StatusNoContent},
		"form-encoded token request, no session":      {req: token, wantStatus: http.StatusBadRequest, wantError: "invalid_grant"},
		"authorize for an unregistered app, no login": {req: authorize, wantStatus: http.StatusBadRequest, wantError: "invalid_request"},
		"chat call without a token is readable":       {req: signedOut, wantStatus: http.StatusUnauthorized},
	} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, tc.req)

			if w.Code != tc.wantStatus {
				t.Fatalf("%s %s: status = %d, want %d; body = %s", tc.req.Method, tc.req.URL.Path, w.Code, tc.wantStatus, w.Body.String())
			}
			if got := w.Header().Get("Access-Control-Allow-Origin"); got != chatAdapterAppOrigin {
				t.Errorf("Access-Control-Allow-Origin = %q, want %q", got, chatAdapterAppOrigin)
			}
			if got := w.Header().Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("Access-Control-Allow-Credentials = %q, want none", got)
			}
			if tc.wantError == "" {
				return
			}
			var body struct {
				Error string `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode body %q: %v", w.Body.String(), err)
			}
			if body.Error != tc.wantError {
				t.Errorf("error = %q, want %q", body.Error, tc.wantError)
			}
		})
	}
}
