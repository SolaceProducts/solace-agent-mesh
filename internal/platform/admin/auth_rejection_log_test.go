// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	samauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/trust"
)

type rejectionLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type rejectionLogCapture struct {
	mu      sync.Mutex
	records []rejectionLogRecord
}

func (c *rejectionLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (c *rejectionLogCapture) WithAttrs([]slog.Attr) slog.Handler       { return c }
func (c *rejectionLogCapture) WithGroup(string) slog.Handler            { return c }
func (c *rejectionLogCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, rejectionLogRecord{level: r.Level, msg: r.Message, attrs: attrs})
	return nil
}

func (c *rejectionLogCapture) snapshot() []rejectionLogRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]rejectionLogRecord(nil), c.records...)
}

func captureAllLogs(t *testing.T) *rejectionLogCapture {
	t.Helper()
	capture := &rejectionLogCapture{}
	previous := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return capture
}

const (
	monitorUserAgent = "synthetic-monitor/1.0"
	monitorClientIP  = "203.0.113.7"
	invalidTokenMsg  = "gateway auth: invalid token"
)

func rejectedRequest(path, authorization string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if authorization != "" {
		req.Header.Set("Authorization", authorization)
	}
	req.Header.Set("User-Agent", monitorUserAgent)
	req.Header.Set("X-Forwarded-For", monitorClientIP)
	return req
}

func serveRejected(t *testing.T, mw func(http.Handler) http.Handler, req *http.Request) int {
	t.Helper()
	w := httptest.NewRecorder()
	mw(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a rejected request reached the handler")
	})).ServeHTTP(w, req)
	return w.Code
}

func assertCarriesRequest(t *testing.T, r rejectionLogRecord, path, secret string) {
	t.Helper()
	for key, want := range map[string]string{
		"method":    http.MethodGet,
		"path":      path,
		"clientIP":  monitorClientIP,
		"userAgent": monitorUserAgent,
	} {
		if r.attrs[key] != want {
			t.Errorf("%q logged %s = %q, want %q", r.msg, key, r.attrs[key], want)
		}
	}
	assertNoSecret(t, r, secret)
}

