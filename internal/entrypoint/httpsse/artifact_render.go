// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"log/slog"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/embed"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
)

const embedResolveMaxDepth = 12

func renderedOnServe(cfg *entrypoint.GatewayConfig, mimeType string, size int64) bool {
	return cfg.EnableEmbedResolution && embed.IsTextBasedMIME(mimeType) && !artifact.IsSAMConfigMIME(mimeType) &&
		size > 0 && size <= int64(cfg.GatewayArtifactContentLimitBytes)
}

func renderArtifactEmbeds(ctx context.Context, content []byte, loc artifact.Locator, artSvc *artifact.ScopedService, cfg *entrypoint.GatewayConfig, logger *slog.Logger) []byte {
	rctx := &embed.ResolveContext{
		Artifacts: artSvc,
		UserID:    loc.UserID,
		SessionID: loc.SessionID,
		Config: embed.ResolveConfig{
			MaxDepth:             embedResolveMaxDepth,
			MaxArtifactSizeBytes: cfg.GatewayArtifactContentLimitBytes,
			MaxTotalSizeBytes:    embed.DefaultMaxTotalSizeBytes,
		},
		Logger: logger,
	}
	resolved, _, err := embed.ResolveEmbedsInString(ctx, string(content), embed.ModeA2AMessageToUser, rctx)
	if err != nil {
		logger.Warn("embed resolution failed for artifact; serving unresolved source", "filename", loc.Filename, "error", err)
		return content
	}
	return []byte(resolved)
}
