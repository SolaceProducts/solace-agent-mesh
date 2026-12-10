// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package toolauth

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/strutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	reportServiceKey        = "report_service_oauth2"
	earlierReleasePromptRow = `{"code_verifier":"stored-verifier","state":"EARLIER","created_at":"2026-11-01T00:00:00Z"}`
)

type countingTokenServer struct {
	*httptest.Server
	refreshes atomic.Int64
}

func newCountingTokenServer(t *testing.T) *countingTokenServer {
	t.Helper()
	s := &countingTokenServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.PostForm.Get("grant_type") == "refresh_token" {
			s.refreshes.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "at-" + r.PostForm.Get("grant_type"),
			"refresh_token": "rt",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	t.Cleanup(s.Close)
	return s
}

func scopedConfig(srv *countingTokenServer, credentialKey string, scopes []string) *AuthConfig {
	return &AuthConfig{
		Type:          "oauth2",
		CredentialKey: credentialKey,
		Scheme: &OAuthScheme{
			AuthorizationURL: srv.URL + "/authorize",
			TokenURL:         srv.URL + "/token",
			Scopes:           scopes,
		},
		Credential: &AuthCredential{ClientID: "cid", ClientSecret: "csecret"},
	}
}

func handlerWithScopes(srv *countingTokenServer, credentialKey string, scopes ...string) *AuthHandler {
	return inOwnProcess(NewAuthHandler(scopedConfig(srv, credentialKey, scopes), slog.Default()))
}

func scopedHandler(srv *countingTokenServer, scopes ...string) *AuthHandler {
	return handlerWithScopes(srv, reportServiceKey, scopes...)
}

func signIn(t *testing.T, prompting, answering *AuthHandler, toolCtx *tool.Context) {
	t.Helper()
	signal, err := prompting.BuildAuthSignal(t.Context(), toolCtx)
	if err != nil {
		t.Fatalf("BuildAuthSignal: %v", err)
	}
	authURL, err := url.Parse(signal.AuthURI)
	if err != nil {
		t.Fatalf("parse auth URI: %v", err)
	}
	answer(t, answering, toolCtx, authURL.Query().Get("state"))
}

func answer(t *testing.T, answering *AuthHandler, toolCtx *tool.Context, state string) {
	t.Helper()
	if err := answering.HandleAuthResponse(t.Context(), &a2a.AuthResponseData{
		FunctionCallID:    toolCtx.ToolCallID,
		TargetAgentTaskID: toolCtx.ParentTaskID,
		Code:              "auth-code",
		CodeVerifier:      "response-verifier",
		State:             state,
	}, toolCtx); err != nil {
		t.Fatalf("HandleAuthResponse: %v", err)
	}
}

func storeRaw(t *testing.T, svc auth.CredentialService, userID, key, raw string) {
	t.Helper()
	if err := svc.Set(t.Context(), "TestAgent", "TestAgent", userID, key, raw); err != nil {
		t.Fatalf("store %s: %v", key, err)
	}
}

func storedGrantAt(t *testing.T, svc auth.CredentialService, credentialKey string) OAuthToken {
	t.Helper()
	raw, err := svc.Get(t.Context(), "TestAgent", "TestAgent", "user1", credentialKey)
	if err != nil {
		t.Fatalf("Get stored grant: %v", err)
	}
	var tok OAuthToken
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		t.Fatalf("decode stored grant %q: %v", raw, err)
	}
	return tok
}

func storedGrant(t *testing.T, credSvc *mockCredentialService) OAuthToken {
	t.Helper()
	return storedGrantAt(t, credSvc, reportServiceKey)
}

func expireStoredGrant(t *testing.T, credSvc *mockCredentialService) {
	t.Helper()
	tok := storedGrant(t, credSvc)
	tok.ExpiresAt = time.Now().Add(-time.Hour).Unix()
	data, err := json.Marshal(tok)
	if err != nil {
		t.Fatalf("encode grant: %v", err)
	}
	storeRaw(t, credSvc, "user1", reportServiceKey, string(data))
}

