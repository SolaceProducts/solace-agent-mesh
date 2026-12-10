// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package openapi

import (
	"log/slog"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestOpenAPIAuthHandlerReportsTheScopesItSignsInWith(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		authType     AuthType
		scopes       []string
		wantScopes   []string
		wantDeclared bool
	}{
		{name: "an authorization-code entry declares its scopes", authType: AuthTypeOAuth2AuthorizationCode, scopes: []string{"reports.read"}, wantScopes: []string{"reports.read"}, wantDeclared: true},
		{name: "a client-credentials entry declares no user scopes", authType: AuthTypeOAuth2ClientCredentials, scopes: []string{"reports.read"}, wantScopes: nil, wantDeclared: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h, err := NewAuthHandlerForOpenAPI(&AuthConfig{
				Type:             tt.authType,
				AuthorizationURL: "https://idp.example.com/authorize",
				TokenURL:         "https://idp.example.com/token",
				ClientID:         "cid",
				Scopes:           tt.scopes,
			}, slog.Default())
			if err != nil {
				t.Fatalf("NewAuthHandlerForOpenAPI(%s): %v", tt.authType, err)
			}

			scopes, declared := h.ConfiguredScopes()

			if diff := cmp.Diff(tt.wantScopes, scopes); diff != "" {
				t.Errorf("ConfiguredScopes() scopes (-want +got):\n%s", diff)
			}
			if declared != tt.wantDeclared {
				t.Errorf("ConfiguredScopes() declared = %v, want %v", declared, tt.wantDeclared)
			}
		})
	}
}

func TestOpenAPIEntriesOnTheDefaultKeyKeepTheWiderOneInEitherOrder(t *testing.T) {
	t.Parallel()
	build := func(scopes ...string) tool.AuthResponseHandler {
		h, err := NewAuthHandlerForOpenAPI(&AuthConfig{
			Type:             AuthTypeOAuth2AuthorizationCode,
			AuthorizationURL: "https://idp.example.com/authorize",
			TokenURL:         "https://idp.example.com/token",
			ClientID:         "cid",
			Scopes:           scopes,
		}, slog.Default())
		if err != nil {
			t.Fatalf("NewAuthHandlerForOpenAPI(%v): %v", scopes, err)
		}
		return h
	}
	narrow := build("reports.read")
	wide := build("reports.read", "reports.export")

	if narrow.CredentialKey() != wide.CredentialKey() {
		t.Fatalf("default keys differ: %q and %q", narrow.CredentialKey(), wide.CredentialKey())
	}
	if chosen, incomparable := tool.ChooseAuthHandlerForSharedKey(wide, narrow); chosen != wide || incomparable {
		t.Errorf("narrow registered after wide: chose %v (incomparable %v), want the wider entry", chosen, incomparable)
	}
	if chosen, incomparable := tool.ChooseAuthHandlerForSharedKey(narrow, wide); chosen != wide || incomparable {
		t.Errorf("wide registered after narrow: chose %v (incomparable %v), want the wider entry", chosen, incomparable)
	}
}
