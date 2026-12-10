// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return false }

type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (b failingBody) Close() error             { return nil }

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("url.Parse(%q) error = %v", raw, err)
	}
	return u
}

func startParent(t *testing.T) (context.Context, trace.Span) {
	t.Helper()
	return tracing.Tracer().Start(context.Background(), "parent")
}

func httpAttrs(s tracetest.SpanStub) map[string]string {
	out := map[string]string{}
	for k, v := range attrMap(s) {
		if !strings.HasPrefix(k, "langsmith.") {
			out[k] = v
		}
	}
	return out
}

func clientSpans(exp *tracetest.InMemoryExporter) []tracetest.SpanStub {
	var out []tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			out = append(out, s)
		}
	}
	return out
}

func onlyClientSpan(t *testing.T, exp *tracetest.InMemoryExporter) tracetest.SpanStub {
	t.Helper()
	spans := clientSpans(exp)
	if len(spans) != 1 {
		t.Fatalf("exported %d CLIENT spans, want 1: %v", len(spans), exp.GetSpans())
	}
	return spans[0]
}

func traceparentFor(sc trace.SpanContext, flags string) string {
	return fmt.Sprintf("00-%s-%s-%s", sc.TraceID(), sc.SpanID(), flags)
}

func TestStartHTTPClientSpan_RecordsSemconvAttributes(t *testing.T) {
	tests := []struct {
		name     string
		method   string
		url      string
		opts     tracing.HTTPClientOptions
		wantName string
		want     map[string]string
	}{
		{
			name: "GET with default https port", method: "GET", url: "https://api.example.com/v1/items?key=secret",
			wantName: "GET",
			want: map[string]string{
				"http.request.method": "GET", "server.address": "api.example.com", "server.port": "443",
				"url.full": "https://api.example.com/v1/items",
			},
		},
		{
			name: "POST with explicit port and template", method: "POST", url: "http://host.test:8080/pets/42",
			opts:     tracing.HTTPClientOptions{URLTemplate: "/pets/{petId}"},
			wantName: "POST /pets/{petId}",
			want: map[string]string{
				"http.request.method": "POST", "server.address": "host.test", "server.port": "8080",
				"url.full": "http://host.test:8080/pets/42", "url.template": "/pets/{petId}",
			},
		},
		{
			name: "default http port", method: "GET", url: "http://host.test/x",
			wantName: "GET",
			want: map[string]string{
				"http.request.method": "GET", "server.address": "host.test", "server.port": "80",
				"url.full": "http://host.test/x",
			},
		},
		{
			name: "lower-case known method is normalised", method: "get", url: "http://host.test/x",
			wantName: "GET",
			want: map[string]string{
				"http.request.method": "GET", "server.address": "host.test", "server.port": "80",
				"url.full": "http://host.test/x",
			},
		},
		{
			name: "non-standard method", method: "PURGE", url: "https://cdn.example.com/a",
			wantName: "HTTP",
			want: map[string]string{
				"http.request.method": "_OTHER", "http.request.method_original": "PURGE",
				"server.address": "cdn.example.com", "server.port": "443", "url.full": "https://cdn.example.com/a",
			},
		},
		{
			name: "non-standard method with template", method: "PURGE", url: "https://cdn.example.com/a",
			opts:     tracing.HTTPClientOptions{URLTemplate: "/a"},
			wantName: "HTTP /a",
			want: map[string]string{
				"http.request.method": "_OTHER", "http.request.method_original": "PURGE",
				"server.address": "cdn.example.com", "server.port": "443", "url.full": "https://cdn.example.com/a",
				"url.template": "/a",
			},
		},
		{
			name: "IPv6 host with explicit port", method: "GET", url: "https://[2001:db8::1]:8443/x",
			wantName: "GET",
			want: map[string]string{
				"http.request.method": "GET", "server.address": "2001:db8::1", "server.port": "8443",
				"url.full": "https://[2001:db8::1]:8443/x",
			},
		},
		{
			name: "IPv6 host with default port", method: "GET", url: "http://[::1]/x",
			wantName: "GET",
			want: map[string]string{
				"http.request.method": "GET", "server.address": "::1", "server.port": "80",
				"url.full": "http://[::1]/x",
			},
		},
		{
			name: "resend count of one", method: "POST", url: "https://api.example.com/v1",
			opts:     tracing.HTTPClientOptions{ResendCount: 1},
			wantName: "POST",
			want: map[string]string{
				"http.request.method": "POST", "server.address": "api.example.com", "server.port": "443",
				"url.full": "https://api.example.com/v1", "http.request.resend_count": "1",
			},
		},
		{
			name: "resend count of zero is omitted", method: "POST", url: "https://api.example.com/v1",
			opts:     tracing.HTTPClientOptions{ResendCount: 0},
			wantName: "POST",
			want: map[string]string{
				"http.request.method": "POST", "server.address": "api.example.com", "server.port": "443",
				"url.full": "https://api.example.com/v1",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, tt.method, mustParseURL(t, tt.url), tt.opts)
			span.End(200, nil)
			parent.End()

			got := onlyClientSpan(t, exp)
			if got.Name != tt.wantName {
				t.Errorf("span name = %q, want %q", got.Name, tt.wantName)
			}
			want := map[string]string{"http.response.status_code": "200"}
			for k, v := range tt.want {
				want[k] = v
			}
			if diff := cmp.Diff(want, httpAttrs(got)); diff != "" {
				t.Errorf("attributes mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestSanitizeURL(t *testing.T) {
	tests := []struct {
		name           string
		raw            string
		template       string
		recordsContent bool
		want           string
	}{
		{"capture off drops path without a template", "https://mcp.example.com/secret-key/mcp?token=abc", "", false, "https://mcp.example.com"},
		{"capture off uses the template", "https://petstore.example.com/pets/42?x=1", "/pets/{petId}", false, "https://petstore.example.com/pets/{petId}"},
		{"capture off template without leading slash", "https://petstore.example.com/pets/42", "pets/{petId}", false, "https://petstore.example.com/pets/{petId}"},
		{"capture off keeps explicit port", "https://api.example.com:8443/v1/chat", "/v1/chat", false, "https://api.example.com:8443/v1/chat"},
		{"capture off drops userinfo", "https://user:pw@api.example.com/v1", "", false, "https://api.example.com"},
		{"capture off keeps IPv6 brackets", "http://[::1]:9000/a", "", false, "http://[::1]:9000"},
		{"capture on keeps the literal path", "https://api.example.com/v1/items/42", "", true, "https://api.example.com/v1/items/42"},
		{"capture on ignores the template", "https://api.example.com/v1/items/42", "/v1/items/{id}", true, "https://api.example.com/v1/items/42"},
		{"capture on drops query and fragment", "https://api.example.com/v1?key=secret#frag", "", true, "https://api.example.com/v1"},
		{"capture on drops userinfo entirely", "https://user:pw@api.example.com/v1", "", true, "https://api.example.com/v1"},
		{"capture on keeps explicit port", "http://host.test:8080/a", "", true, "http://host.test:8080/a"},
		{"capture on drops a forced empty query", "https://api.example.com/v1?", "", true, "https://api.example.com/v1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tracing.SanitizeURL(mustParseURL(t, tt.raw), tt.template, tt.recordsContent); got != tt.want {
				t.Errorf("SanitizeURL(%q, %q, %v) = %q, want %q", tt.raw, tt.template, tt.recordsContent, got, tt.want)
			}
		})
	}

	if got := tracing.SanitizeURL(nil, "", true); got != "" {
		t.Errorf("SanitizeURL(nil) = %q, want empty", got)
	}
}

func TestSanitizeURL_AgreesWithRedactURLWhenContentIsRecorded(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"https://api.example.com/v1/items?key=abc",
		"http://host.test:8080/a/b",
		"https://[::1]:9/p",
		"https://host.test",
		"https://host.test/%2Fencoded/x?a=b",
		"https://host.test/a%20b",
	} {
		t.Run(raw, func(t *testing.T) {
			t.Parallel()
			got := tracing.SanitizeURL(mustParseURL(t, raw), "", true)
			if want := logging.RedactURL(raw); got != want {
				t.Errorf("SanitizeURL(%q) = %q, RedactURL = %q", raw, got, want)
			}
		})
	}
}

func TestStartHTTPClientSpan_WithoutParentYieldsNoSpanAndNoHeader(t *testing.T) {
	exp := tracingtest.Install(t)
	ctx := context.Background()

	gotCtx, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})

	if span != nil {
		t.Fatalf("StartHTTPClientSpan without a parent returned a span, want nil")
	}
	if gotCtx != ctx {
		t.Errorf("StartHTTPClientSpan without a parent changed the context")
	}
	if h := span.Headers(); h != nil {
		t.Errorf("nil span Headers() = %v, want nil", h)
	}
	header := http.Header{"X-Keep": {"1"}}
	span.ApplyHeaders(header)
	span.SetProtocolVersion("HTTP/1.1")
	span.End(500, errors.New("boom"))
	if diff := cmp.Diff(http.Header{"X-Keep": {"1"}}, header); diff != "" {
		t.Errorf("nil span ApplyHeaders changed the header (-want +got):\n%s", diff)
	}
	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("exported %d spans, want 0", n)
	}
}

