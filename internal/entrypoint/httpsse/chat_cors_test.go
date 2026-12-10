// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
)

const (
	webUIOrigin   = "https://sam.example.com"
	chatAppOrigin = "https://chat.example.com"
)

func corsGateway(t *testing.T, raw map[string]any) http.Handler {
	t.Helper()
	m := map[string]any{"namespace": "ns", "gateway_id": "gw", "cors_allowed_origins": []any{webUIOrigin}}
	for k, v := range raw {
		m[k] = v
	}
	cfg, err := entrypoint.ParseGatewayConfig(m)
	require.NoError(t, err)
	return chatCORS(cfg, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
}

func chatAppRegistered() map[string]any {
	return map[string]any{"chat_clients": []any{map[string]any{
		"client_id": "app", "redirect_uris": []any{chatAppOrigin + "/cb"},
	}}}
}

func corsCall(h http.Handler, method, path, origin string, preflight bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Origin", origin)
	if preflight {
		req.Method = http.MethodOptions
		req.Header.Set("Access-Control-Request-Method", method)
		req.Header.Set("Access-Control-Request-Headers", "authorization")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestChatCORS_RegisteredAppGetsCredentialLessHeadersOnChatOnly(t *testing.T) {
	t.Parallel()
	h := corsGateway(t, chatAppRegistered())

	for _, preflight := range []bool{false, true} {
		w := corsCall(h, http.MethodPost, "/api/v2/chat/messages", chatAppOrigin, preflight)
		assert.Equal(t, chatAppOrigin, w.Header().Get("Access-Control-Allow-Origin"), "preflight=%v", preflight)
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"), "preflight=%v", preflight)
	}
	w := corsCall(h, http.MethodGet, "/api/v2/chat/x", chatAppOrigin, false)
	exposed := w.Header().Get("Access-Control-Expose-Headers")
	for _, name := range []string{"Content-Disposition", "Location", "Retry-After", "Deprecation", "Link"} {
		assert.Contains(t, exposed, name)
	}

	for _, path := range []string{"/api/v1/sessions", "/api/v2/platform/agents", "/api/v2/chatter", "/api/v1/auth/login"} {
		for _, preflight := range []bool{false, true} {
			w := corsCall(h, http.MethodGet, path, chatAppOrigin, preflight)
			assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"), "%s preflight=%v", path, preflight)
			assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"), "%s preflight=%v", path, preflight)
		}
	}
}

func TestChatCORS_OAuthEndpointsServeTheRegisteredApp(t *testing.T) {
	t.Parallel()
	h := corsGateway(t, chatAppRegistered())
	w := corsCall(h, http.MethodPost, "/api/v2/chat/oauth/token", chatAppOrigin, true)
	assert.Equal(t, chatAppOrigin, w.Header().Get("Access-Control-Allow-Origin"))
}

func TestChatCORS_UnregisteredOriginGetsNothing(t *testing.T) {
	t.Parallel()
	h := corsGateway(t, chatAppRegistered())
	for _, preflight := range []bool{false, true} {
		w := corsCall(h, http.MethodGet, "/api/v2/chat/x", "https://evil.example", preflight)
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
		assert.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))
	}
}

func TestChatCORS_WebUIOriginKeepsTheCredentialedPolicyEverywhere(t *testing.T) {
	t.Parallel()
	for name, raw := range map[string]map[string]any{"no apps": nil, "with an app": chatAppRegistered()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := corsGateway(t, raw)
			for _, path := range []string{"/api/v1/sessions", "/api/v2/chat/messages", "/api/v2/chat/oauth/token"} {
				for _, preflight := range []bool{false, true} {
					w := corsCall(h, http.MethodGet, path, webUIOrigin, preflight)
					assert.Equal(t, webUIOrigin, w.Header().Get("Access-Control-Allow-Origin"), path)
					assert.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"), path)
				}
			}
		})
	}
}

func TestChatCORS_WebUIRegexOriginStillGetsCredentials(t *testing.T) {
	t.Parallel()
	cfg, err := entrypoint.ParseGatewayConfig(map[string]any{"namespace": "ns", "gateway_id": "gw"})
	require.NoError(t, err)
	h := chatCORS(cfg, regexp.MustCompile(`^http://localhost:\d+$`))(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	w := corsCall(h, http.MethodGet, "/api/v2/chat/messages", "http://localhost:5173", false)
	assert.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
}

func TestChatCORS_NoAppsIsSameOriginOnly(t *testing.T) {
	t.Parallel()
	none := corsGateway(t, nil)
	w := corsCall(none, http.MethodGet, "/api/v2/chat/x", chatAppOrigin, false)
	assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
}

func TestChatCORS_OnlyTheAppsRedirectOriginsAreAllowed(t *testing.T) {
	t.Parallel()
	h := corsGateway(t, chatAppRegistered())
	assert.Equal(t, chatAppOrigin, corsCall(h, http.MethodGet, "/api/v2/chat/x", chatAppOrigin, false).Header().Get("Access-Control-Allow-Origin"))
	assert.Empty(t, corsCall(h, http.MethodGet, "/api/v2/chat/x", "https://other.example", false).Header().Get("Access-Control-Allow-Origin"))
}

func TestChatCORS_NoOriginHeaderAddsNothing(t *testing.T) {
	t.Parallel()
	h := corsGateway(t, chatAppRegistered())
	req := httptest.NewRequest(http.MethodGet, "/api/v2/chat/x", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	assert.Empty(t, w.Header().Get("Access-Control-Allow-Origin"))
}
