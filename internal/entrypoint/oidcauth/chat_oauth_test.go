// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package oidcauth

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/pkce"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SolaceProducts/solace-agent-mesh/internal/atrest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/chatclient"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

const (
	chatTestClientID   = "chat-app"
	chatTestRedirect   = "https://chat.example.com/callback"
	chatTestVerifier   = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	chatTestAppState   = "app-state-1"
	chatTestSessionKey = "chat-test-session-key"
)

type lockedIDP struct {
	*fakeOIDCClient
	mu            sync.Mutex
	refreshErr    error
	duringRefresh func()
}

func (l *lockedIDP) RefreshToken(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	l.mu.Lock()
	interleave := l.duringRefresh
	l.duringRefresh = nil
	l.mu.Unlock()
	if interleave != nil {
		interleave()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.refreshErr != nil {
		return nil, l.refreshErr
	}
	return l.fakeOIDCClient.RefreshToken(ctx, refreshToken)
}

func (l *lockedIDP) GetUserInfo(ctx context.Context, token string) (*UserInfo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.fakeOIDCClient.GetUserInfo(ctx, token)
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type chatHarness struct {
	t       *testing.T
	dbURL   string
	logs    *lockedBuffer
	idp     *lockedIDP
	natives map[*Provider]OIDCClient
}

func newChatHarness(t *testing.T) *chatHarness {
	t.Helper()
	return &chatHarness{t: t, dbURL: store.TestDBURL(t), logs: &lockedBuffer{}, natives: map[*Provider]OIDCClient{}}
}

func (h *chatHarness) provider() *Provider {
	h.t.Helper()
	if h.idp == nil {
		h.idp = &lockedIDP{fakeOIDCClient: &fakeOIDCClient{
			validateState: true,
			expectedToken: "idp-at",
			userInfo: &UserInfo{Sub: "user-1", Email: "alice@example.com", Name: "Alice",
				RawResponse: map[string]any{"sub": "user-1", "email": "alice@example.com"}},
			tokenResponse: &TokenResponse{AccessToken: "idp-at", RefreshToken: "idp-rt", TokenType: "Bearer", ExpiresIn: 3600},
		}}
	}
	p := newProviderWithNativeOIDC(h.t)
	h.natives[p] = p.oidcClient
	p.oidcClient = h.idp
	p.config.SessionSecretKey = chatTestSessionKey
	p.config.FrontendRedirectURL = "http://localhost:3000"
	p.logger = slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	reg, err := chatclient.Parse([]any{
		map[string]any{"client_id": chatTestClientID, "redirect_uris": []any{chatTestRedirect}},
		map[string]any{"client_id": "other-app", "redirect_uris": []any{"https://other.example.com/cb"}},
	})
	require.NoError(h.t, err)
	p.config.ChatClients = reg

	db, err := store.Open(h.dbURL, slog.Default())
	require.NoError(h.t, err)
	h.t.Cleanup(func() { _ = db.Close() })
	box, err := atrest.New(chatTestSessionKey, "chat-oauth")
	require.NoError(h.t, err)
	p.EnableChatLogin(chatclient.NewRecords(store.NewChatOAuthRepo(db), box, "gw-1", slog.Default()))
	return p
}

func serve(p *Provider) *http.ServeMux {
	mux := http.NewServeMux()
	p.RegisterRoutes(mux)
	return mux
}

func (h *chatHarness) do(mux http.Handler, req *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

func authorizeQueryFor(overrides map[string]string) url.Values {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {chatTestClientID},
		"redirect_uri":          {chatTestRedirect},
		"state":                 {chatTestAppState},
		"code_challenge":        {pkce.S256Challenge(chatTestVerifier)},
		"code_challenge_method": {"S256"},
	}
	for k, v := range overrides {
		if v == "" {
			q.Del(k)
		} else {
			q.Set(k, v)
		}
	}
	return q
}

func cookiesOf(w *httptest.ResponseRecorder) []*http.Cookie {
	return w.Result().Cookies()
}

func addCookies(req *http.Request, cs []*http.Cookie) {
	for _, c := range cs {
		if c.MaxAge >= 0 {
			req.AddCookie(c)
		}
	}
}

func (h *chatHarness) login(authorizePod, callbackPod *Provider, overrides map[string]string) (code string, callback *httptest.ResponseRecorder) {
	h.t.Helper()
	authorizePod.oidcClient = h.natives[authorizePod]
	w := h.do(serve(authorizePod), httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(overrides).Encode(), nil))
	require.Equal(h.t, http.StatusFound, w.Code, w.Body.String())
	idpURL, err := url.Parse(w.Header().Get("Location"))
	require.NoError(h.t, err)
	idpState := idpURL.Query().Get("state")
	require.NotEmpty(h.t, idpState)
	authorizePod.oidcClient = h.idp

	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/callback?code=idp-code&state="+url.QueryEscape(idpState), nil)
	addCookies(req, cookiesOf(w))
	callback = h.do(serve(callbackPod), req)
	require.Equal(h.t, http.StatusFound, callback.Code, callback.Body.String())
	loc, err := url.Parse(callback.Header().Get("Location"))
	require.NoError(h.t, err)
	return loc.Query().Get("code"), callback
}

func tokenForm(grant string, kv map[string]string) *http.Request {
	f := url.Values{"grant_type": {grant}, "client_id": {chatTestClientID}}
	for k, v := range kv {
		f.Set(k, v)
	}
	req := httptest.NewRequest(http.MethodPost, chatclient.TokenPath, strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func codeForm(code string, kv map[string]string) *http.Request {
	m := map[string]string{"code": code, "code_verifier": chatTestVerifier, "redirect_uri": chatTestRedirect}
	for k, v := range kv {
		m[k] = v
	}
	return tokenForm("authorization_code", m)
}

func oauthError(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body["error"]
}

func newPair(t *testing.T) (*chatHarness, *Provider, *http.ServeMux) {
	h := newChatHarness(t)
	p := h.provider()
	return h, p, serve(p)
}

func TestChatAuthorize_RefusesWhatItCannotTrust(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		overrides map[string]string
		wantBody  bool
	}{
		"unknown client":             {map[string]string{"client_id": "nope"}, true},
		"redirect uri mismatch":      {map[string]string{"redirect_uri": "https://chat.example.com/callback/"}, true},
		"redirect uri of other app":  {map[string]string{"redirect_uri": "https://other.example.com/cb"}, true},
		"redirect uri prefix":        {map[string]string{"redirect_uri": chatTestRedirect + "?x=1"}, true},
		"plain challenge method":     {map[string]string{"code_challenge_method": "plain"}, false},
		"missing challenge method":   {map[string]string{"code_challenge_method": ""}, false},
		"missing challenge":          {map[string]string{"code_challenge": ""}, false},
		"short challenge":            {map[string]string{"code_challenge": "abc"}, false},
		"missing state":              {map[string]string{"state": ""}, false},
		"oversize state":             {map[string]string{"state": strings.Repeat("a", 513)}, false},
		"response type token":        {map[string]string{"response_type": "token"}, false},
		"missing response type":      {map[string]string{"response_type": ""}, false},
		"challenge with bad charset": {map[string]string{"code_challenge": strings.Repeat("=", 43)}, false},
	} {
		t.Run(name, func(t *testing.T) {
			h, p, mux := newPair(t)
			t.Parallel()
			p.oidcClient = h.natives[p]
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(tc.overrides).Encode(), nil))

			if tc.wantBody {
				assert.Equal(t, http.StatusBadRequest, w.Code)
				assert.Empty(t, w.Header().Get("Location"))
			} else {
				require.Equal(t, http.StatusFound, w.Code)
				loc, err := url.Parse(w.Header().Get("Location"))
				require.NoError(t, err)
				assert.Equal(t, "chat.example.com", loc.Host, "the error goes only to the verified redirect URI")
				assert.Equal(t, "invalid_request", loc.Query().Get("error"))
				assert.Empty(t, loc.Query().Get("code"))
			}
			for _, c := range cookiesOf(w) {
				assert.NotEqual(t, chatLoginCookieName, c.Name, "a refused request starts no login")
			}
		})
	}
}