func TestStartHTTPClientSpan_NoopPipelineSendsNoHeader(t *testing.T) {
	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), parent)

	_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})

	if h := span.Headers(); h != nil {
		t.Errorf("Headers() with the noop pipeline = %v, want nil", h)
	}
	span.End(200, nil)
}

func TestStartHTTPClientSpan_HeadersCarryOnlyTheClientSpanTraceparent(t *testing.T) {
	tracingtest.Install(t)
	ctx, parent := startParent(t)
	defer parent.End()

	ctx, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	defer span.End(200, nil)

	want := map[string]string{"traceparent": traceparentFor(trace.SpanContextFromContext(ctx), "01")}
	if diff := cmp.Diff(want, span.Headers()); diff != "" {
		t.Errorf("Headers() mismatch (-want +got):\n%s", diff)
	}
}

func TestStartHTTPClientSpan_SampledOutParentStillPropagatesWithFlagsZero(t *testing.T) {
	exp := tracingtest.Install(t, sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.NeverSample())))
	ctx, parent := startParent(t)

	ctx, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	headers := span.Headers()
	span.End(200, nil)
	parent.End()

	want := map[string]string{"traceparent": traceparentFor(trace.SpanContextFromContext(ctx), "00")}
	if diff := cmp.Diff(want, headers); diff != "" {
		t.Errorf("Headers() for a sampled-out parent mismatch (-want +got):\n%s", diff)
	}
	if !strings.HasSuffix(headers["traceparent"], "-00") {
		t.Errorf("traceparent = %q, want flags 00", headers["traceparent"])
	}
	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("exported %d spans for a sampled-out trace, want 0", n)
	}
}

