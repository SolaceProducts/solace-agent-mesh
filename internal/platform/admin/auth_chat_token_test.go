// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	samauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
)

func TestPlatformAuthMiddleware_RefusesAChatAppToken(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		authMethod string
		want       int
	}{
		"a chat app token":    {"chat_app", http.StatusForbidden},
		"a web session token": {"", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			session := &samauth.Identity{UserID: "alice@example.com", Scopes: []string{"agent:*:invoke"}, AuthMethod: tc.authMethod}
			mw := NewAuthMiddleware(&countingAuthenticator{id: session}, nil, resolvedKeyAuthority(), slog.Default())
			w := httptest.NewRecorder()

			mw(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })).ServeHTTP(w, sessionRequest())

			if w.Code != tc.want {
				t.Errorf("platform request with a %q token = %d, want %d", tc.authMethod, w.Code, tc.want)
			}
		})
	}
}