func TestChatLogin_HappyPathSetsNoWebSessionAndPutsNoTokenInTheURL(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	code, cb := h.login(p, p, nil)

	require.NotEmpty(t, code)
	loc, err := url.Parse(cb.Header().Get("Location"))
	require.NoError(t, err)
	assert.Equal(t, "https://chat.example.com/callback", loc.Scheme+"://"+loc.Host+loc.Path)
	assert.Equal(t, chatTestAppState, loc.Query().Get("state"))
	assert.NotContains(t, cb.Header().Get("Location"), "idp-at")
	for _, c := range cookiesOf(cb) {
		assert.NotEqual(t, accessTokenCookieName, c.Name, "the web UI session cookie must not be set for an app login")
		if c.Name == chatLoginCookieName {
			assert.Negative(t, c.MaxAge, "the login cookie is cleared")
		}
	}
	assert.Equal(t, "no-referrer", cb.Header().Get("Referrer-Policy"))

	w := h.do(mux, codeForm(code, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	assert.Equal(t, "Bearer", tok["token_type"])
	assert.NotEmpty(t, tok["access_token"])
	assert.NotEmpty(t, tok["refresh_token"])
	assert.InDelta(t, 3600, tok["expires_in"], 5)
	assert.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}

func TestChatToken_CodeIsSingleUse(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	code, _ := h.login(p, p, nil)

	assert.Equal(t, http.StatusOK, h.do(mux, codeForm(code, nil)).Code)
	replay := h.do(mux, codeForm(code, nil))
	assert.Equal(t, http.StatusBadRequest, replay.Code)
	assert.Equal(t, "invalid_grant", oauthError(t, replay))
}

func TestChatToken_RefusalsBurnTheCode(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		form map[string]string
	}{
		"wrong verifier":          {map[string]string{"code_verifier": "A" + chatTestVerifier[1:]}},
		"short verifier":          {map[string]string{"code_verifier": "short"}},
		"missing verifier":        {map[string]string{"code_verifier": ""}},
		"challenge sent as plain": {map[string]string{"code_verifier": pkce.S256Challenge(chatTestVerifier)}},
		"redirect uri mismatch":   {map[string]string{"redirect_uri": chatTestRedirect + "/"}},
		"redirect uri missing":    {map[string]string{"redirect_uri": ""}},
	} {
		t.Run(name, func(t *testing.T) {
			h, p, mux := newPair(t)
			t.Parallel()
			code, _ := h.login(p, p, nil)

			bad := h.do(mux, codeForm(code, tc.form))
			assert.Equal(t, http.StatusBadRequest, bad.Code)
			assert.Equal(t, "invalid_grant", oauthError(t, bad))

			retry := h.do(mux, codeForm(code, nil))
			assert.Equal(t, http.StatusBadRequest, retry.Code, "the right verifier cannot be tried after a wrong one")
		})
	}
}

func TestChatToken_CodeIssuedToAnotherClientIsRefused(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	code, _ := h.login(p, p, nil)

	w := h.do(mux, codeForm(code, map[string]string{"client_id": "other-app"}))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_grant", oauthError(t, w))
}

func TestChatToken_UnknownClientAndGrantAndBodyFormat(t *testing.T) {
	_, _, mux := newPair(t)
	t.Parallel()

	unknown := httptest.NewRecorder()
	mux.ServeHTTP(unknown, codeForm("c", map[string]string{"client_id": "ghost"}))
	assert.Equal(t, "invalid_client", oauthError(t, unknown))

	for _, grant := range []string{"password", "client_credentials", "implicit", ""} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, tokenForm(grant, nil))
		assert.Equal(t, http.StatusBadRequest, w.Code, grant)
		assert.Equal(t, "unsupported_grant_type", oauthError(t, w), grant)
	}

	jsonReq := httptest.NewRequest(http.MethodPost, chatclient.TokenPath,
		strings.NewReader(`{"grant_type":"authorization_code","client_id":"chat-app"}`))
	jsonReq.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, jsonReq)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_request", oauthError(t, w))

	query := httptest.NewRequest(http.MethodPost, chatclient.TokenPath+"?grant_type=authorization_code&client_id=chat-app", nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, query)
	assert.Equal(t, http.StatusBadRequest, w.Code, "parameters in the query are not a form body")
}