func TestScopeChange_ScopesAddedAfterSignInAskForANewSignIn(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	credSvc := newMockCredentialService()
	toolCtx := testToolCtx(credSvc)
	before := scopedHandler(srv, "reports.read")
	signIn(t, before, before, toolCtx)
	expireStoredGrant(t, credSvc)

	after := scopedHandler(srv, "reports.read", "reports.export", "reports.admin")
	if _, err := after.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
		t.Fatalf("GetOAuthToken after adding scopes = %v, want ErrAuthRequired", err)
	}
	if got := srv.refreshes.Load(); got != 0 {
		t.Errorf("refreshes = %d, want 0: refreshing returns only the original grant's scopes", got)
	}
	if got := after.CheckStoredCredential(t.Context(), toolCtx); got.Connected {
		t.Errorf("CheckStoredCredential() = %+v, want not connected while the grant lacks configured scopes", got)
	}

	signIn(t, after, after, toolCtx)
	if _, err := after.GetOAuthToken(t.Context(), toolCtx); err != nil {
		t.Fatalf("GetOAuthToken after signing in with the new scopes: %v", err)
	}
	if got := after.CheckStoredCredential(t.Context(), toolCtx); !got.Connected {
		t.Errorf("CheckStoredCredential() after the new sign-in = %+v, want connected", got)
	}
	if diff := cmp.Diff([]string{"reports.read", "reports.export", "reports.admin"}, storedGrant(t, credSvc).RequestedScopes); diff != "" {
		t.Errorf("RequestedScopes after the new sign-in (-want +got):\n%s", diff)
	}
}

func TestScopeChange_AToolSignedInWithNoScopesThatGainsOneAsksForANewSignIn(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	credSvc := newMockCredentialService()
	toolCtx := testToolCtx(credSvc)
	before := scopedHandler(srv)
	signIn(t, before, before, toolCtx)

	after := scopedHandler(srv, "reports.export")
	if _, err := after.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
		t.Errorf("GetOAuthToken after the tool gained its first scope = %v, want ErrAuthRequired", err)
	}
}

func TestScopeChange_AZeroScopeGrantKeepsItsEmptyRecordThroughARefresh(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	credSvc := newMockCredentialService()
	toolCtx := testToolCtx(credSvc)
	noScopes := scopedHandler(srv)
	signIn(t, noScopes, noScopes, toolCtx)
	expireStoredGrant(t, credSvc)

	if _, err := noScopes.GetOAuthToken(t.Context(), toolCtx); err != nil {
		t.Fatalf("GetOAuthToken: %v", err)
	}
	if got := srv.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
	if diff := cmp.Diff([]string{}, storedGrant(t, credSvc).RequestedScopes); diff != "" {
		t.Errorf("RequestedScopes after the refresh (-want +got):\n%s", diff)
	}
	if _, err := scopedHandler(srv, "reports.export").GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
		t.Errorf("GetOAuthToken once the tool gains a scope = %v, want ErrAuthRequired", err)
	}
}

func TestScopeChange_RemovingAScopeKeepsTheGrantAndItsRequestedScopes(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	credSvc := newMockCredentialService()
	toolCtx := testToolCtx(credSvc)
	before := scopedHandler(srv, "reports.read", "reports.export")
	signIn(t, before, before, toolCtx)
	expireStoredGrant(t, credSvc)

	after := scopedHandler(srv, "reports.read")
	if _, err := after.GetOAuthToken(t.Context(), toolCtx); err != nil {
		t.Fatalf("GetOAuthToken after removing a scope: %v, want the grant refreshed", err)
	}
	if got := srv.refreshes.Load(); got != 1 {
		t.Errorf("refreshes = %d, want 1", got)
	}
	if diff := cmp.Diff([]string{"reports.read", "reports.export"}, storedGrant(t, credSvc).RequestedScopes); diff != "" {
		t.Errorf("RequestedScopes after the refresh (-want +got):\n%s", diff)
	}
}

