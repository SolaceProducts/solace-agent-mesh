// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"errors"
	"net"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/maximhq/bifrost/core/schemas"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func TestProviderOrigin(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		cfg  BifrostConfig
		want string
	}{
		"openai default":                        {BifrostConfig{Provider: "openai"}, "https://api.openai.com"},
		"anthropic default":                     {BifrostConfig{Provider: "anthropic"}, "https://api.anthropic.com"},
		"gemini default":                        {BifrostConfig{Provider: "gemini"}, "https://generativelanguage.googleapis.com"},
		"cohere default":                        {BifrostConfig{Provider: "cohere"}, "https://api.cohere.ai"},
		"mistral default":                       {BifrostConfig{Provider: "mistral"}, "https://api.mistral.ai"},
		"groq default":                          {BifrostConfig{Provider: "groq"}, "https://api.groq.com"},
		"perplexity default":                    {BifrostConfig{Provider: "perplexity"}, "https://api.perplexity.ai"},
		"cerebras default":                      {BifrostConfig{Provider: "cerebras"}, "https://api.cerebras.ai"},
		"openrouter default":                    {BifrostConfig{Provider: "openrouter"}, "https://openrouter.ai"},
		"huggingface default":                   {BifrostConfig{Provider: "huggingface"}, "https://router.huggingface.co"},
		"nebius default":                        {BifrostConfig{Provider: "nebius"}, "https://api.tokenfactory.nebius.com"},
		"xai default":                           {BifrostConfig{Provider: "xai"}, "https://api.x.ai"},
		"replicate default":                     {BifrostConfig{Provider: "replicate"}, "https://api.replicate.com"},
		"ollama without base url":               {BifrostConfig{Provider: "ollama"}, ""},
		"unknown provider":                      {BifrostConfig{Provider: "mystery"}, ""},
		"base url wins, path and query dropped": {BifrostConfig{Provider: "openai", BaseURL: "http://gw.example:8080/v1/chat/completions?key=secret"}, "http://gw.example:8080"},
		"base url userinfo dropped":             {BifrostConfig{Provider: "openai", BaseURL: "https://user:pw@gw.example/v1"}, "https://gw.example"},
		"base url without host":                 {BifrostConfig{Provider: "openai", BaseURL: "/v1"}, ""},
		"bedrock default region":                {BifrostConfig{Provider: "bedrock"}, "https://bedrock-runtime.us-east-1.amazonaws.com"},
		"bedrock region":                        {BifrostConfig{Provider: "bedrock", ProviderConfig: map[string]any{"aws_region_name": "eu-west-1"}}, "https://bedrock-runtime.eu-west-1.amazonaws.com"},
		"bedrock runtime endpoint":              {BifrostConfig{Provider: "bedrock", ProviderConfig: map[string]any{"endpoints": map[string]any{"runtime": "vpce.example.com"}}}, "https://vpce.example.com"},
		"bedrock ignores base url":              {BifrostConfig{Provider: "bedrock", BaseURL: "https://other.example"}, "https://bedrock-runtime.us-east-1.amazonaws.com"},
		"bedrock region not a host label":       {BifrostConfig{Provider: "bedrock", ProviderConfig: map[string]any{"region": "x.example.invalid/"}}, "https://bedrock-runtime.us-east-1.amazonaws.com"},
		"vertex regional":                       {BifrostConfig{Provider: "vertex", ProviderConfig: map[string]any{"vertex_location": "us-central1"}}, "https://us-central1-aiplatform.googleapis.com"},
		"vertex global":                         {BifrostConfig{Provider: "vertex", ProviderConfig: map[string]any{"region": "global"}}, "https://aiplatform.googleapis.com"},
		"vertex multi-region":                   {BifrostConfig{Provider: "vertex", ProviderConfig: map[string]any{"region": "eu"}}, "https://aiplatform.eu.rep.googleapis.com"},
		"vertex without region":                 {BifrostConfig{Provider: "vertex"}, ""},
		"azure endpoint from provider config":   {BifrostConfig{Provider: "azure", ProviderConfig: map[string]any{"endpoint": "https://res.openai.azure.com"}}, "https://res.openai.azure.com"},
		"azure endpoint from base url":          {BifrostConfig{Provider: "azure", BaseURL: "https://res2.openai.azure.com/"}, "https://res2.openai.azure.com"},
		"azure without endpoint":                {BifrostConfig{Provider: "azure"}, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := ""
			if u := providerOrigin(c.cfg); u != nil {
				got = u.String()
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Fatalf("origin mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestChatTarget(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		cfg          BifrostConfig
		wantURL      string
		wantTemplate string
	}{
		"openai default knows the path":                       {BifrostConfig{Provider: "openai"}, "https://api.openai.com/v1/chat/completions", "/v1/chat/completions"},
		"anthropic default knows the path":                    {BifrostConfig{Provider: "anthropic"}, "https://api.anthropic.com/v1/messages", "/v1/messages"},
		"gemini default has no template":                      {BifrostConfig{Provider: "gemini"}, "https://generativelanguage.googleapis.com", ""},
		"custom base url without chat suffix has no template": {BifrostConfig{Provider: "anthropic", BaseURL: "https://gw.example/proxy"}, "https://gw.example", ""},
		"explicit chat endpoint is the template":              {BifrostConfig{Provider: "openai", BaseURL: "https://gw.example/v1/chat/completions?api-version=1"}, "https://gw.example/v1/chat/completions", "/v1/chat/completions"},
		"unknown provider has no target":                      {BifrostConfig{Provider: "mystery"}, "", ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := &BifrostClient{cfg: c.cfg}
			if c.cfg.Provider == "openai" {
				client.chatEndpoint, _ = ChatCompletionsEndpoint(c.cfg.BaseURL)
			}
			got := client.chatTarget("m")
			gotURL := ""
			if got.url != nil {
				gotURL = got.url.String()
			}
			if diff := cmp.Diff(c.wantURL, gotURL); diff != "" {
				t.Fatalf("url mismatch (-want +got):\n%s", diff)
			}
			if diff := cmp.Diff(c.wantTemplate, got.template); diff != "" {
				t.Fatalf("template mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestInBandResponsesErrorSpanRecordsTheRealStatus(t *testing.T) {
	exp := tracingtest.Install(t)
	fake := &fakeOpenAI{responsesJSON: `{"id": "resp_1", "object": "response", "created_at": 1, "model": "gpt-5-pro", "status": "failed", "output": [],
	  "error": {"code": "server_error", "message": "upstream overloaded"}}`}
	client := newFakeOpenAIClientWithConfig(t, fake, BifrostConfig{Model: "gpt-5-pro", MaxRetries: new(0)})

	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")
	_, err := client.ChatCompletion(ctx, &ChatRequest{Messages: []ChatMessage{{Role: "user", Content: "hi"}}})
	parent.End()

	if llmErr, ok := errors.AsType[*Error](err); !ok || !strings.Contains(llmErr.Message, "upstream overloaded") {
		t.Fatalf("err = %v, want the in-band Responses error", err)
	}
	var clients []tracetest.SpanStub
	for _, sp := range exp.GetSpans() {
		if sp.SpanKind == trace.SpanKindClient {
			clients = append(clients, sp)
		}
	}
	if len(clients) == 0 {
		t.Fatal("no CLIENT spans recorded")
	}
	slices.SortFunc(clients, func(a, b tracetest.SpanStub) int { return a.StartTime.Compare(b.StartTime) })
	last := clients[len(clients)-1]
	attrs := map[string]string{}
	for _, kv := range last.Attributes {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	if got := attrs[tracing.AttrHTTPResponseStatusCode]; got != "200" {
		t.Errorf("Responses attempt status_code = %q, want 200: the provider answered 200 with an error in the body", got)
	}
	if got := attrs[tracing.AttrErrorType]; got != "_OTHER" {
		t.Errorf("Responses attempt error.type = %q, want _OTHER", got)
	}
	if last.Status.Code != codes.Error {
		t.Errorf("Responses attempt status = %v, want Error", last.Status.Code)
	}
}

func TestEndAttemptSpan_StatusCodeOnlyWhenTheProviderAnswered(t *testing.T) {
	badRequest := 400
	tests := []struct {
		name       string
		bfErr      *schemas.BifrostError
		wantStatus string
		wantType   string
	}{
		{
			name: "request rejected before sending",
			bfErr: &schemas.BifrostError{IsBifrostError: true, StatusCode: &badRequest,
				Error: &schemas.ErrorField{Message: "budget_tokens must be at least 1024", Type: new("invalid_request_error")}},
			wantType: "_OTHER",
		},
		{
			name: "provider answered 400",
			bfErr: &schemas.BifrostError{StatusCode: &badRequest,
				Error: &schemas.ErrorField{Message: "invalid model"}},
			wantStatus: "400",
			wantType:   "400",
		},
		{
			name: "connection refused",
			bfErr: &schemas.BifrostError{
				Error: &schemas.ErrorField{Type: new(schemas.ProviderConnectionFailed), Error: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}}},
			wantType: "connection_error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ctx, parent := tracing.Tracer().Start(t.Context(), "parent")
			_, span := tracing.StartHTTPClientSpan(ctx, "POST", &url.URL{Scheme: "https", Host: "api.example.com"}, tracing.HTTPClientOptions{})

			endAttemptSpan(span, tt.bfErr)
			parent.End()

			var client *tracetest.SpanStub
			for _, sp := range exp.GetSpans() {
				if sp.SpanKind == trace.SpanKindClient {
					client = &sp
				}
			}
			if client == nil {
				t.Fatal("no CLIENT span recorded")
			}
			attrs := map[string]string{}
			for _, kv := range client.Attributes {
				attrs[string(kv.Key)] = kv.Value.String()
			}
			got := map[string]string{"status": attrs[tracing.AttrHTTPResponseStatusCode], "error.type": attrs[tracing.AttrErrorType]}
			want := map[string]string{"status": tt.wantStatus, "error.type": tt.wantType}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("client span mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