func TestChatToken_CodeRedeemsOnceAcrossTwoPods(t *testing.T) {
	h := newChatHarness(t)
	t.Parallel()
	podA := h.provider()
	podB := h.provider()
	muxA, muxB := serve(podA), serve(podB)

	code, _ := h.login(podA, podA, nil)

	var ok, refused atomic.Int32
	var wg sync.WaitGroup
	for _, mux := range []*http.ServeMux{muxA, muxB, muxA, muxB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, codeForm(code, nil))
			if w.Code == http.StatusOK {
				ok.Add(1)
			} else {
				refused.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, ok.Load())
	assert.EqualValues(t, 3, refused.Load())
}

func TestChatLogin_CompletesOnAnotherPodThanItStartedOn(t *testing.T) {
	h := newChatHarness(t)
	t.Parallel()
	podA := h.provider()
	podB := h.provider()
	code, _ := h.login(podA, podB, nil)
	require.NotEmpty(t, code)
	assert.Equal(t, http.StatusOK, h.do(serve(podA), codeForm(code, nil)).Code)
}

func TestChatToken_ExpiredCodeIsRefused(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	code, _ := h.login(p, p, nil)

	db, err := store.Open(h.dbURL, slog.Default())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(context.Background(), `UPDATE chat_oauth_code SET expires_at = ?`, time.Now().Add(-time.Second).UnixMilli())
	require.NoError(t, err)

	w := h.do(mux, codeForm(code, nil))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	assert.Equal(t, "invalid_grant", oauthError(t, w))
}

