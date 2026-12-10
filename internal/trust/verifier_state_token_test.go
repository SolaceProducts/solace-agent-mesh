// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package trust

import (
	"context"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifierRejectsStateToken(t *testing.T) {
	t.Parallel()
	signer, verifier := setupVerifierTest(t)

	state, err := NewStateSigner(signer).Mint(StateClaims{
		TargetLinkURI: "https://gw.example.com/gw/test-gw/oauth/finish",
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    "test-gw",
			Subject:   "alice",
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(5 * time.Minute)),
			ID:        "jti-1",
		},
	})
	if err != nil {
		t.Fatalf("Mint state: %v", err)
	}

	if _, err := verifier.VerifyWithoutTaskBinding(context.Background(), state); err == nil {
		t.Fatal("VerifyWithoutTaskBinding accepted an OAuth state token")
	}
}
