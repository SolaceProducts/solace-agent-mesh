// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"fmt"
	"net/http"
	"regexp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/atrest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/chatclient"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
)

const chatOAuthRecordsPurpose = "chat-oauth"

var chatExposedHeaders = []string{"Content-Disposition", "Location", "Retry-After", "Deprecation", "Link"}

type chatLoginProvider interface {
	EnableChatLogin(records *chatclient.Records)
}

func (a *HTTPSSEAdapter) enableChatLogin(provider auth.AuthProvider, core *entrypoint.GatewayCore, cfg *entrypoint.GatewayConfig) error {
	if cfg.ChatClients.Len() == 0 {
		return nil
	}
	p, ok := provider.(chatLoginProvider)
	if !ok {
		return fmt.Errorf("chat_clients needs the OIDC login provider, and this gateway uses %q", provider.ProviderType())
	}
	db := core.Store()
	if db == nil {
		return fmt.Errorf("chat_clients needs a gateway database for its authorization codes")
	}
	secret := atrest.SessionSecret(cfg.SessionSecretKey)
	if secret == "" {
		a.logger.Warn(atrest.NoSecretWarning)
	}
	box, err := atrest.New(secret, chatOAuthRecordsPurpose)
	if err != nil {
		return fmt.Errorf("chat login record key: %w", err)
	}
	p.EnableChatLogin(chatclient.NewRecords(store.NewChatOAuthRepo(db), box, core.GatewayID(), a.logger))
	return nil
}

func chatCORS(cfg *entrypoint.GatewayConfig, webUIRegex *regexp.Regexp) func(http.Handler) http.Handler {
	webUIAllows := httputil.OriginMatcher(cfg.CORSAllowedOrigins, webUIRegex)
	return httputil.CORSSplitByPrefix(chatv2.Prefix, webUIAllows,
		httputil.CORSMiddleware(cfg.CORSAllowedOrigins, webUIRegex),
		httputil.CORSMiddlewareWithoutCredentials(cfg.ChatCORSAllowedOrigins, nil, chatExposedHeaders),
	)
}