type endCase struct {
	name       string
	statusCode int
	err        error
	wantStatus codes.Code
	wantType   string
}

func endCases() []endCase {
	return []endCase{
		{name: "200 is unset", statusCode: 200, wantStatus: codes.Unset},
		{name: "204 is unset", statusCode: 204, wantStatus: codes.Unset},
		{name: "301 is unset", statusCode: 301, wantStatus: codes.Unset},
		{name: "404 is an error", statusCode: 404, wantStatus: codes.Error, wantType: "404"},
		{name: "503 is an error", statusCode: 503, wantStatus: codes.Error, wantType: "503"},
		{name: "deadline", err: &url.Error{Op: "Get", URL: "https://u:pw@h.test/?token=x", Err: context.DeadlineExceeded}, wantStatus: codes.Error, wantType: "timeout"},
		{name: "network timeout", err: &net.OpError{Op: "read", Err: timeoutError{}}, wantStatus: codes.Error, wantType: "timeout"},
		{name: "canceled", err: fmt.Errorf("call: %w", context.Canceled), wantStatus: codes.Error, wantType: "canceled"},
		{name: "dns", err: &net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "secret.example.com"}}, wantStatus: codes.Error, wantType: "dns_error"},
		{name: "tls record header", err: tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}, wantStatus: codes.Error, wantType: "tls_error"},
		{name: "tls certificate verification", err: &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}, wantStatus: codes.Error, wantType: "tls_error"},
		{name: "x509 hostname", err: x509.HostnameError{Certificate: &x509.Certificate{}, Host: "secret.example.com"}, wantStatus: codes.Error, wantType: "tls_error"},
		{name: "connection refused", err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, wantStatus: codes.Error, wantType: "connection_error"},
		{name: "connection reset", err: fmt.Errorf("read: %w", syscall.ECONNRESET), wantStatus: codes.Error, wantType: "connection_error"},
		{name: "other", err: errors.New("boom secret.example.com"), wantStatus: codes.Error, wantType: "_OTHER"},
		{name: "status code wins over a body error", statusCode: 502, err: errors.New("boom"), wantStatus: codes.Error, wantType: "502"},
	}
}

