// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package trust

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

type verifyLogRecord struct {
	level slog.Level
	msg   string
	attrs map[string]string
}

type verifyLogCapture struct {
	mu      sync.Mutex
	records []verifyLogRecord
}

func (c *verifyLogCapture) Enabled(context.Context, slog.Level) bool { return true }
func (c *verifyLogCapture) WithAttrs([]slog.Attr) slog.Handler       { return c }
func (c *verifyLogCapture) WithGroup(string) slog.Handler            { return c }
func (c *verifyLogCapture) Handle(_ context.Context, r slog.Record) error {
	attrs := map[string]string{}
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, verifyLogRecord{level: r.Level, msg: r.Message, attrs: attrs})
	return nil
}

func (c *verifyLogCapture) snapshot() []verifyLogRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]verifyLogRecord(nil), c.records...)
}

func foreignClaims() jwt.MapClaims {
	return jwt.MapClaims{
		"iss": "https://login.example.com/tenant/v2.0",
		"sub": "monitor-app",
		"exp": time.Now().Add(time.Hour).Unix(),
	}
}

func signForeignToken(t *testing.T, method jwt.SigningMethod, key any) string {
	t.Helper()
	token, err := jwt.NewWithClaims(method, foreignClaims()).SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func rsaKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func unknownAlgorithmToken() string {
	encode := base64.RawURLEncoding.EncodeToString
	return encode([]byte(`{"alg":"FOO","typ":"JWT"}`)) + "." + encode([]byte(`{"sub":"monitor-app"}`)) + "." + encode([]byte("sig"))
}

func unknownIssuerSAMToken(t *testing.T) string {
	t.Helper()
	km, err := NewKeyManager("unregistered-gw")
	if err != nil {
		t.Fatal(err)
	}
	token, err := NewSigner(km, "unregistered-gw", time.Hour, 24*time.Hour).Sign(SignClaims{Subject: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

type verifyCase struct {
	token     string
	rsaSigned bool
}

func verifyCases(t *testing.T) map[string]verifyCase {
	t.Helper()
	es384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]verifyCase{
		"RS256 identity-provider token":      {signForeignToken(t, jwt.SigningMethodRS256, rsaKey(t)), true},
		"PS256 token":                        {signForeignToken(t, jwt.SigningMethodPS256, rsaKey(t)), true},
		"HS256 token":                        {signForeignToken(t, jwt.SigningMethodHS256, []byte("shared-secret")), false},
		"alg none token":                     {signForeignToken(t, jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType), false},
		"ES384 token":                        {signForeignToken(t, jwt.SigningMethodES384, es384), false},
		"unknown algorithm token":            {unknownAlgorithmToken(), false},
		"ES256 token from an unknown issuer": {unknownIssuerSAMToken(t), false},
	}
}

func TestVerifierClassifiesOnlyRSASignedTokensAsRSA(t *testing.T) {
	t.Parallel()
	verifier := NewVerifier(NewRegistry(), 5*time.Second, slog.Default())
	for name, tc := range verifyCases(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := verifier.parseAndVerify(tc.token)
			if err == nil {
				t.Fatal("token verified, want rejection")
			}
			var rsaSigned *rsaSignedTokenError
			if got := errors.As(err, &rsaSigned); got != tc.rsaSigned {
				t.Fatalf("classified as RSA-signed = %v, want %v (error: %v)", got, tc.rsaSigned, err)
			}
		})
	}
}

func TestVerifierLogsEveryNonRSARejection(t *testing.T) {
	t.Parallel()
	for name, tc := range verifyCases(t) {
		if tc.rsaSigned {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			capture := &verifyLogCapture{}
			verifier := NewVerifier(NewRegistry(), 5*time.Second, slog.New(capture))
			const calls = 5
			for range calls {
				if _, err := verifier.Authenticate(context.Background(), tc.token, ""); err == nil {
					t.Fatal("token authenticated, want rejection")
				}
			}
			records := capture.snapshot()
			if len(records) != calls {
				t.Fatalf("%d rejections logged %d lines, want one each", calls, len(records))
			}
			for _, r := range records {
				if r.level != slog.LevelWarn || r.msg != "JWT verification failed" {
					t.Errorf("logged %s %q, want WARN %q", r.level, r.msg, "JWT verification failed")
				}
			}
		})
	}
}

func TestVerifierSamplesRSASignedTokenRejections(t *testing.T) {
	t.Parallel()
	capture := &verifyLogCapture{}
	verifier := NewVerifier(NewRegistry(), 5*time.Second, slog.New(capture))
	token := signForeignToken(t, jwt.SigningMethodRS256, rsaKey(t))

	for range 250 {
		if _, err := verifier.Authenticate(context.Background(), token, ""); err == nil {
			t.Fatal("RS256 token authenticated, want rejection")
		}
	}

	records := capture.snapshot()
	var occurrences []string
	for _, r := range records {
		if r.level != slog.LevelWarn || r.msg != rsaSignedTokenLogMessage || r.attrs["alg"] != "RS256" {
			t.Errorf("logged %s %q alg=%q, want WARN %q alg=RS256", r.level, r.msg, r.attrs["alg"], rsaSignedTokenLogMessage)
		}
		occurrences = append(occurrences, r.attrs["occurrences"])
	}
	if fmt.Sprint(occurrences) != "[1 100 200]" {
		t.Fatalf("sampled occurrences = %v, want [1 100 200]", occurrences)
	}
}

func TestVerifierSampledCategoriesCountSeparately(t *testing.T) {
	t.Parallel()
	capture := &verifyLogCapture{}
	verifier := &Verifier{logger: slog.New(capture)}
	keyErr := fmt.Errorf("key abc %w", errKeyNotInJWKS)
	rsaErr := &rsaSignedTokenError{alg: "PS256"}

	for range 100 {
		verifier.logVerifyFailure(keyErr)
		verifier.logVerifyFailure(rsaErr)
	}

	var got []string
	for _, r := range capture.snapshot() {
		got = append(got, r.msg+"#"+r.attrs["occurrences"])
	}
	want := []string{
		keyNotInJWKSLogMessage + "#1",
		rsaSignedTokenLogMessage + "#1",
		keyNotInJWKSLogMessage + "#100",
		rsaSignedTokenLogMessage + "#100",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("interleaved rejections logged %q, want %q", got, want)
	}
}

func TestRequireES256AcceptsOnlyES256(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method  jwt.SigningMethod
		wantErr string
	}{
		{jwt.SigningMethodES256, ""},
		{jwt.SigningMethodES384, "unsupported algorithm: ES384"},
		{jwt.SigningMethodES512, "unsupported algorithm: ES512"},
		{jwt.SigningMethodHS256, "unexpected signing method: HS256"},
		{jwt.SigningMethodEdDSA, "unexpected signing method: EdDSA"},
		{jwt.SigningMethodNone, "unexpected signing method: none"},
		{jwt.SigningMethodRS256, "RSA-signed token (RS256) is not a SAM token"},
		{jwt.SigningMethodPS512, "RSA-signed token (PS512) is not a SAM token"},
	} {
		t.Run(tc.method.Alg(), func(t *testing.T) {
			t.Parallel()
			err := requireES256(jwt.New(tc.method))
			gotErr := ""
			if err != nil {
				gotErr = err.Error()
			}
			if gotErr != tc.wantErr {
				t.Fatalf("requireES256(%s) = %q, want %q", tc.method.Alg(), gotErr, tc.wantErr)
			}
		})
	}
}
