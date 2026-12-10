// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package oidcauth

import (
	"log/slog"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/SolaceProducts/solace-agent-mesh/internal/trust"
)

func newNoneAuthzValidator(t *testing.T, signer *trust.Signer) *TokenValidator {
	t.Helper()
	authz, err := NewAuthorizationService(AuthorizationServiceConfig{Type: "none"}, "gw-test", slog.Default())
	if err != nil {
		t.Fatalf("NewAuthorizationService: %v", err)
	}
	return NewTokenValidator(signer, authz, nil, "gw-1", slog.Default())
}

func TestTokenValidator_RejectsStateToken(t *testing.T) {
	signer := setupTestSigner(t)
	state, err := trust.NewStateSigner(signer).Mint(trust.StateClaims{
		TargetLinkURI:      "https://gw.example.com/gw/mcp-a/oauth/finish",
		GwPKCEVerifierHash: "abc123",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "test-gateway",
			Subject:   "alice",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
			ID:        "jti-1",
		},
	})
	if err != nil {
		t.Fatalf("Mint state: %v", err)
	}

	if id, err := newNoneAuthzValidator(t, signer).Validate(t.Context(), state); err == nil {
		t.Fatalf("Validate(state token) accepted it as a login token: user %q scopes %v", id.UserID(), id.Scopes())
	}
	if _, _, err := SAMTokenSession(state, signer); err == nil {
		t.Fatal("SAMTokenSession(state token) accepted it as a session token")
	}
}

func TestTokenValidator_RejectsTokenWithoutSubject(t *testing.T) {
	signer := setupTestSigner(t)
	now := time.Now()
	token, err := signer.SignTyped("", jwt.MapClaims{
		"iss": "test-gateway",
		"iat": now.Unix(),
		"exp": now.Add(time.Hour).Unix(),
	})
	if err != nil {
		t.Fatalf("sign: %v", err)
	}

	if id, err := newNoneAuthzValidator(t, signer).Validate(t.Context(), token); err == nil {
		t.Fatalf("Validate(token without sub) accepted it: user %q scopes %v", id.UserID(), id.Scopes())
	}
}
