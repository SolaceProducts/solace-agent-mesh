// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/maximhq/bifrost/core/schemas"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	PropagateTraceContextKey = "propagate_trace_context"

	defaultBedrockRegion = "us-east-1"
	vertexGlobalRegion   = "global"
	openAIChatPath       = "/v1/chat/completions"
	anthropicChatPath    = "/v1/messages"
	unknownFailureText   = "provider call failed"
)

var providerDefaultHosts = map[string]string{
	"openai":      "api.openai.com",
	"anthropic":   "api.anthropic.com",
	"gemini":      "generativelanguage.googleapis.com",
	"cohere":      "api.cohere.ai",
	"mistral":     "api.mistral.ai",
	"groq":        "api.groq.com",
	"perplexity":  "api.perplexity.ai",
	"cerebras":    "api.cerebras.ai",
	"openrouter":  "openrouter.ai",
	"huggingface": "router.huggingface.co",
	"nebius":      "api.tokenfactory.nebius.com",
	"xai":         "api.x.ai",
	"replicate":   "api.replicate.com",
}

var providerChatPaths = map[string]string{
	"openai":    openAIChatPath,
	"anthropic": anthropicChatPath,
}

var hostLabelPattern = regexp.MustCompile(`^[a-z0-9-]+$`)

type httpTarget struct {
	url      *url.URL
	template string
}

func (c BifrostConfig) suppressTraceContext() bool {
	return c.PropagateTraceContext != nil && !*c.PropagateTraceContext
}

func (c *BifrostClient) baseTarget() httpTarget {
	return httpTarget{url: providerOrigin(c.cfg)}
}

func (c *BifrostClient) chatTarget(model string) httpTarget {
	target := c.baseTarget()
	if target.url == nil {
		return target
	}
	if path, ok := c.chatURLPath(model); ok {
		return target.withPath(chatPathOf(path))
	}
	if c.cfg.BaseURL == "" {
		return target.withPath(providerChatPaths[c.cfg.Provider])
	}
	return target
}

func chatPathOf(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	return u.Path
}

func (t httpTarget) withPath(path string) httpTarget {
	if path == "" {
		return t
	}
	u := *t.url
	u.Path = path
	return httpTarget{url: &u, template: path}
}

func providerOrigin(cfg BifrostConfig) *url.URL {
	switch schemas.ModelProvider(cfg.Provider) {
	case schemas.Bedrock:
		return hostOrigin(bedrockRuntimeHost(cfg.ProviderConfig))
	case schemas.Vertex:
		return hostOrigin(vertexHost(cfg.ProviderConfig))
	case schemas.Azure:
		return parseOrigin(AzureEndpoint(cfg))
	}
	if cfg.BaseURL != "" {
		return parseOrigin(cfg.BaseURL)
	}
	return hostOrigin(providerDefaultHosts[cfg.Provider])
}

func parseOrigin(raw string) *url.URL {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	return &url.URL{Scheme: u.Scheme, Host: u.Host}
}

func hostOrigin(host string) *url.URL {
	if host == "" {
		return nil
	}
	return &url.URL{Scheme: "https", Host: host}
}

func providerRegion(providerConfig map[string]any, keys ...string) string {
	normalized := normalizeForJSON(providerConfig)
	for _, key := range keys {
		if region, ok := normalized[key].(string); ok && hostLabelPattern.MatchString(region) {
			return region
		}
	}
	return ""
}

func bedrockRuntimeHost(providerConfig map[string]any) string {
	if endpoints, ok := normalizeForJSON(providerConfig)["endpoints"].(map[string]any); ok {
		if runtime, ok := endpoints["runtime"].(string); ok {
			if origin := parseOrigin(withHTTPSScheme(runtime)); origin != nil {
				return origin.Host
			}
		}
	}
	region := providerRegion(providerConfig, "region", "aws_region_name")
	if region == "" {
		region = defaultBedrockRegion
	}
	return "bedrock-runtime." + region + ".amazonaws.com"
}

func withHTTPSScheme(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if strings.Contains(endpoint, "://") {
		return endpoint
	}
	return "https://" + endpoint
}

func vertexHost(providerConfig map[string]any) string {
	region := providerRegion(providerConfig, "region", "vertex_location")
	switch region {
	case "":
		return ""
	case vertexGlobalRegion:
		return "aiplatform.googleapis.com"
	case "us", "eu":
		return "aiplatform." + region + ".rep.googleapis.com"
	}
	return region + "-aiplatform.googleapis.com"
}

type attemptAuth struct {
	traceHeaders map[string]string
	azureToken   string
	span         *tracing.HTTPClientSpan
}

type attemptFunc[T any] func(ctx context.Context, auth attemptAuth) (T, *schemas.BifrostError)

func runAttempt[T any](ctx context.Context, c *BifrostClient, target httpTarget, n int, attempt attemptFunc[T]) (T, *schemas.BifrostError) {
	token, authErr := c.azureAccessToken(ctx)
	if authErr != nil {
		var zero T
		return zero, authErr
	}
	spanCtx, span := c.startAttemptSpan(ctx, target, n)
	result, bfErr := attempt(spanCtx, attemptAuth{traceHeaders: span.Headers(), azureToken: token, span: span})
	endAttemptSpan(span, bfErr)
	return result, bfErr
}

func (c *BifrostClient) startAttemptSpan(ctx context.Context, target httpTarget, attempt int) (context.Context, *tracing.HTTPClientSpan) {
	return tracing.StartHTTPClientSpan(ctx, http.MethodPost, target.url, tracing.HTTPClientOptions{
		URLTemplate:         target.template,
		ResendCount:         attempt - 1,
		SuppressPropagation: c.cfg.suppressTraceContext(),
	})
}

func endAttemptSpan(span *tracing.HTTPClientSpan, bfErr *schemas.BifrostError) {
	if bfErr == nil {
		span.End(http.StatusOK, nil)
		return
	}
	if isTransportFailure(bfErr) {
		span.EndWithoutResponse(bfErr.Error.Error)
		return
	}
	if bfErr.IsBifrostError {
		span.End(0, failureCause(bfErr))
		return
	}
	status := 0
	if bfErr.StatusCode != nil {
		status = *bfErr.StatusCode
	}
	span.End(status, failureCause(bfErr))
}

func isTransportFailure(bfErr *schemas.BifrostError) bool {
	if bfErr.Error == nil || bfErr.Error.Error == nil || bfErr.Error.Type == nil {
		return false
	}
	switch *bfErr.Error.Type {
	case schemas.RequestTimedOut, schemas.RequestCancelled, schemas.ProviderConnectionFailed:
		return true
	}
	return false
}

func failureCause(bfErr *schemas.BifrostError) error {
	if bfErr.Error == nil {
		return errors.New(unknownFailureText)
	}
	if bfErr.Error.Error != nil {
		return bfErr.Error.Error
	}
	if bfErr.Error.Message != "" {
		return errors.New(bfErr.Error.Message)
	}
	return errors.New(unknownFailureText)
}

func withTraceHeaders(bfCtx *schemas.BifrostContext, traceHeaders map[string]string) *schemas.BifrostContext {
	if len(traceHeaders) == 0 {
		return bfCtx
	}
	extra := make(map[string][]string, len(traceHeaders))
	for name, value := range traceHeaders {
		extra[name] = []string{value}
	}
	bfCtx.SetValue(schemas.BifrostContextKeyExtraHeaders, extra)
	return bfCtx
}