func TestHTTPClientSpanEnd_MapsStatusAndErrorType(t *testing.T) {
	for _, tt := range endCases() {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
			span.End(tt.statusCode, tt.err)
			parent.End()

			got := onlyClientSpan(t, exp)
			if got.Status.Code != tt.wantStatus {
				t.Errorf("status = %v, want %v", got.Status.Code, tt.wantStatus)
			}
			attrs := attrMap(got)
			if attrs["error.type"] != tt.wantType {
				t.Errorf("error.type = %q, want %q", attrs["error.type"], tt.wantType)
			}
			if tt.statusCode > 0 && attrs["http.response.status_code"] != fmt.Sprint(tt.statusCode) {
				t.Errorf("http.response.status_code = %q, want %d", attrs["http.response.status_code"], tt.statusCode)
			}
			if tt.statusCode == 0 {
				if _, ok := attrs["http.response.status_code"]; ok {
					t.Errorf("http.response.status_code present without a response: %v", attrs)
				}
			}
			if tt.wantStatus == codes.Unset && got.Status.Description != "" {
				t.Errorf("unset status has description %q", got.Status.Description)
			}
		})
	}
}

func TestHTTPClientSpanEnd_DescriptionWithoutContentCaptureHasOnlyTheErrorType(t *testing.T) {
	for _, tt := range endCases() {
		if tt.wantStatus != codes.Error {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(false, 0)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
			span.End(tt.statusCode, tt.err)
			parent.End()

			got := onlyClientSpan(t, exp)
			if got.Status.Description != tt.wantType {
				t.Errorf("description = %q, want %q", got.Status.Description, tt.wantType)
			}
			for _, leak := range []string{"secret.example.com", "boom", "token=x", "pw", "https://"} {
				if strings.Contains(got.Status.Description, leak) {
					t.Errorf("description %q leaks %q", got.Status.Description, leak)
				}
			}
		})
	}
}

func TestHTTPClientSpanEnd_DescriptionWithContentCaptureIsTheUnwrappedErrorWithoutTheURL(t *testing.T) {
	exp := tracingtest.Install(t)
	ctx, parent := startParent(t)
	err := &url.Error{Op: "Get", URL: "https://u:pw@h.test/?token=x", Err: errors.New("connection exploded")}

	_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	span.End(0, err)
	parent.End()

	got := onlyClientSpan(t, exp)
	if got.Status.Description != "connection exploded" {
		t.Errorf("description = %q, want %q", got.Status.Description, "connection exploded")
	}
}

func TestHTTPClientSpanEnd_DescriptionWithContentCaptureDropsQueriesFromMessageText(t *testing.T) {
	exp := tracingtest.Install(t)
	ctx, parent := startParent(t)
	err := errors.New("upstream https://u:pw@h.test/v1?key=secret-in-message failed")

	_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	span.End(0, err)
	parent.End()

	got := onlyClientSpan(t, exp).Status.Description
	for _, leak := range []string{"secret-in-message", "u:pw"} {
		if strings.Contains(got, leak) {
			t.Errorf("description %q leaks %q", got, leak)
		}
	}
	if !strings.Contains(got, "failed") {
		t.Errorf("description %q lost the error message", got)
	}
}

type timeoutOnlyError struct{}

func (timeoutOnlyError) Error() string { return "client: timeout" }

func (timeoutOnlyError) Timeout() bool { return true }

func TestHTTPClientSpanEndWithoutResponse_ClassifiesAndRecordsNoStatusCode(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		wantType string
	}{
		{"deadline", fmt.Errorf("ctx: %w", context.DeadlineExceeded), "timeout"},
		{"timeout error that is not a net.Error", fmt.Errorf("do: %w", timeoutOnlyError{}), "timeout"},
		{"canceled", context.Canceled, "canceled"},
		{"dns", &net.DNSError{Err: "no such host", Name: "api.example.com"}, "dns_error"},
		{"refused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, "connection_error"},
		{"unclassified falls back to connection", errors.New("server closed connection before the first byte"), "connection_error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "POST", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
			span.EndWithoutResponse(tt.err)
			span.End(502, nil)
			parent.End()

			got := onlyClientSpan(t, exp)
			attrs := attrMap(got)
			if attrs["error.type"] != tt.wantType {
				t.Errorf("error.type = %q, want %q", attrs["error.type"], tt.wantType)
			}
			if code, present := attrs["http.response.status_code"]; present {
				t.Errorf("http.response.status_code = %q, want none for a request without a response", code)
			}
			if got.Status.Code != codes.Error {
				t.Errorf("status = %v, want Error", got.Status.Code)
			}
		})
	}
}

