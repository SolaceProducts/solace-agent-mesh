// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package oidcauth

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/pkce"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/chatclient"
)

func tokenBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("token response %q is not JSON: %v", w.Body.String(), err)
	}
	return body
}

func TestChatToken_AccessTokenIsASAMTokenForTheChatAppsOnly(t *testing.T) {
	t.Parallel()
	for name, mint := range map[string]func(h *chatHarness, p *Provider, mux *http.ServeMux) *httptest.ResponseRecorder{
		"redeemed code": func(h *chatHarness, p *Provider, mux *http.ServeMux) *httptest.ResponseRecorder {
			code, _ := h.login(p, p, nil)
			return h.do(mux, codeForm(code, nil))
		},
		"refreshed token": func(h *chatHarness, p *Provider, mux *http.ServeMux) *httptest.ResponseRecorder {
			return h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": h.refreshTokenFor(mux, p)}))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, p, mux := newPair(t)
			w := mint(h, p, mux)
			if w.Code != http.StatusOK {
				t.Fatalf("token request = %d %s, want 200", w.Code, w.Body.String())
			}
			access, _ := tokenBody(t, w)["access_token"].(string)
			if access == "idp-at" {
				t.Fatal("the app was handed the identity provider's access token")
			}
			claims, err := ValidateSAMToken(access, p.signer)
			if err != nil {
				t.Fatalf("ValidateSAMToken(access_token) = %v, want a SAM token", err)
			}
			got := struct{ Subject, AuthMethod string }{claims.Subject, claims.AuthMethod}
			want := struct{ Subject, AuthMethod string }{"alice@example.com", "chat_app"}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("chat access token claims mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestChatToken_RefreshFailureAtTheIdP(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		idpErr     error
		wantStatus int
		wantError  string
	}{
		"idp refuses the grant":   {&refreshStatusError{status: http.StatusBadRequest, grantInvalid: true}, http.StatusBadRequest, "invalid_grant"},
		"idp answers a 500":       {&refreshStatusError{status: http.StatusInternalServerError}, http.StatusServiceUnavailable, "server_error"},
		"idp cannot be reached":   {errors.New("dial tcp: connection refused"), http.StatusServiceUnavailable, "server_error"},
		"idp refuses without why": {&refreshStatusError{status: http.StatusBadRequest}, http.StatusServiceUnavailable, "server_error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, p, mux := newPair(t)
			rt := h.refreshTokenFor(mux, p)

			h.idp.refreshErr = tc.idpErr
			w := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": rt}))
			if w.Code != tc.wantStatus || oauthError(t, w) != tc.wantError {
				t.Errorf("refresh with the IdP failing = %d %q, want %d %q", w.Code, oauthError(t, w), tc.wantStatus, tc.wantError)
			}

			h.idp.refreshErr = nil
			if again := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": rt})); again.Code != http.StatusOK {
				t.Errorf("refresh once the IdP recovered = %d, want 200: the failure must not spend the token", again.Code)
			}
		})
	}
}

func TestChatLogin_AFailedIdPLoginReturnsTheErrorToTheApp(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		query    string
		breakIDP bool
		want     string
	}{
		"user cancels at the idp":     {"error=access_denied", false, "access_denied"},
		"idp reports another error":   {"error=temporarily_unavailable", false, "server_error"},
		"code exchange fails":         {"code=idp-code", true, "server_error"},
		"idp callback without a code": {"", false, "server_error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, p, _ := newPair(t)
			p.oidcClient = h.natives[p]
			start := h.do(serve(p), httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(nil).Encode(), nil))
			idpURL, err := url.Parse(start.Header().Get("Location"))
			if err != nil || start.Code != http.StatusFound {
				t.Fatalf("authorize = %d %q, want a redirect to the IdP", start.Code, start.Header().Get("Location"))
			}
			p.oidcClient = h.idp
			if tc.breakIDP {
				h.idp.tokenResponse = nil
			}

			target := "/api/v1/auth/callback?state=" + url.QueryEscape(idpURL.Query().Get("state"))
			if tc.query != "" {
				target += "&" + tc.query
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			addCookies(req, cookiesOf(start))
			w := h.do(serve(p), req)

			if w.Code != http.StatusFound {
				t.Fatalf("callback = %d %s, want a redirect to the app", w.Code, w.Body.String())
			}
			loc, err := url.Parse(w.Header().Get("Location"))
			if err != nil {
				t.Fatalf("url.Parse(%q) = %v", w.Header().Get("Location"), err)
			}
			got := map[string]string{"host": loc.Host, "error": loc.Query().Get("error"), "state": loc.Query().Get("state"), "code": loc.Query().Get("code")}
			want := map[string]string{"host": "chat.example.com", "error": tc.want, "state": chatTestAppState, "code": ""}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("callback redirect mismatch (-want +got):\n%s", diff)
			}
			var cleared bool
			for _, c := range cookiesOf(w) {
				cleared = cleared || (c.Name == chatLoginCookieName && c.MaxAge < 0)
			}
			if !cleared {
				t.Errorf("the %s cookie survived a failed login", chatLoginCookieName)
			}
		})
	}
}

func TestChatLogin_TheLoginCookieHonoursItsOwnExpiry(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		expiresIn time.Duration
		want      bool
	}{
		"within its lifetime": {time.Minute, true},
		"after its lifetime":  {-time.Second, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, p, _ := newPair(t)
			payload, err := json.Marshal(chatLogin{
				ClientID: chatTestClientID, RedirectURI: chatTestRedirect, AppState: chatTestAppState,
				CodeChallenge: pkce.S256Challenge(chatTestVerifier), IDPState: "idp-state",
				ExpiresAt: time.Now().Add(tc.expiresIn).Unix(),
			})
			if err != nil {
				t.Fatalf("json.Marshal(chatLogin) = %v", err)
			}
			rec := httptest.NewRecorder()
			setSignedCookie(rec, cookieOpts{Name: chatLoginCookieName, MaxAge: 300, Secure: true, SameSite: http.SameSiteLaxMode}, string(payload), chatTestSessionKey)
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/callback?state=idp-state&code=c", nil)
			addCookies(req, rec.Result().Cookies())

			if got := p.chatLoginFrom(req) != nil; got != tc.want {
				t.Errorf("chatLoginFrom(cookie expiring in %s) applied = %v, want %v", tc.expiresIn, got, tc.want)
			}
		})
	}
}

func TestChatLogin_AuthorizeLeavesTheWebLoginStateAlone(t *testing.T) {
	t.Parallel()
	h, p, mux := newPair(t)
	p.oidcClient = h.natives[p]

	w := h.do(mux, httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(nil).Encode(), nil))
	if w.Code != http.StatusFound {
		t.Fatalf("authorize = %d, want a redirect to the IdP", w.Code)
	}
	for _, c := range cookiesOf(w) {
		if c.Name == oidcStateCookieName {
			t.Errorf("authorize set %s, which would break a web login in another tab", oidcStateCookieName)
		}
	}
}

func TestChatToken_AnUnknownClientIsLogged(t *testing.T) {
	t.Parallel()
	h, _, mux := newPair(t)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, codeForm("c", map[string]string{"client_id": "ghost"}))
	if got := oauthError(t, w); got != "invalid_client" {
		t.Fatalf("token for an unknown client = %q, want invalid_client", got)
	}
	if !strings.Contains(h.logs.String(), "chat token: unknown client_id") {
		t.Errorf("an unknown client_id left no warning; logs: %s", h.logs.String())
	}
}
