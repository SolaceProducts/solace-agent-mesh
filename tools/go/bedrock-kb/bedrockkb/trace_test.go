// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package bedrockkb

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime"
	bartypes "github.com/aws/aws-sdk-go-v2/service/bedrockagentruntime/types"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

func TestRetrieve_EmitsAClientSpanWithoutPropagatingTraceparent(t *testing.T) {
	t.Setenv(envAWSAccessKeyID, "")
	t.Setenv(envAWSSecretAccessKey, "")
	exp := tracingtest.Install(t)

	var mu sync.Mutex
	var seen http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = r.Header.Clone()
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"retrievalResults":[]}`))
	}))
	defer srv.Close()

	cfg, err := loadAWSConfig(t.Context(), awsAuth{region: "us-east-1", accessKeyID: "AKIAIOSFODNN7EXAMPLE", secretAccessKey: "secret"})
	if err != nil {
		t.Fatalf("loadAWSConfig: %v", err)
	}
	client := bedrockagentruntime.NewFromConfig(cfg, func(o *bedrockagentruntime.Options) { o.BaseEndpoint = &srv.URL })

	ctx, handler := tracing.Tracer().Start(t.Context(), "handler")
	kb := "KB123"
	_, err = client.Retrieve(ctx, &bedrockagentruntime.RetrieveInput{
		KnowledgeBaseId: &kb,
		RetrievalQuery:  &bartypes.KnowledgeBaseQuery{Text: new(string)},
	})
	handler.End()
	if err != nil {
		t.Fatalf("Retrieve: %v", err)
	}

	var found bool
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient && s.Parent.SpanID() == handler.SpanContext().SpanID() {
			found = true
			if s.Name != "POST" {
				t.Errorf("client span name = %q, want POST", s.Name)
			}
		}
	}
	if !found {
		t.Fatalf("no CLIENT span under the handler span in %v", exp.GetSpans())
	}
	mu.Lock()
	defer mu.Unlock()
	if got := seen.Get(tracing.PropTraceParent); got != "" {
		t.Errorf("traceparent on the Bedrock request = %q, want none", got)
	}
}