func TestHTTPClientSpanEndWithoutResponse_NilSpanAndNilErrorAreNoOps(t *testing.T) {
	var span *tracing.HTTPClientSpan
	span.EndWithoutResponse(errors.New("boom"))

	exp := tracingtest.Install(t)
	ctx, parent := startParent(t)
	_, real := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	real.EndWithoutResponse(nil)
	real.End(200, nil)
	parent.End()

	if got := onlyClientSpan(t, exp); got.Status.Code != codes.Unset {
		t.Errorf("status = %v, want Unset: a nil error must not end the span", got.Status.Code)
	}
}

func TestHTTPClientSpanEnd_SecondCallIsIgnored(t *testing.T) {
	exp := tracingtest.Install(t)
	ctx, parent := startParent(t)

	_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	span.End(200, nil)
	span.End(500, errors.New("late"))
	parent.End()

	got := onlyClientSpan(t, exp)
	if got.Status.Code != codes.Unset || attrMap(got)["http.response.status_code"] != "200" {
		t.Errorf("second End changed the span: status=%v attrs=%v", got.Status, attrMap(got))
	}
}

func TestHTTPClientSpan_HideDestination(t *testing.T) {
	tests := []struct {
		name        string
		capture     bool
		hide        bool
		wantAddress bool
		wantURL     string
	}{
		{"capture off and hidden omits the destination", false, true, false, ""},
		{"capture on and hidden records the destination", true, true, true, "https://api.example.com/v1/chat"},
		{"capture off and not hidden records the origin", false, false, true, "https://api.example.com"},
		{"capture on and not hidden records the path", true, false, true, "https://api.example.com/v1/chat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(tt.capture, 0)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "POST", mustParseURL(t, "https://api.example.com/v1/chat?k=v"), tracing.HTTPClientOptions{HideDestination: tt.hide})
			span.End(200, nil)
			parent.End()

			attrs := attrMap(onlyClientSpan(t, exp))
			_, hasAddress := attrs["server.address"]
			_, hasPort := attrs["server.port"]
			if hasAddress != tt.wantAddress || hasPort != tt.wantAddress {
				t.Errorf("server.address present = %v, server.port present = %v, want both %v: %v", hasAddress, hasPort, tt.wantAddress, attrs)
			}
			gotURL, hasURL := attrs["url.full"]
			if hasURL != (tt.wantURL != "") || gotURL != tt.wantURL {
				t.Errorf("url.full = %q (present %v), want %q", gotURL, hasURL, tt.wantURL)
			}
		})
	}
}

func TestHTTPClientSpan_SetProtocolVersion(t *testing.T) {
	tests := []struct {
		proto string
		want  string
	}{
		{"HTTP/1.1", "1.1"},
		{"HTTP/2.0", "2"},
		{"HTTP/1.0", "1.0"},
		{"", ""},
		{"SPDY/3", ""},
	}
	for _, tt := range tests {
		t.Run(tt.proto, func(t *testing.T) {
			exp := tracingtest.Install(t)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
			span.SetProtocolVersion(tt.proto)
			span.End(200, nil)
			parent.End()

			if got := attrMap(onlyClientSpan(t, exp))["network.protocol.version"]; got != tt.want {
				t.Errorf("network.protocol.version for %q = %q, want %q", tt.proto, got, tt.want)
			}
		})
	}
}

func TestHTTPClientSpan_ApplyHeadersOverwritesTraceparentAndRemovesTracestate(t *testing.T) {
	tracingtest.Install(t)
	ctx, parent := startParent(t)
	defer parent.End()

	ctx, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), tracing.HTTPClientOptions{})
	defer span.End(200, nil)
	header := http.Header{}
	header.Set("Traceparent", "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01")
	header.Set("Tracestate", "vendor=value")
	header.Set("X-Keep", "1")

	span.ApplyHeaders(header)

	want := http.Header{
		"Traceparent": {traceparentFor(trace.SpanContextFromContext(ctx), "01")},
		"X-Keep":      {"1"},
	}
	if diff := cmp.Diff(want, header); diff != "" {
		t.Errorf("ApplyHeaders mismatch (-want +got):\n%s", diff)
	}
}