func identityProviderToken(t *testing.T) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": "https://login.example.com/tenant/v2.0",
		"sub": "monitor-app",
		"exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func unregisteredGatewayToken(t *testing.T) string {
	t.Helper()
	km, err := trust.NewKeyManager("unregistered-gw")
	if err != nil {
		t.Fatal(err)
	}
	token, err := trust.NewSigner(km, "unregistered-gw", time.Hour, 24*time.Hour).Sign(trust.SignClaims{Subject: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestPlatformAuthMiddleware_LogsAnIdentityProviderTokenOncePerRequest(t *testing.T) {
	capture := captureAllLogs(t)
	verifier := trust.NewVerifier(trust.NewRegistry(), 5*time.Second, slog.New(capture))
	mw := NewAuthMiddleware(verifier, nil, resolvedKeyAuthority(), slog.New(capture))
	token := identityProviderToken(t)
	const path = "/api/v1/notify/inbox"

	for range 3 {
		if code := serveRejected(t, mw, rejectedRequest(path, "Bearer "+token)); code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	}

	var handlerLines, verifierLines []rejectionLogRecord
	for _, r := range capture.snapshot() {
		assertNoSecret(t, r, token)
		if r.msg == invalidTokenMsg {
			handlerLines = append(handlerLines, r)
		} else {
			verifierLines = append(verifierLines, r)
		}
	}
	if len(handlerLines) != 3 {
		t.Fatalf("3 rejected requests logged %d %q lines, want 3", len(handlerLines), invalidTokenMsg)
	}
	for _, r := range handlerLines {
		if r.level != slog.LevelWarn {
			t.Errorf("%q logged at %s, want WARN", r.msg, r.level)
		}
		assertCarriesRequest(t, r, path, token)
	}
	if len(verifierLines) != 1 || verifierLines[0].attrs["occurrences"] != "1" || verifierLines[0].attrs["alg"] != "RS256" {
		t.Fatalf("verifier lines = %+v, want only the first sampled RS256 rejection", verifierLines)
	}
}

func TestPlatformAuthMiddleware_LogsEveryOtherVerifyFailureWithItsCause(t *testing.T) {
	capture := captureAllLogs(t)
	verifier := trust.NewVerifier(trust.NewRegistry(), 5*time.Second, slog.New(capture))
	mw := NewAuthMiddleware(verifier, nil, resolvedKeyAuthority(), slog.New(capture))
	token := unregisteredGatewayToken(t)
	const path = "/api/v1/platform/agents"

	for range 2 {
		if code := serveRejected(t, mw, rejectedRequest(path, "Bearer "+token)); code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", code)
		}
	}

	counts := map[string]int{}
	for _, r := range capture.snapshot() {
		assertNoSecret(t, r, token)
		counts[r.msg]++
		if r.msg == invalidTokenMsg {
			assertCarriesRequest(t, r, path, token)
		}
	}
	if counts[invalidTokenMsg] != 2 || counts["JWT verification failed"] != 2 || len(counts) != 2 {
		t.Fatalf("2 unknown-issuer rejections logged %v, want one handler line and one cause line each", counts)
	}
}

func assertNoSecret(t *testing.T, r rejectionLogRecord, secret string) {
	t.Helper()
	if secret == "" {
		return
	}
	for key, value := range r.attrs {
		if strings.Contains(value, secret) {
			t.Errorf("%q logged the bearer token in %s", r.msg, key)
		}
	}
}

func TestPlatformAuthMiddleware_LogsEachRefusalOnceWithItsRequest(t *testing.T) {
	const path = "/api/v1/platform/agents"
	for name, tc := range map[string]struct {
		authenticator samauth.Authenticator
		authorization string
		credential    string
		wantStatus    int
		wantMsg       string
		wantLevel     slog.Level
	}{
		"no authorization header": {&countingAuthenticator{}, "", "", http.StatusUnauthorized, "gateway auth: authentication required", slog.LevelWarn},
		"a non-bearer credential": {&countingAuthenticator{}, "Basic dXNlcjpwYXNz", "dXNlcjpwYXNz", http.StatusUnauthorized, "gateway auth: authentication required", slog.LevelWarn},
		"no identity for a token": {&countingAuthenticator{}, "Bearer signed.session.token", "signed.session.token", http.StatusUnauthorized, invalidTokenMsg, slog.LevelWarn},
		"a chat app token": {&countingAuthenticator{id: &samauth.Identity{UserID: "alice@example.com", AuthMethod: "chat_app"}},
			"Bearer signed.session.token", "signed.session.token", http.StatusForbidden, "gateway auth: authorization failure", slog.LevelWarn},
	} {
		t.Run(name, func(t *testing.T) {
			capture := captureAllLogs(t)
			mw := NewAuthMiddleware(tc.authenticator, nil, resolvedKeyAuthority(), slog.New(capture))

			if code := serveRejected(t, mw, rejectedRequest(path, tc.authorization)); code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", code, tc.wantStatus)
			}

			records := capture.snapshot()
			if len(records) != 1 {
				t.Fatalf("refusal logged %d lines, want 1: %+v", len(records), records)
			}
			if records[0].msg != tc.wantMsg || records[0].level != tc.wantLevel {
				t.Errorf("logged %s %q, want %s %q", records[0].level, records[0].msg, tc.wantLevel, tc.wantMsg)
			}
			assertCarriesRequest(t, records[0], path, tc.credential)
		})
	}
}

func TestPlatformAuthMiddleware_ReportsAMissingAuthenticatorWithItsRequest(t *testing.T) {
	const path = "/api/v1/platform/agents"
	capture := captureAllLogs(t)
	mw := NewAuthMiddleware(nil, nil, resolvedKeyAuthority(), slog.New(capture))

	if code := serveRejected(t, mw, rejectedRequest(path, "Bearer signed.session.token")); code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", code)
	}

	const unavailableMsg = "gateway auth: service unavailable"
	var unavailable []rejectionLogRecord
	for _, r := range capture.snapshot() {
		assertNoSecret(t, r, "signed.session.token")
		if r.msg == unavailableMsg {
			unavailable = append(unavailable, r)
		}
	}
	if len(unavailable) != 1 {
		t.Fatalf("refusal logged %d %q lines, want 1: %+v", len(unavailable), unavailableMsg, capture.snapshot())
	}
	assertCarriesRequest(t, unavailable[0], path, "signed.session.token")
}