func TestScopeChange_AStoredGrantIsCheckedOnlyWhenItsRequestedScopesAreRecorded(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		storedGrant      string
		wantAuthRequired bool
		wantRefreshes    int64
		wantRequested    []string
	}{
		{
			name:             "a grant recorded with no scopes asks for a sign-in",
			storedGrant:      `{"access_token":"expired-at","refresh_token":"rt","token_type":"Bearer","expires_at":1,"requested_scopes":[]}`,
			wantAuthRequired: true,
			wantRefreshes:    0,
			wantRequested:    []string{},
		},
		{
			name:             "a grant whose requested scopes are null refreshes and stays unrecorded",
			storedGrant:      `{"access_token":"expired-at","refresh_token":"rt","token_type":"Bearer","expires_at":1,"requested_scopes":null}`,
			wantAuthRequired: false,
			wantRefreshes:    1,
			wantRequested:    nil,
		},
		{
			name:             "a grant from before scopes were recorded refreshes and stays unrecorded",
			storedGrant:      `{"access_token":"expired-at","refresh_token":"rt","token_type":"Bearer","expires_at":1,"scope":"reports.read"}`,
			wantAuthRequired: false,
			wantRefreshes:    1,
			wantRequested:    nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newCountingTokenServer(t)
			credSvc := newMockCredentialService()
			storeRaw(t, credSvc, "user1", reportServiceKey, tt.storedGrant)

			_, err := scopedHandler(srv, "reports.read").GetOAuthToken(t.Context(), testToolCtx(credSvc))

			if got := errors.Is(err, ErrAuthRequired); got != tt.wantAuthRequired {
				t.Errorf("GetOAuthToken error = %v, want auth required %v", err, tt.wantAuthRequired)
			}
			if got := srv.refreshes.Load(); got != tt.wantRefreshes {
				t.Errorf("refreshes = %d, want %d", got, tt.wantRefreshes)
			}
			if diff := cmp.Diff(tt.wantRequested, storedGrant(t, credSvc).RequestedScopes); diff != "" {
				t.Errorf("stored RequestedScopes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScopeChange_ARefreshThroughTheSharedStoreKeepsTheRequestedScopes(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	svc, _ := sharedCredentialStores(t)
	grant := expiredToken("signed-in")
	grant.RequestedScopes = []string{"reports.read"}
	setStoredToken(t, svc, grant)

	h := handlerWithScopes(srv, "test_key", "reports.read")
	if _, err := h.GetOAuthToken(t.Context(), replicaToolCtx(svc)); err != nil {
		t.Fatalf("GetOAuthToken: %v", err)
	}
	if got := srv.refreshes.Load(); got != 1 {
		t.Fatalf("refreshes = %d, want 1", got)
	}
	if diff := cmp.Diff([]string{"reports.read"}, storedGrantAt(t, svc, "test_key").RequestedScopes); diff != "" {
		t.Errorf("RequestedScopes after a refresh through the shared store (-want +got):\n%s", diff)
	}
}

func TestScopeChange_ScopesChangedBetweenPromptAndAnswerRecordThePromptedScopes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		promptingScopes []string
		want            []string
	}{
		{name: "a prompt for some of the scopes records those scopes", promptingScopes: []string{"reports.read"}, want: []string{"reports.read"}},
		{name: "a prompt for no scopes records an empty set", promptingScopes: nil, want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newCountingTokenServer(t)
			credSvc := newMockCredentialService()
			toolCtx := testToolCtx(credSvc)
			answering := scopedHandler(srv, "reports.read", "reports.export")

			signIn(t, scopedHandler(srv, tt.promptingScopes...), answering, toolCtx)

			if diff := cmp.Diff(tt.want, storedGrant(t, credSvc).RequestedScopes); diff != "" {
				t.Errorf("RequestedScopes (-want +got):\n%s", diff)
			}
			if _, err := answering.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
				t.Errorf("GetOAuthToken = %v, want ErrAuthRequired for the scopes the prompt did not ask for", err)
			}
			if got := answering.CheckStoredCredential(t.Context(), toolCtx); got.Connected {
				t.Errorf("CheckStoredCredential() of an unexpired grant lacking a configured scope = %+v, want not connected", got)
			}
		})
	}
}