func TestHTTPClientSpan_PropagationOffRecordsSpanWithoutHeader(t *testing.T) {
	tests := []struct {
		name  string
		setup func(t *testing.T) tracing.HTTPClientOptions
	}{
		{"SuppressPropagation", func(t *testing.T) tracing.HTTPClientOptions {
			return tracing.HTTPClientOptions{SuppressPropagation: true}
		}},
		{"process switch off", func(t *testing.T) tracing.HTTPClientOptions {
			tracing.SetTraceContextPropagation(false)
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
			return tracing.HTTPClientOptions{}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			opts := tt.setup(t)
			ctx, parent := startParent(t)

			_, span := tracing.StartHTTPClientSpan(ctx, "GET", mustParseURL(t, "https://api.example.com/x"), opts)
			headers := span.Headers()
			header := http.Header{"Tracestate": {"keep=me"}}
			span.ApplyHeaders(header)
			span.End(200, nil)
			parent.End()

			if headers != nil {
				t.Errorf("Headers() = %v, want nil", headers)
			}
			if diff := cmp.Diff(http.Header{"Tracestate": {"keep=me"}}, header); diff != "" {
				t.Errorf("ApplyHeaders changed the header (-want +got):\n%s", diff)
			}
			onlyClientSpan(t, exp)
		})
	}
}

func TestSetTraceContextPropagation_DefaultsToOn(t *testing.T) {
	if !tracing.PropagatesTraceContext() {
		t.Fatal("PropagatesTraceContext() = false by default, want true")
	}
	tracing.SetTraceContextPropagation(false)
	t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
	if tracing.PropagatesTraceContext() {
		t.Error("PropagatesTraceContext() = true after SetTraceContextPropagation(false)")
	}
}

type seenRequest struct {
	traceparent string
	tracestate  string
}

func newEchoServer(t *testing.T, body string) (*httptest.Server, chan seenRequest) {
	t.Helper()
	seen := make(chan seenRequest, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- seenRequest{traceparent: r.Header.Get("Traceparent"), tracestate: r.Header.Get("Tracestate")}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, seen
}

func doGet(ctx context.Context, t *testing.T, client *http.Client, target string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("client.Do() error = %v", err)
	}
	return resp
}

func TestTransport_ServerSeesTraceparentOfTheExportedClientSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	srv, seen := newEchoServer(t, "hello")
	client := &http.Client{Transport: tracing.Transport(nil, tracing.TransportOptions{})}
	ctx, parent := startParent(t)

	resp := doGet(ctx, t, client, srv.URL+"/v1/items?key=secret")
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	_ = resp.Body.Close()
	parent.End()

	got := onlyClientSpan(t, exp)
	if got.Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("client span parent = %s, want %s", got.Parent.SpanID(), parent.SpanContext().SpanID())
	}
	want := fmt.Sprintf("00-%s-%s-01", got.SpanContext.TraceID(), got.SpanContext.SpanID())
	if header := <-seen; header.traceparent != want {
		t.Errorf("server saw traceparent %q, want %q", header.traceparent, want)
	}
	attrs := httpAttrs(got)
	wantAttrs := map[string]string{
		"http.request.method": "GET", "server.address": "127.0.0.1", "server.port": mustParseURL(t, srv.URL).Port(),
		"url.full": srv.URL + "/v1/items", "http.response.status_code": "200", "network.protocol.version": "1.1",
	}
	if diff := cmp.Diff(wantAttrs, attrs); diff != "" {
		t.Errorf("attributes mismatch (-want +got):\n%s", diff)
	}
}

func TestTransport_EndsSpanOnEOFOnceAndCloseAfterwardsDoesNotEndAgain(t *testing.T) {
	exp := tracingtest.Install(t)
	srv, _ := newEchoServer(t, "hello")
	client := &http.Client{Transport: tracing.Transport(nil, tracing.TransportOptions{})}
	ctx, parent := startParent(t)
	defer parent.End()

	resp := doGet(ctx, t, client, srv.URL)
	if n := len(clientSpans(exp)); n != 0 {
		t.Fatalf("%d CLIENT spans ended before the body was read, want 0", n)
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatalf("ReadAll() error = %v", err)
	}
	if n := len(clientSpans(exp)); n != 1 {
		t.Fatalf("%d CLIENT spans ended at EOF, want 1", n)
	}
	_ = resp.Body.Close()
	if n := len(clientSpans(exp)); n != 1 {
		t.Errorf("%d CLIENT spans after Close, want 1", n)
	}
}

func TestTransport_EndsSpanOnCloseWithoutEOF(t *testing.T) {
	exp := tracingtest.Install(t)
	srv, _ := newEchoServer(t, "hello")
	client := &http.Client{Transport: tracing.Transport(nil, tracing.TransportOptions{})}
	ctx, parent := startParent(t)
	defer parent.End()

	resp := doGet(ctx, t, client, srv.URL)
	if _, err := resp.Body.Read(make([]byte, 1)); err != nil {
		t.Fatalf("Read() error = %v", err)
	}
	if n := len(clientSpans(exp)); n != 0 {
		t.Fatalf("%d CLIENT spans ended before Close, want 0", n)
	}
	_ = resp.Body.Close()

	if got := onlyClientSpan(t, exp); attrMap(got)["http.response.status_code"] != "200" {
		t.Errorf("attributes = %v, want status 200", attrMap(got))
	}
}

