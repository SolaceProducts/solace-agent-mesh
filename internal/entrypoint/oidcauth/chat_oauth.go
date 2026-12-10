// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package oidcauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/pkce"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/chatclient"
)

const (
	chatLoginCookieName = "sam_chat_login"
	chatLoginTTL        = 5 * time.Minute
	chatCodeTTL         = time.Minute
	chatRefreshMaxTTL   = 30 * 24 * time.Hour

	maxChatAppStateLen = 512
	maxChatFormBytes   = 16 << 10

	authReasonChatLogin           = "chat_oauth_login"
	authReasonChatTokenOutOfScope = "chat_token_out_of_scope"
)

var (
	pkceChallengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	pkceVerifierPattern  = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
)

type chatLogin struct {
	ClientID      string `json:"c"`
	RedirectURI   string `json:"r"`
	AppState      string `json:"s"`
	CodeChallenge string `json:"k"`
	IDPState      string `json:"i"`
	ExpiresAt     int64  `json:"e"`
}

const refreshTokenInvalidMessage = "the refresh token is invalid or expired"

func (p *Provider) EnableChatLogin(records *chatclient.Records) {
	p.chatRecords = records
}

func (p *Provider) chatLoginEnabled() bool {
	return p.chatRecords != nil && p.config.ChatClients.Len() > 0
}

func (p *Provider) registerChatLoginRoutes(mux *http.ServeMux) {
	if !p.chatLoginEnabled() {
		return
	}
	mux.HandleFunc("GET "+chatclient.AuthorizePath, p.handleChatAuthorize)
	mux.HandleFunc("POST "+chatclient.TokenPath, p.handleChatToken)
}

func (p *Provider) handleChatAuthorize(w http.ResponseWriter, r *http.Request) {
	native, ok := p.oidcClient.(*NativeOIDCClient)
	if !ok {
		auth.WriteError(w, http.StatusServiceUnavailable, auth.ErrorServerConfiguration, "Login URL not configured")
		return
	}
	q := r.URL.Query()
	client, found := p.config.ChatClients.Lookup(q.Get("client_id"))
	if !found {
		p.logger.Warn("chat login rejected: unknown client_id")
		writeChatAuthorizeError(w, "invalid_request", "client_id is not registered")
		return
	}
	redirectURI := q.Get("redirect_uri")
	if !client.AllowsRedirect(redirectURI) {
		p.logger.Warn("chat login rejected: redirect_uri is not registered for the client", "clientId", client.ID)
		writeChatAuthorizeError(w, "invalid_request", "redirect_uri does not match a registered URI")
		return
	}
	login := chatLogin{
		ClientID:      client.ID,
		RedirectURI:   redirectURI,
		AppState:      q.Get("state"),
		CodeChallenge: q.Get("code_challenge"),
	}
	if reason := chatAuthorizeRefusal(q, login); reason != "" {
		p.logger.Warn("chat login rejected", "clientId", client.ID, "reason", reason)
		redirectChatError(w, r, login, "invalid_request", reason)
		return
	}
	login.IDPState = generateState()
	login.ExpiresAt = time.Now().Add(chatLoginTTL).Unix()
	payload, err := json.Marshal(login)
	if err != nil {
		redirectChatError(w, r, login, "server_error", "")
		return
	}
	setSignedCookie(w, cookieOpts{
		Name:     chatLoginCookieName,
		MaxAge:   int(chatLoginTTL.Seconds()),
		Secure:   p.cookieSecure(),
		SameSite: http.SameSiteLaxMode,
	}, string(payload), p.config.SessionSecretKey)
	p.redirectToIDP(w, r, native, q, login.IDPState)
}

func chatAuthorizeRefusal(q url.Values, login chatLogin) string {
	switch {
	case q.Get("response_type") != "code":
		return "response_type must be code"
	case q.Get("code_challenge_method") != "S256":
		return "code_challenge_method must be S256"
	case !pkceChallengePattern.MatchString(login.CodeChallenge):
		return "code_challenge must be a base64url SHA-256 digest"
	case login.AppState == "":
		return "state is required"
	case len(login.AppState) > maxChatAppStateLen:
		return "state is too long"
	}
	return ""
}