func TestScopeChange_RecordedScopesOfAnAnswer(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name            string
		promptRows      []string
		state           string
		answeringScopes []string
		want            []string
	}{
		{
			name:            "no prompt row records the tool's current scopes",
			answeringScopes: []string{"reports.read", "reports.export"},
			want:            []string{"reports.read", "reports.export"},
		},
		{
			name:            "no prompt row for a tool without scopes records an empty set",
			answeringScopes: nil,
			want:            []string{},
		},
		{
			name:            "an unreadable prompt row records the tool's current scopes",
			promptRows:      []string{`not json`},
			state:           "UNREADABLE",
			answeringScopes: []string{"reports.read", "reports.export"},
			want:            []string{"reports.read", "reports.export"},
		},
		{
			name:            "a prompt row of an earlier release records the tool's current scopes",
			promptRows:      []string{earlierReleasePromptRow},
			state:           "EARLIER",
			answeringScopes: []string{"reports.read", "reports.export"},
			want:            []string{"reports.read", "reports.export"},
		},
		{
			name:            "a prompt row that asked for no scopes records an empty set",
			promptRows:      []string{`{"code_verifier":"stored-verifier","state":"EMPTY","created_at":"2026-11-01T00:00:00Z","scopes":[]}`},
			state:           "EMPTY",
			answeringScopes: []string{"reports.read", "reports.export"},
			want:            []string{},
		},
		{
			name:            "a prompt row records the scopes it asked for",
			promptRows:      []string{`{"code_verifier":"stored-verifier","state":"READ","created_at":"2026-11-01T00:00:00Z","scopes":["reports.read"]}`},
			state:           "READ",
			answeringScopes: []string{"reports.read", "reports.export"},
			want:            []string{"reports.read"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newCountingTokenServer(t)
			credSvc := newMockCredentialService()
			toolCtx := testToolCtx(credSvc)
			for _, row := range tt.promptRows {
				storeRaw(t, credSvc, "user1", reportServiceKey+":"+toolCtx.ToolCallID+pendingAuthKeySuffix, row)
			}

			answer(t, scopedHandler(srv, tt.answeringScopes...), toolCtx, tt.state)

			if diff := cmp.Diff(tt.want, storedGrant(t, credSvc).RequestedScopes); diff != "" {
				t.Errorf("RequestedScopes (-want +got):\n%s", diff)
			}
		})
	}
}

func TestScopeChange_HandlersSharingAKeyWithNestedScopesShareOneGrant(t *testing.T) {
	t.Parallel()
	srv := newCountingTokenServer(t)
	credSvc := newMockCredentialService()
	toolCtx := testToolCtx(credSvc)
	narrow := scopedHandler(srv, "reports.read")
	wide := scopedHandler(srv, "reports.read", "reports.export")

	signIn(t, wide, wide, toolCtx)

	for name, h := range map[string]*AuthHandler{"narrow": narrow, "wide": wide} {
		if _, err := h.GetOAuthToken(t.Context(), toolCtx); err != nil {
			t.Errorf("%s handler GetOAuthToken = %v, want the shared grant", name, err)
		}
		if got := h.CheckStoredCredential(t.Context(), toolCtx); !got.Connected {
			t.Errorf("%s handler CheckStoredCredential() = %+v, want connected", name, got)
		}
	}
}

type driftCall struct {
	userID                string
	trigger               string
	authPromptUnavailable bool
}