func TestTransport_EndsSpanImmediatelyWithoutResponseBody(t *testing.T) {
	bodies := map[string]io.ReadCloser{"nil body": nil, "no body": http.NoBody}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			base := roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: 204, Proto: "HTTP/2.0", Body: body}, nil
			})
			ctx, parent := startParent(t)
			defer parent.End()
			req, err := http.NewRequestWithContext(ctx, http.MethodDelete, "https://api.example.com/x", nil)
			if err != nil {
				t.Fatalf("NewRequestWithContext() error = %v", err)
			}

			if _, err := tracing.Transport(base, tracing.TransportOptions{}).RoundTrip(req); err != nil {
				t.Fatalf("RoundTrip() error = %v", err)
			}

			attrs := attrMap(onlyClientSpan(t, exp))
			if attrs["http.response.status_code"] != "204" || attrs["network.protocol.version"] != "2" {
				t.Errorf("attributes = %v, want status 204 and protocol 2", attrs)
			}
		})
	}
}

func TestTransport_EndsSpanWithErrorOnTransportFailure(t *testing.T) {
	exp := tracingtest.Install(t)
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}
	})
	ctx, parent := startParent(t)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/x", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}

	_, rtErr := tracing.Transport(base, tracing.TransportOptions{}).RoundTrip(req)
	parent.End()

	if rtErr == nil {
		t.Fatal("RoundTrip() error = nil, want the base error")
	}
	got := onlyClientSpan(t, exp)
	if got.Status.Code != codes.Error || attrMap(got)["error.type"] != "connection_error" {
		t.Errorf("status = %v, attrs = %v, want Error and connection_error", got.Status, attrMap(got))
	}
}

func TestTransport_EndsSpanWithErrorWhenBodyReadFails(t *testing.T) {
	exp := tracingtest.Install(t)
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Proto: "HTTP/1.1", Body: failingBody{err: io.ErrUnexpectedEOF}}, nil
	})
	ctx, parent := startParent(t)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/x", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}
	resp, err := tracing.Transport(base, tracing.TransportOptions{}).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}

	_, readErr := resp.Body.Read(make([]byte, 4))
	_ = resp.Body.Close()
	parent.End()

	if !errors.Is(readErr, io.ErrUnexpectedEOF) {
		t.Fatalf("Read() error = %v, want the body error passed through", readErr)
	}
	got := onlyClientSpan(t, exp)
	if got.Status.Code != codes.Error || attrMap(got)["error.type"] != "_OTHER" {
		t.Errorf("status = %v, attrs = %v, want Error and _OTHER", got.Status, attrMap(got))
	}
}

func TestTransport_ConcurrentReadToEOFAndCloseEndTheSpanOnce(t *testing.T) {
	exp := tracingtest.Install(t)
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Proto: "HTTP/1.1", Body: io.NopCloser(strings.NewReader("hello"))}, nil
	})
	rt := tracing.Transport(base, tracing.TransportOptions{})
	ctx, parent := startParent(t)
	const rounds = 200

	for range rounds {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/x", nil)
		if err != nil {
			t.Fatalf("NewRequestWithContext() error = %v", err)
		}
		resp, err := rt.RoundTrip(req)
		if err != nil {
			t.Fatalf("RoundTrip() error = %v", err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = io.ReadAll(resp.Body)
		}()
		go func() {
			defer wg.Done()
			_ = resp.Body.Close()
		}()
		wg.Wait()
	}
	parent.End()

	if n := len(clientSpans(exp)); n != rounds {
		t.Errorf("%d CLIENT spans exported, want %d", n, rounds)
	}
}