func (p *Provider) chatLoginFrom(r *http.Request) *chatLogin {
	if !p.chatLoginEnabled() {
		return nil
	}
	raw, err := getSignedCookie(r, chatLoginCookieName, p.config.SessionSecretKey)
	if err != nil {
		return nil
	}
	var login chatLogin
	if json.Unmarshal([]byte(raw), &login) != nil {
		return nil
	}
	if login.ExpiresAt < time.Now().Unix() {
		return nil
	}
	if login.IDPState == "" || subtle.ConstantTimeCompare([]byte(login.IDPState), []byte(r.URL.Query().Get("state"))) != 1 {
		return nil
	}
	client, found := p.config.ChatClients.Lookup(login.ClientID)
	if !found || !client.AllowsRedirect(login.RedirectURI) {
		return nil
	}
	return &login
}

func (p *Provider) clearChatLoginCookie(w http.ResponseWriter) {
	clearSignedCookie(w, chatLoginCookieName, p.cookieSecure())
}

func (p *Provider) handleChatCallback(w http.ResponseWriter, r *http.Request, login *chatLogin) {
	ctx := r.Context()
	p.clearChatLoginCookie(w)
	code := r.URL.Query().Get("code")
	if code == "" {
		reason := authReasonOIDCMissingCode
		oauthError := "server_error"
		if r.URL.Query().Get("error") == "access_denied" {
			oauthError = "access_denied"
		}
		p.logAuthEvent(ctx, "", false, reason)
		redirectChatError(w, r, *login, oauthError, "")
		return
	}
	tokenResp, err := p.oidcClient.ExchangeCode(ctx, code, p.callbackURI(), "")
	if err != nil {
		p.logger.Error("chat login: code exchange failed", "error", err)
		p.logAuthEvent(ctx, "", false, authReasonOIDCCodeExchangeFail)
		redirectChatError(w, r, *login, "server_error", "")
		return
	}
	samToken, userInfo, _, fail := p.mintFromOIDCResponse(ctx, tokenResp, " during chat login", "", auth.AuthMethodChatApp)
	if fail != nil {
		p.logAuthEvent(ctx, "", false, fail.reason)
		oauthError := "access_denied"
		if fail.status >= http.StatusInternalServerError {
			oauthError = "server_error"
		}
		redirectChatError(w, r, *login, oauthError, "")
		return
	}
	p.completeChatLogin(ctx, w, r, login, tokenResp, samToken, p.resolveUserID(userInfo))
}

func (p *Provider) completeChatLogin(ctx context.Context, w http.ResponseWriter, r *http.Request, login *chatLogin, tokenResp *TokenResponse, samToken, subject string) {
	code := generateState()
	err := p.chatRecords.PutCode(ctx, code, chatclient.Code{
		ClientID:        login.ClientID,
		RedirectURI:     login.RedirectURI,
		CodeChallenge:   login.CodeChallenge,
		AccessToken:     samToken,
		AccessExpiresAt: time.Now().Add(p.config.SAMAccessToken.TTL()),
		IDPRefreshToken: tokenResp.RefreshToken,
		Subject:         subject,
	}, chatCodeTTL)
	if err != nil {
		p.logger.Error("chat login: storing the authorization code failed", "error", err)
		redirectChatError(w, r, *login, "server_error", "")
		return
	}
	p.logAuthEvent(ctx, subject, true, authReasonChatLogin)
	redirectChat(w, r, *login, url.Values{"code": {code}})
}

func redirectChatError(w http.ResponseWriter, r *http.Request, login chatLogin, code, description string) {
	v := url.Values{"error": {code}}
	if description != "" {
		v.Set("error_description", description)
	}
	redirectChat(w, r, login, v)
}