func TestScopeChange_WarnsOnceForAUserWhoseRunCannotPrompt(t *testing.T) {
	t.Parallel()
	unattended := driftCall{userID: "user1", authPromptUnavailable: true}
	interactive := driftCall{userID: "user1"}
	tests := []struct {
		name         string
		calls        []driftCall
		wantWarnings int
	}{
		{name: "a run that cannot prompt warns once", calls: []driftCall{unattended, unattended, unattended}, wantWarnings: 1},
		{
			name:         "an eval run of a service account warns once",
			calls:        []driftCall{{userID: "system:nightly-evals", trigger: a2a.TriggerEval}, {userID: "system:nightly-evals", trigger: a2a.TriggerEval}},
			wantWarnings: 1,
		},
		{name: "an interactive run does not warn", calls: []driftCall{interactive, interactive, interactive}, wantWarnings: 0},
		{name: "an interactive run leaves the warning for a later run that cannot prompt", calls: []driftCall{interactive, unattended}, wantWarnings: 1},
		{
			name:         "each user whose run cannot prompt is warned once",
			calls:        []driftCall{unattended, {userID: "user2", authPromptUnavailable: true}, unattended},
			wantWarnings: 2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newCountingTokenServer(t)
			credSvc := newMockCredentialService()
			capture := &capturingLogHandler{}
			h := inOwnProcess(NewAuthHandler(scopedConfig(srv, reportServiceKey, []string{"reports.read", "reports.export"}), slog.New(capture)))

			for _, call := range tt.calls {
				storeRaw(t, credSvc, call.userID, reportServiceKey,
					`{"access_token":"at","refresh_token":"rt","token_type":"Bearer","expires_at":4102444800,"requested_scopes":["reports.read"]}`)
				toolCtx := &tool.Context{
					AgentName:             "TestAgent",
					UserID:                call.userID,
					Trigger:               call.trigger,
					AuthPromptUnavailable: call.authPromptUnavailable,
					CredentialService:     credSvc,
				}
				if _, err := h.GetOAuthToken(t.Context(), toolCtx); !errors.Is(err, ErrAuthRequired) {
					t.Fatalf("GetOAuthToken = %v, want ErrAuthRequired", err)
				}
			}

			warnings := 0
			for _, r := range capture.records {
				if r.Message == scopeDriftLogMessage && r.Level == slog.LevelWarn {
					warnings++
					if recordHasAttr(r, "userID", nil) || !recordHasAttr(r, "userFP", nil) {
						t.Errorf("scope-drift warning must carry userFP and not the raw userID")
					}
				}
			}
			if warnings != tt.wantWarnings {
				t.Errorf("scope-drift warnings = %d, want %d", warnings, tt.wantWarnings)
			}
		})
	}
}

func TestScopeChange_ConfiguredScopes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		authType     string
		schemes      []OAuthScheme
		wantScopes   []string
		wantDeclared bool
	}{
		{name: "an oauth2 tool with scopes declares them", authType: "oauth2", schemes: []OAuthScheme{{Scopes: []string{"reports.read"}}}, wantScopes: []string{"reports.read"}, wantDeclared: true},
		{name: "an oauth2 tool without a scheme declares nothing", authType: "oauth2", wantScopes: nil, wantDeclared: false},
		{name: "an oauth2 tool with no scopes declares nothing", authType: "oauth2", schemes: []OAuthScheme{{}}, wantScopes: nil, wantDeclared: false},
		{name: "a bearer tool declares nothing", authType: "bearer", schemes: []OAuthScheme{{Scopes: []string{"reports.read"}}}, wantScopes: nil, wantDeclared: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &AuthConfig{Type: tt.authType, CredentialKey: reportServiceKey}
			for i := range tt.schemes {
				cfg.Scheme = &tt.schemes[i]
			}

			scopes, declared := NewAuthHandler(cfg, slog.Default()).ConfiguredScopes()

			if diff := cmp.Diff(tt.wantScopes, scopes); diff != "" {
				t.Errorf("ConfiguredScopes() scopes (-want +got):\n%s", diff)
			}
			if declared != tt.wantDeclared {
				t.Errorf("ConfiguredScopes() declared = %v, want %v", declared, tt.wantDeclared)
			}
		})
	}
}