func (h *chatHarness) refreshTokenFor(mux *http.ServeMux, p *Provider) string {
	h.t.Helper()
	code, _ := h.login(p, p, nil)
	w := h.do(mux, codeForm(code, nil))
	require.Equal(h.t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(h.t, json.Unmarshal(w.Body.Bytes(), &tok))
	return tok["refresh_token"].(string)
}

func TestChatToken_RefreshRotatesAndAReplayRevokesTheFamily(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	first := h.refreshTokenFor(mux, p)
	otherFamily := h.refreshTokenFor(mux, p)

	w := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": first}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var tok map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
	second := tok["refresh_token"].(string)
	assert.NotEqual(t, first, second)
	assert.NotEmpty(t, tok["access_token"])

	old := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": first}))
	assert.Equal(t, http.StatusBadRequest, old.Code)
	assert.Equal(t, "invalid_grant", oauthError(t, old))

	revoked := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": second}))
	assert.Equal(t, http.StatusBadRequest, revoked.Code, "the replay of the first token must revoke its successor")
	assert.Equal(t, "invalid_grant", oauthError(t, revoked))

	assert.Equal(t, http.StatusOK, h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": otherFamily})).Code,
		"a token from another code exchange is not revoked")
}

func TestChatToken_ARefreshThatLosesTheRotationRaceRevokesTheFamily(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	first := h.refreshTokenFor(mux, p)
	var winner string
	h.idp.mu.Lock()
	h.idp.duringRefresh = func() {
		w := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": first}))
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var tok map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tok))
		winner = tok["refresh_token"].(string)
	}
	h.idp.mu.Unlock()

	loser := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": first}))
	assert.Equal(t, http.StatusBadRequest, loser.Code)
	assert.Equal(t, "invalid_grant", oauthError(t, loser))

	revoked := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": winner}))
	assert.Equal(t, http.StatusBadRequest, revoked.Code, "the lost race must revoke the token the winner was issued")
}

func (h *chatHarness) refreshExpiries() []time.Time {
	h.t.Helper()
	db, err := store.Open(h.dbURL, slog.Default())
	require.NoError(h.t, err)
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(context.Background(), `SELECT expires_at FROM chat_oauth_refresh WHERE used_time IS NULL`)
	require.NoError(h.t, err)
	defer func() { _ = rows.Close() }()
	var out []time.Time
	for rows.Next() {
		var ms int64
		require.NoError(h.t, rows.Scan(&ms))
		out = append(out, time.UnixMilli(ms))
	}
	require.NoError(h.t, rows.Err())
	return out
}

func (h *chatHarness) expireRefreshTokensIn(d time.Duration) {
	h.t.Helper()
	db, err := store.Open(h.dbURL, slog.Default())
	require.NoError(h.t, err)
	defer func() { _ = db.Close() }()
	_, err = db.ExecContext(context.Background(), `UPDATE chat_oauth_refresh SET expires_at = ?`, time.Now().Add(d).UnixMilli())
	require.NoError(h.t, err)
}

func TestChatToken_RefreshTokenLastsTheIdleTimeoutAndEachRotationRenewsIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		idleSeconds int
		want        time.Duration
	}{
		"idle timeout set":           {idleSeconds: 4 * 60 * 60, want: 4 * time.Hour},
		"idle timeout off":           {idleSeconds: 0, want: chatRefreshMaxTTL},
		"idle timeout above the cap": {idleSeconds: 60 * 24 * 60 * 60, want: chatRefreshMaxTTL},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newChatHarness(t)
			p := h.provider()
			p.config.SAMAccessToken.IdleTimeoutSeconds = tc.idleSeconds
			mux := serve(p)

			issued := time.Now()
			rt := h.refreshTokenFor(mux, p)
			got := h.refreshExpiries()
			require.Len(t, got, 1)
			assert.WithinDuration(t, issued.Add(tc.want), got[0], time.Minute, "refresh token expiry after redeeming the code")

			h.expireRefreshTokensIn(time.Minute)
			rotated := time.Now()
			w := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": rt}))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			got = h.refreshExpiries()
			require.Len(t, got, 1)
			assert.WithinDuration(t, rotated.Add(tc.want), got[0], time.Minute, "refresh token expiry after a rotation")
		})
	}
}

