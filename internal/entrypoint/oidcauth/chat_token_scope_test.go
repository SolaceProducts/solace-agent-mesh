// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package oidcauth

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMiddleware_AChatAppTokenWorksOnlyUnderTheChatAPI(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		authMethod string
		path       string
		want       int
	}{
		"chat token on a chat route":           {"chat_app", "/api/v2/chat/tasks", http.StatusOK},
		"chat token on a v1 route":             {"chat_app", "/api/v1/sessions", http.StatusForbidden},
		"chat token on another v2 family":      {"chat_app", "/api/v2/apiKeys", http.StatusForbidden},
		"chat token on a path that only looks": {"chat_app", "/api/v2/chatter", http.StatusForbidden},
		"chat token climbing out with ..":      {"chat_app", "/api/v2/chat/../platform/apiKeys", http.StatusForbidden},
		"web token on a v1 route":              {"", "/api/v1/sessions", http.StatusOK},
		"web token on a chat route":            {"", "/api/v2/chat/tasks", http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newTestProvider(t, nil)
			token, err := MintSAMToken(p.signer, MintClaims{UserID: "alice@example.com", AuthMethod: tc.authMethod}, time.Hour)
			if err != nil {
				t.Fatalf("MintSAMToken(auth method %q) = %v", tc.authMethod, err)
			}
			handler := p.Middleware()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }))
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)

			if w.Code != tc.want {
				t.Errorf("GET %s with a %q token = %d, want %d", tc.path, tc.authMethod, w.Code, tc.want)
			}
		})
	}
}

func TestTokenValidator_RefusesAChatAppToken(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		authMethod string
		wantErr    error
		wantUser   string
	}{
		"chat token":      {"chat_app", errChatTokenNotAccepted, ""},
		"web login token": {"", nil, "alice@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			signer := setupTestSigner(t)
			token, err := MintSAMToken(signer, MintClaims{UserID: "alice@example.com", AuthMethod: tc.authMethod}, time.Hour)
			if err != nil {
				t.Fatalf("MintSAMToken(auth method %q) = %v", tc.authMethod, err)
			}
			v := NewTokenValidator(signer, nil, nil, "gw-1", slog.Default())

			id, err := v.Validate(t.Context(), token)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Validate(%q token) error = %v, want %v", tc.authMethod, err, tc.wantErr)
			}
			if tc.wantErr == nil && id.UserID() != tc.wantUser {
				t.Errorf("Validate(%q token) user = %q, want %q", tc.authMethod, id.UserID(), tc.wantUser)
			}
		})
	}
}