func TestScopeChange_ConfiguredScopesReturnsACopy(t *testing.T) {
	t.Parallel()
	cfg := &AuthConfig{Type: "oauth2", CredentialKey: reportServiceKey, Scheme: &OAuthScheme{Scopes: []string{"reports.read"}}}
	h := NewAuthHandler(cfg, slog.Default())

	scopes, _ := h.ConfiguredScopes()
	scopes[0] = "reports.admin"

	if diff := cmp.Diff([]string{"reports.read"}, cfg.Scheme.Scopes); diff != "" {
		t.Errorf("configured scopes after changing the returned slice (-want +got):\n%s", diff)
	}
}

func recordAttr(r slog.Record, key string) (string, bool) {
	var value string
	found := false
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			value, found = a.Value.String(), true
			return false
		}
		return true
	})
	return value, found
}

func TestScopeChange_AnswerWarningsNameTheUserByFingerprint(t *testing.T) {
	t.Parallel()
	const (
		csrfSkipped         = "OAuth2 CSRF state validation skipped: pending state unavailable, exchange will use response-carried verifier and the grant will record the tool's current scopes"
		earlierReleaseIssue = "the sign-in prompt was written by an earlier release; recording the tool's current scopes for the grant"
	)
	tests := []struct {
		name        string
		promptRows  []string
		state       string
		wantMessage string
		wantReason  string
		wantError   bool
		wantTaskID  bool
	}{
		{name: "no prompt row warns without an error", wantMessage: csrfSkipped, wantReason: "not_found", wantError: false, wantTaskID: true},
		{name: "an unreadable prompt row warns with the error", promptRows: []string{`not json`}, state: "UNREADABLE", wantMessage: csrfSkipped, wantReason: "load_error", wantError: true, wantTaskID: true},
		{
			name:        "a prompt row of an earlier release warns with the task",
			promptRows:  []string{earlierReleasePromptRow},
			state:       "EARLIER",
			wantMessage: earlierReleaseIssue, wantReason: "", wantError: false, wantTaskID: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newCountingTokenServer(t)
			credSvc := newMockCredentialService()
			toolCtx := testToolCtx(credSvc)
			for _, row := range tt.promptRows {
				storeRaw(t, credSvc, "user1", reportServiceKey+":"+toolCtx.ToolCallID+pendingAuthKeySuffix, row)
			}
			capture := &capturingLogHandler{}
			h := inOwnProcess(NewAuthHandler(scopedConfig(srv, reportServiceKey, []string{"reports.read"}), slog.New(capture)))

			answer(t, h, toolCtx, tt.state)

			r, ok := capture.firstWithMessage(tt.wantMessage)
			if !ok {
				t.Fatalf("no warning %q", tt.wantMessage)
			}
			if r.Level != slog.LevelWarn {
				t.Errorf("level = %s, want WARN", r.Level)
			}
			if got, _ := recordAttr(r, "userFP"); got != strutil.PIIFingerprint("user1") {
				t.Errorf("userFP = %q, want the fingerprint of the user", got)
			}
			if _, raw := recordAttr(r, "userID"); raw {
				t.Errorf("warning carries the raw userID")
			}
			if got, _ := recordAttr(r, "reason"); got != tt.wantReason {
				t.Errorf("reason = %q, want %q", got, tt.wantReason)
			}
			if _, got := recordAttr(r, "error"); got != tt.wantError {
				t.Errorf("error attribute present = %v, want %v", got, tt.wantError)
			}
			if _, got := recordAttr(r, "taskID"); got != tt.wantTaskID {
				t.Errorf("taskID attribute present = %v, want %v", got, tt.wantTaskID)
			}
		})
	}
}