func TestChatToken_RefreshForAnotherClientIsRefused(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	rt := h.refreshTokenFor(mux, p)

	w := h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": rt, "client_id": "other-app"}))
	assert.Equal(t, "invalid_grant", oauthError(t, w))
	assert.Equal(t, http.StatusOK, h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": rt})).Code,
		"another app presenting the token does not spend it")
}

func TestChatToken_ConcurrentRefreshYieldsOneSuccess(t *testing.T) {
	h := newChatHarness(t)
	t.Parallel()
	podA := h.provider()
	podB := h.provider()
	muxA, muxB := serve(podA), serve(podB)
	rt := h.refreshTokenFor(muxA, podA)

	var ok atomic.Int32
	var wg sync.WaitGroup
	for _, mux := range []*http.ServeMux{muxA, muxB, muxA, muxB, muxA, muxB} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, tokenForm("refresh_token", map[string]string{"refresh_token": rt}))
			if w.Code == http.StatusOK {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	assert.EqualValues(t, 1, ok.Load())
}

func TestChatLogin_WebUILoginAfterAChatAttemptIsUnchanged(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	p.oidcClient = h.natives[p]
	start := h.do(mux, httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(nil).Encode(), nil))
	require.Equal(t, http.StatusFound, start.Code)
	p.oidcClient = h.idp
	stale := cookiesOf(start)

	t.Run("login clears the stale cookie", func(t *testing.T) {
		p.oidcClient = h.natives[p]
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/login", nil)
		addCookies(req, stale)
		w := h.do(mux, req)
		p.oidcClient = h.idp
		require.Equal(t, http.StatusFound, w.Code)
		var cleared bool
		for _, c := range cookiesOf(w) {
			if c.Name == chatLoginCookieName && c.MaxAge < 0 {
				cleared = true
			}
		}
		assert.True(t, cleared)
	})

	t.Run("callback with a stale chat cookie still logs the web UI in", func(t *testing.T) {
		webState := "web-ui-state"
		rec := httptest.NewRecorder()
		setOIDCStateCookie(rec, webState, chatTestSessionKey, true)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/callback?code=idp-code&state="+webState, nil)
		for _, c := range stale {
			if c.Name == chatLoginCookieName {
				req.AddCookie(c)
			}
		}
		addCookies(req, rec.Result().Cookies())
		p.oidcClient = h.idp
		w := h.do(mux, req)

		require.Equal(t, http.StatusFound, w.Code)
		assert.True(t, strings.HasPrefix(w.Header().Get("Location"), "http://localhost:3000"), w.Header().Get("Location"))
		assert.NotContains(t, w.Header().Get("Location"), "chat.example.com")
		var session bool
		for _, c := range cookiesOf(w) {
			if c.Name == accessTokenCookieName && c.MaxAge > 0 {
				session = true
			}
		}
		assert.True(t, session, "the web UI session cookie is set")
	})
}

func TestChatLogin_NotServedWithoutRegisteredApps(t *testing.T) {
	h := newChatHarness(t)
	t.Parallel()
	p := h.provider()
	p.oidcClient = h.natives[p]
	p.config.ChatClients = nil
	w := h.do(serve(p), httptest.NewRequest(http.MethodGet, chatclient.AuthorizePath+"?"+authorizeQueryFor(nil).Encode(), nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestChatLogin_LogsNeverCarryCodesVerifiersOrTokens(t *testing.T) {
	h, p, mux := newPair(t)
	t.Parallel()
	code, cb := h.login(p, p, nil)
	bad := h.do(mux, codeForm(code, map[string]string{"code_verifier": "A" + chatTestVerifier[1:]}))
	require.Equal(t, http.StatusBadRequest, bad.Code)

	code2, _ := h.login(p, p, nil)
	ok := h.do(mux, codeForm(code2, nil))
	var tok map[string]any
	require.NoError(t, json.Unmarshal(ok.Body.Bytes(), &tok))
	h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": tok["refresh_token"].(string)}))
	h.do(mux, tokenForm("refresh_token", map[string]string{"refresh_token": "forged-" + tok["refresh_token"].(string)}))

	logs := h.logs.String()
	require.NotEmpty(t, logs, "the canary only proves something when the paths logged")
	for name, secret := range map[string]string{
		"authorization code": code,
		"second code":        code2,
		"verifier":           chatTestVerifier,
		"challenge":          pkce.S256Challenge(chatTestVerifier),
		"access token":       tok["access_token"].(string),
		"refresh token":      tok["refresh_token"].(string),
		"idp refresh token":  "idp-rt",
		"idp access token":   "idp-at",
		"redirect location":  cb.Header().Get("Location"),
	} {
		assert.NotContains(t, logs, secret, name)
	}
}
