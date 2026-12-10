// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package openapi

import (
	"context"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

func TestBeginConnectFlow_StartsTheSignInEvenWhereARunOnlyReportsIt(t *testing.T) {
	t.Setenv("OAUTH_TOOL_REDIRECT_URI", "http://localhost:8000/api/v1/auth/tool/callback")
	cfg, err := ParseToolsetConfig(map[string]any{
		"specification_url": "http://example.com/spec.json",
		"auth": map[string]any{
			"type":              "oauth2",
			"authorization_url": "https://idp.example.com/authorize",
			"token_url":         "https://idp.example.com/token",
			"client_id":         "cid",
			"client_secret":     "csecret",
		},
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	h, err := NewAuthHandlerForOpenAPI(cfg.Auth, nil)
	if err != nil {
		t.Fatalf("build handler: %v", err)
	}
	toolCtx := makeToolCtx(newMemCredSvc())
	toolCtx.UserID = rbac.LiveAgentPrincipal("0193a1c2-7d4e-7f00-8a00-0000000000cc")

	run, err := h.BuildAuthSignal(context.Background(), toolCtx)
	if err != nil {
		t.Fatalf("BuildAuthSignal: %v", err)
	}
	if run.AuthURI != "" {
		t.Errorf("a run as a Live Agent's principal got sign-in link %q, want only the report", run.AuthURI)
	}
	connect, err := h.BeginConnectFlow(context.Background(), toolCtx)
	if err != nil {
		t.Fatalf("BeginConnectFlow: %v", err)
	}
	if connect.AuthURI == "" || connect.UserID != toolCtx.UserID {
		t.Errorf("connect signal = %+v, want a sign-in link for %s", connect, toolCtx.UserID)
	}
}

func TestBeginConnectFlow_RefusedWithoutAUserRedirectFlow(t *testing.T) {
	t.Parallel()
	h := &openAPIAuthHandler{authType: "api_key"}
	if _, err := h.BeginConnectFlow(context.Background(), makeToolCtx(newMemCredSvc())); err == nil {
		t.Error("BeginConnectFlow on a handler with no user-redirect flow succeeded, want an error")
	}
}
