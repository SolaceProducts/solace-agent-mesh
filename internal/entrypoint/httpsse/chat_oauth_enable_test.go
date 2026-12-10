// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/chatclient"
)

type chatCapableProvider struct {
	auth.AuthProvider
	enabled *chatclient.Records
}

func (p *chatCapableProvider) EnableChatLogin(records *chatclient.Records) { p.enabled = records }

func TestEnableChatLogin_RefusesWhatCannotServeTheLogin(t *testing.T) {
	t.Parallel()
	withApps := &entrypoint.GatewayConfig{}
	registry, err := chatclient.Parse([]any{map[string]any{"client_id": "app", "redirect_uris": []any{"https://chat.example.com/cb"}}})
	if err != nil {
		t.Fatalf("chatclient.Parse() = %v", err)
	}
	withApps.ChatClients = registry

	for name, tc := range map[string]struct {
		cfg          *entrypoint.GatewayConfig
		chatCapable  bool
		wantStartErr bool
	}{
		"no apps registered":                      {&entrypoint.GatewayConfig{}, false, false},
		"apps registered, provider cannot log in": {withApps, false, true},
		"apps registered, no gateway database":    {withApps, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			adapter, core, _ := setupTestAdapter(t)
			base, err := adapter.createAuthProvider(&entrypoint.GatewayConfig{}, core)
			if err != nil {
				t.Fatalf("createAuthProvider() = %v", err)
			}
			provider := base
			if tc.chatCapable {
				provider = &chatCapableProvider{AuthProvider: base}
			}

			got := adapter.enableChatLogin(provider, core, tc.cfg)

			if (got != nil) != tc.wantStartErr {
				t.Errorf("enableChatLogin() = %v, want an error: %v", got, tc.wantStartErr)
			}
		})
	}
}
