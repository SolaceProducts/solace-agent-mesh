// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package searchtool

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

type capturedRequest struct {
	header http.Header
	method string
	host   string
	uri    string
	body   []byte
	length int64
}

type requestLog struct {
	mu   sync.Mutex
	reqs []capturedRequest
}

func (l *requestLog) add(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.reqs = append(l.reqs, capturedRequest{
		header: r.Header.Clone(), method: r.Method, host: r.Host, uri: r.RequestURI, body: body, length: r.ContentLength,
	})
}

func (l *requestLog) last(t *testing.T) capturedRequest {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.reqs) == 0 {
		t.Fatal("server saw no request")
	}
	return l.reqs[len(l.reqs)-1]
}

func searchServer(t *testing.T, log *requestLog, elastic bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		w.Header().Set("Content-Type", "application/json")
		if elastic {
			w.Header().Set("X-Elastic-Product", "Elasticsearch")
		}
		_, _ = w.Write([]byte(emptySearchResponse))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func clientSpanUnder(t *testing.T, exp *tracetest.InMemoryExporter, parent trace.SpanContext) tracetest.SpanStub {
	t.Helper()
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient && s.Parent.SpanID() == parent.SpanID() {
			return s
		}
	}
	t.Fatalf("no CLIENT span under %s in %v", parent.SpanID(), exp.GetSpans())
	return tracetest.SpanStub{}
}

func TestSearchBackends_EmitAClientSpanAndPropagateTraceparent(t *testing.T) {
	backends := map[string]func(url string) Backend{
		"elasticsearch": func(url string) Backend {
			return newElasticsearchBackend(map[string]any{"connection_string": url})
		},
		"opensearch": func(url string) Backend {
			return newOpenSearchBackend(map[string]any{"connection_string": url})
		},
	}
	for name, build := range backends {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			log := &requestLog{}
			b := build(searchServer(t, log, name == "elasticsearch").URL)
			if err := b.Connect(t.Context()); err != nil {
				t.Fatalf("Connect: %v", err)
			}

			ctx, handler := tracing.Tracer().Start(t.Context(), "handler")
			_, err := b.ExecuteQuery(ctx, QueryParams{Index: "logs", Query: `{"query":{"match_all":{}}}`})
			handler.End()
			if err != nil {
				t.Fatalf("ExecuteQuery: %v", err)
			}

			client := clientSpanUnder(t, exp, handler.SpanContext())
			if client.Name != "POST" {
				t.Errorf("client span name = %q, want POST", client.Name)
			}
			want := "00-" + client.SpanContext.TraceID().String() + "-" + client.SpanContext.SpanID().String() + "-01"
			if got := log.last(t).header.Get(tracing.PropTraceParent); got != want {
				t.Errorf("traceparent on the request = %q, want %q", got, want)
			}
		})
	}
}

func TestOpenSearchSigV4_SignatureStillVerifiesWithTraceparentAdded(t *testing.T) {
	exp := tracingtest.Install(t)
	log := &requestLog{}
	srv := searchServer(t, log, false)
	b := newOpenSearchBackend(withConfig(awsStaticCredentials, map[string]any{"connection_string": srv.URL}))
	if err := b.Connect(t.Context()); err != nil {
		t.Fatalf("Connect: %v", err)
	}

	ctx, handler := tracing.Tracer().Start(t.Context(), "handler")
	_, err := b.ExecuteQuery(ctx, QueryParams{Index: "logs", Query: `{"query":{"match_all":{}}}`})
	handler.End()
	if err != nil {
		t.Fatalf("ExecuteQuery: %v", err)
	}

	_ = clientSpanUnder(t, exp, handler.SpanContext())
	got := log.last(t)
	if got.header.Get(tracing.PropTraceParent) == "" {
		t.Fatal("request carried no traceparent; the test would prove nothing")
	}
	signed := signedHeaders(t, got.header.Get("Authorization"))
	if _, ok := signed[tracing.PropTraceParent]; ok {
		t.Fatalf("traceparent is among the signed headers %v; it was added before signing", signed)
	}
	verifySigV4(t, got, signed)
}

func signedHeaders(t *testing.T, authorization string) map[string]struct{} {
	t.Helper()
	_, rest, ok := strings.Cut(authorization, "SignedHeaders=")
	if !ok {
		t.Fatalf("request is not SigV4 signed: %q", authorization)
	}
	list, _, _ := strings.Cut(rest, ",")
	out := map[string]struct{}{}
	for _, h := range strings.Split(list, ";") {
		out[h] = struct{}{}
	}
	return out
}

func signatureOf(authorization string) string {
	_, sig, _ := strings.Cut(authorization, "Signature=")
	return sig
}

func verifySigV4(t *testing.T, got capturedRequest, signed map[string]struct{}) {
	t.Helper()
	signedAt, err := time.Parse("20060102T150405Z", got.header.Get("X-Amz-Date"))
	if err != nil {
		t.Fatalf("X-Amz-Date: %v", err)
	}
	replay, err := http.NewRequest(got.method, "http://"+got.host+got.uri, bytes.NewReader(got.body))
	if err != nil {
		t.Fatal(err)
	}
	for h := range signed {
		if h != "host" {
			replay.Header.Set(h, got.header.Get(h))
		}
	}
	sum := sha256.Sum256(got.body)
	creds := aws.Credentials{
		AccessKeyID:     awsStaticCredentials["aws_access_key_id"].(string),
		SecretAccessKey: awsStaticCredentials["aws_secret_access_key"].(string),
	}
	err = v4.NewSigner().SignHTTP(context.Background(), creds, replay, hex.EncodeToString(sum[:]), sigv4ServiceManagedDomain, "us-east-1", signedAt)
	if err != nil {
		t.Fatalf("re-sign: %v", err)
	}
	if want, have := signatureOf(replay.Header.Get("Authorization")), signatureOf(got.header.Get("Authorization")); want != have {
		t.Errorf("signature received %q does not verify against the signature recomputed over the signed headers %q", have, want)
	}
}