func TestTransport_OverwritesTraceparentRemovesTracestateAndLeavesCallerRequestUntouched(t *testing.T) {
	exp := tracingtest.Install(t)
	var seen http.Header
	base := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		seen = req.Header.Clone()
		return &http.Response{StatusCode: 200, Proto: "HTTP/1.1", Body: http.NoBody}, nil
	})
	ctx, parent := startParent(t)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/x", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}
	stale := "00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"
	req.Header.Set("Traceparent", stale)
	req.Header.Set("Tracestate", "vendor=value")

	if _, err := tracing.Transport(base, tracing.TransportOptions{}).RoundTrip(req); err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	parent.End()

	client := onlyClientSpan(t, exp)
	want := fmt.Sprintf("00-%s-%s-01", client.SpanContext.TraceID(), client.SpanContext.SpanID())
	if got := seen.Get("Traceparent"); got != want {
		t.Errorf("base saw traceparent %q, want %q", got, want)
	}
	if got := seen.Get("Tracestate"); got != "" {
		t.Errorf("base saw tracestate %q, want none", got)
	}
	callerWant := http.Header{"Traceparent": {stale}, "Tracestate": {"vendor=value"}}
	if diff := cmp.Diff(callerWant, req.Header); diff != "" {
		t.Errorf("caller request header was mutated (-want +got):\n%s", diff)
	}
}

func TestTransport_WithoutParentPassesTheRequestThrough(t *testing.T) {
	exp := tracingtest.Install(t)
	srv, seen := newEchoServer(t, "hello")
	client := &http.Client{Transport: tracing.Transport(nil, tracing.TransportOptions{})}

	resp := doGet(context.Background(), t, client, srv.URL)
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if header := <-seen; header.traceparent != "" {
		t.Errorf("server saw traceparent %q without a parent span, want none", header.traceparent)
	}
	if n := len(exp.GetSpans()); n != 0 {
		t.Errorf("exported %d spans without a parent span, want 0", n)
	}
}

func TestTransport_PropagationOffRecordsSpanAndSendsNoHeader(t *testing.T) {
	tests := []struct {
		name  string
		opts  tracing.TransportOptions
		setup func(t *testing.T)
	}{
		{"SuppressPropagation", tracing.TransportOptions{SuppressPropagation: true}, func(*testing.T) {}},
		{"process switch off", tracing.TransportOptions{}, func(t *testing.T) {
			tracing.SetTraceContextPropagation(false)
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tt.setup(t)
			srv, seen := newEchoServer(t, "hello")
			client := &http.Client{Transport: tracing.Transport(nil, tt.opts)}
			ctx, parent := startParent(t)

			resp := doGet(ctx, t, client, srv.URL)
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			parent.End()

			if header := <-seen; header.traceparent != "" {
				t.Errorf("server saw traceparent %q, want none", header.traceparent)
			}
			onlyClientSpan(t, exp)
		})
	}
}

func TestTransport_HideDestinationOmitsDestinationOnlyWithoutContentCapture(t *testing.T) {
	for _, capture := range []bool{false, true} {
		t.Run(fmt.Sprintf("capture %v", capture), func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(capture, 0)
			srv, _ := newEchoServer(t, "hello")
			client := &http.Client{Transport: tracing.Transport(nil, tracing.TransportOptions{HideDestination: true})}
			ctx, parent := startParent(t)

			resp := doGet(ctx, t, client, srv.URL+"/secret/path")
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			parent.End()

			attrs := attrMap(onlyClientSpan(t, exp))
			for _, key := range []string{"server.address", "server.port", "url.full"} {
				if _, ok := attrs[key]; ok == !capture {
					t.Errorf("%s present = %v with capture %v, want %v: %v", key, ok, capture, capture, attrs)
				}
			}
		})
	}
}

type closeHookBody struct {
	io.Reader
	onClose func()
}

func (b closeHookBody) Close() error {
	b.onClose()
	return nil
}

func TestTransport_CloseEndsTheSpanBeforeClosingTheBodySoALateReadErrorCannotWin(t *testing.T) {
	exp := tracingtest.Install(t)
	endedBeforeUnderlyingClose := -1
	body := closeHookBody{Reader: failingBody{err: context.Canceled}, onClose: func() {
		endedBeforeUnderlyingClose = len(clientSpans(exp))
	}}
	base := roundTripFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Proto: "HTTP/1.1", Body: body}, nil
	})
	ctx, parent := startParent(t)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/x", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext() error = %v", err)
	}
	resp, err := tracing.Transport(base, tracing.TransportOptions{}).RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}

	_ = resp.Body.Close()
	_, _ = resp.Body.Read(make([]byte, 4))
	parent.End()

	if endedBeforeUnderlyingClose != 1 {
		t.Fatalf("%d CLIENT spans ended when the underlying body closed, want 1", endedBeforeUnderlyingClose)
	}
	got := onlyClientSpan(t, exp)
	if got.Status.Code == codes.Error {
		t.Errorf("status = %v, attrs = %v, want no error: the caller closed the body first", got.Status, attrMap(got))
	}
}
