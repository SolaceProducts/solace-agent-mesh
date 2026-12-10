// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package llm

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func TestOverrideCacheKey_DifferentTraceContextPropagation(t *testing.T) {
	t.Parallel()
	base := &BifrostConfig{Model: "gpt-4o"}
	off := &BifrostConfig{Model: "gpt-4o", PropagateTraceContext: new(false)}
	on := &BifrostConfig{Model: "gpt-4o", PropagateTraceContext: new(true)}
	if cacheKey(t, base) == cacheKey(t, off) {
		t.Error("overrideCacheKey must differ between an unset and a disabled propagate_trace_context")
	}
	if cacheKey(t, on) == cacheKey(t, off) {
		t.Error("overrideCacheKey must differ between an enabled and a disabled propagate_trace_context")
	}
}

func TestOverrideRequest_PerModelPropagateTraceContextOffSendsNoTraceparent(t *testing.T) {
	tracingtest.Install(t)
	t.Setenv("OPENAI_API_KEY", "test-key-123")
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("traceparent"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"1","object":"chat.completion","model":"m",
			"choices":[{"index":0,"message":{"role":"assistant","content":"ok"},
			"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	t.Cleanup(srv.Close)
	client, err := NewBifrostClient(t.Context(), BifrostConfig{Provider: "openai", Model: "m", BaseURL: srv.URL, MaxRetries: new(0)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Shutdown)
	ctx, parent := tracing.Tracer().Start(t.Context(), "parent")
	defer parent.End()
	messages := []ChatMessage{{Role: "user", Content: "hi"}}

	if _, err := client.ChatCompletion(ctx, &ChatRequest{Messages: messages}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	first := seen[len(seen)-1]
	mu.Unlock()
	if first == "" {
		t.Fatal("the parent client sent no traceparent under a traced parent span")
	}

	override := &BifrostConfig{PropagateTraceContext: new(false)}
	if _, err := client.ChatCompletion(ctx, &ChatRequest{Messages: messages, ModelOverride: override}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if diff := cmp.Diff([]string{first, ""}, seen); diff != "" {
		t.Fatalf("traceparent headers seen (-want +got):\n%s", diff)
	}
}