func redirectChat(w http.ResponseWriter, r *http.Request, login chatLogin, params url.Values) {
	target, err := url.Parse(login.RedirectURI)
	if err != nil {
		writeChatAuthorizeError(w, "server_error", "")
		return
	}
	q := target.Query()
	for k, v := range params {
		q.Set(k, v[0])
	}
	if login.AppState != "" {
		q.Set("state", login.AppState)
	}
	target.RawQuery = q.Encode()
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func writeChatAuthorizeError(w http.ResponseWriter, code, description string) {
	writeChatOAuthError(w, http.StatusBadRequest, code, description)
}

func writeChatOAuthError(w http.ResponseWriter, status int, code, description string) {
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	writeChatOAuthJSON(w, status, body)
}

func writeChatOAuthJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func (p *Provider) handleChatToken(w http.ResponseWriter, r *http.Request) {
	if mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mediaType != "application/x-www-form-urlencoded" {
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_request", "the body must be application/x-www-form-urlencoded")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxChatFormBytes)
	if err := r.ParseForm(); err != nil {
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_request", "the body must be application/x-www-form-urlencoded")
		return
	}
	client, found := p.config.ChatClients.Lookup(r.PostFormValue("client_id"))
	if !found {
		p.logger.Warn("chat token: unknown client_id", "clientIP", auth.ClientIP(r))
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_client", "client_id is not registered")
		return
	}
	switch r.PostFormValue("grant_type") {
	case "authorization_code":
		p.redeemChatCode(w, r, client)
	case "refresh_token":
		p.refreshChatToken(w, r, client)
	default:
		writeChatOAuthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (p *Provider) redeemChatCode(w http.ResponseWriter, r *http.Request, client chatclient.Client) {
	ctx := r.Context()
	rec, err := p.chatRecords.TakeCode(ctx, r.PostFormValue("code"))
	if err != nil {
		p.logger.Error("chat token: reading the authorization code failed", "error", err)
		writeChatOAuthError(w, http.StatusServiceUnavailable, "server_error", "")
		return
	}
	if reason := chatCodeRefusal(rec, client, r); reason != "" {
		p.logger.Warn("chat token: authorization code refused", "clientId", client.ID, "reason", reason)
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_grant", "the authorization code is invalid, expired or already used")
		return
	}
	refresh := ""
	if rec.IDPRefreshToken != "" {
		refresh = generateState()
		err := p.chatRecords.PutRefresh(ctx, refresh, chatclient.Refresh{
			ClientID: client.ID, IDPRefreshToken: rec.IDPRefreshToken, Subject: rec.Subject,
		}, p.chatRefreshTTL())
		if err != nil {
			p.logger.Error("chat token: storing the refresh token failed", "error", err)
			writeChatOAuthError(w, http.StatusServiceUnavailable, "server_error", "")
			return
		}
	}
	p.writeChatTokens(w, rec.AccessToken, time.Until(rec.AccessExpiresAt), refresh)
}

func chatCodeRefusal(rec *chatclient.Code, client chatclient.Client, r *http.Request) string {
	verifier := r.PostFormValue("code_verifier")
	switch {
	case rec == nil:
		return "unknown, expired or already redeemed"
	case rec.ClientID != client.ID:
		return "issued to another client"
	case rec.RedirectURI != r.PostFormValue("redirect_uri"):
		return "redirect_uri differs from the authorization request"
	case !pkceVerifierPattern.MatchString(verifier):
		return "code_verifier is missing or malformed"
	case subtle.ConstantTimeCompare([]byte(pkce.S256Challenge(verifier)), []byte(rec.CodeChallenge)) != 1:
		return "code_verifier does not match the challenge"
	}
	return ""
}

func (p *Provider) refreshChatToken(w http.ResponseWriter, r *http.Request, client chatclient.Client) {
	ctx := r.Context()
	presented := r.PostFormValue("refresh_token")
	rec, err := p.chatRecords.GetRefresh(ctx, presented)
	if err != nil {
		p.logger.Error("chat token: reading the refresh token failed", "error", err)
		writeChatOAuthError(w, http.StatusServiceUnavailable, "server_error", "")
		return
	}
	if rec == nil {
		p.revokeIfReplayed(ctx, presented, client, r)
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_grant", refreshTokenInvalidMessage)
		return
	}
	if rec.ClientID != client.ID {
		p.logger.Warn("chat token: refresh token refused", "clientId", client.ID, "reason", "issued to another client")
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_grant", refreshTokenInvalidMessage)
		return
	}
	tokenResp, err := p.oidcClient.RefreshToken(ctx, rec.IDPRefreshToken)
	if err != nil {
		if !refreshWasRefusedByIDP(err) {
			p.logger.Warn("chat token: the identity provider could not be reached for the refresh", "clientId", client.ID, "errorType", fmt.Sprintf("%T", err))
			writeChatOAuthError(w, http.StatusServiceUnavailable, "server_error", "")
			return
		}
		p.logger.Warn("chat token: the identity provider refused the refresh", "clientId", client.ID)
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_grant", refreshTokenInvalidMessage)
		return
	}
	samToken, _, _, fail := p.mintFromOIDCResponse(ctx, tokenResp, " during chat refresh", rec.Subject, auth.AuthMethodChatApp)
	if fail != nil {
		status, code := http.StatusBadRequest, "invalid_grant"
		if fail.status >= http.StatusInternalServerError {
			status, code = http.StatusServiceUnavailable, "server_error"
		}
		writeChatOAuthError(w, status, code, "")
		return
	}
	next := generateState()
	idpRefresh := tokenResp.RefreshToken
	if idpRefresh == "" {
		idpRefresh = rec.IDPRefreshToken
	}
	rotated, err := p.chatRecords.RotateRefresh(ctx, presented, next, chatclient.Refresh{
		ClientID: client.ID, IDPRefreshToken: idpRefresh, Subject: rec.Subject,
	}, p.chatRefreshTTL())
	if err != nil {
		p.logger.Error("chat token: rotating the refresh token failed", "error", err)
		writeChatOAuthError(w, http.StatusServiceUnavailable, "server_error", "")
		return
	}
	if !rotated {
		p.revokeIfReplayed(ctx, presented, client, r)
		writeChatOAuthError(w, http.StatusBadRequest, "invalid_grant", refreshTokenInvalidMessage)
		return
	}
	p.writeChatTokens(w, samToken, p.config.SAMAccessToken.TTL(), next)
}

func (p *Provider) revokeIfReplayed(ctx context.Context, presented string, client chatclient.Client, r *http.Request) {
	revoked, err := p.chatRecords.RevokeReplayedFamily(ctx, presented)
	switch {
	case err != nil:
		p.logger.Error("chat token: revoking a replayed refresh token's family failed", "clientId", client.ID, "error", err)
	case revoked:
		p.logger.Warn("chat token: refresh token replayed, its token family is revoked", "clientId", client.ID, "clientIP", auth.ClientIP(r))
	default:
		p.logger.Warn("chat token: refresh token refused", "clientId", client.ID, "reason", "unknown or expired")
	}
}

func (p *Provider) chatRefreshTTL() time.Duration {
	if idle := p.config.SAMAccessToken.IdleTimeout(); idle > 0 && idle < chatRefreshMaxTTL {
		return idle
	}
	return chatRefreshMaxTTL
}

func (p *Provider) writeChatTokens(w http.ResponseWriter, accessToken string, validFor time.Duration, refreshToken string) {
	body := map[string]any{
		"access_token": accessToken,
		"token_type":   "Bearer",
		"expires_in":   int(validFor.Seconds()),
	}
	if refreshToken != "" {
		body["refresh_token"] = refreshToken
	}
	writeChatOAuthJSON(w, http.StatusOK, body)
}
