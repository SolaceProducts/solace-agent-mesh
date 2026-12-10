// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
	collectortracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"go.uber.org/goleak"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/exporters"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func startTraceProviderFor(t *testing.T, cfgs ...exporters.ExporterConfig) *exporters.TraceProvider {
	t.Helper()
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	tp, err := exporters.NewTraceProvider(t.Context(), cfgs, nil, nil)
	if err != nil {
		t.Fatalf("NewTraceProvider: %v", err)
	}
	if err := tp.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = tp.Stop(context.Background()) })
	return tp
}

func TestTraceFanOut_EveryExporterReceivesTheSpanWithMetadata(t *testing.T) {
	a, b := newOTLPHTTPTraceRecorder(), newOTLPHTTPTraceRecorder()
	defer a.Close()
	defer b.Close()
	tp := startTraceProviderFor(t, langSmithHTTPTraceConfig(a), langSmithHTTPTraceConfig(b))

	ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{ThreadID: "thread-7", AgentName: "agent-x"})
	_, span := tracing.Tracer().Start(ctx, "gateway.request")
	span.SetAttributes(attribute.String("custom", "v"))
	span.End()
	stopWithTimeout(t, tp)

	for name, rec := range map[string]*otlpHTTPTraceRecorder{"first": a, "second": b} {
		_, reqs, _ := rec.snapshot()
		spans := spansOf(reqs)
		if len(spans) != 1 || spans[0].GetName() != "gateway.request" {
			t.Fatalf("%s receiver spans = %v, want [gateway.request]", name, spanNames(reqs))
		}
		want := map[string]string{
			"langsmith.metadata.thread_id":  "thread-7",
			"langsmith.metadata.agent_name": "agent-x",
			"custom":                        "v",
		}
		got := map[string]string{}
		keyCounts := map[string]int{}
		for _, kv := range spans[0].GetAttributes() {
			got[kv.GetKey()] = kv.GetValue().GetStringValue()
			keyCounts[kv.GetKey()]++
		}
		for k, v := range want {
			if got[k] != v || keyCounts[k] != 1 {
				t.Errorf("%s receiver attribute %s = %q (x%d), want %q exactly once", name, k, got[k], keyCounts[k], v)
			}
		}
	}
}

func TestTraceFanOut_DuplicateDestinationsExportOnce(t *testing.T) {
	tests := []struct {
		name        string
		endpointSfx string
		headers     map[string]string
		wantSpans   int
	}{
		{"identical entry", "", map[string]string{"x-key": "k"}, 1},
		{"trailing slash is the same destination", "/", map[string]string{"x-key": "k"}, 1},
		{"explicit traces path is the same destination", "/v1/traces", map[string]string{"x-key": "k"}, 1},
		{"different headers are a different destination", "", map[string]string{"x-key": "other"}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := newOTLPHTTPTraceRecorder()
			defer rec.Close()
			first := httpTraceConfig(rec)
			first.Headers = map[string]string{"x-key": "k"}
			second := httpTraceConfig(rec)
			second.Endpoint += tt.endpointSfx
			second.Headers = tt.headers
			tp := startTraceProviderFor(t, first, second)

			_, span := tracing.Tracer().Start(t.Context(), "once")
			span.End()
			stopWithTimeout(t, tp)

			_, reqs, _ := rec.snapshot()
			if got := len(spansOf(reqs)); got != tt.wantSpans {
				t.Errorf("spans received = %d, want %d", got, tt.wantSpans)
			}
		})
	}
}

func TestTraceFanOut_DuplicateGRPCDestinationsExportOnce(t *testing.T) {
	tests := []struct {
		name         string
		secondScheme string
		secondHeader string
		wantSpans    int
	}{
		{"scheme prefix is the same destination", "http://", "k", 1},
		{"identical bare host:port is the same destination", "", "k", 1},
		{"different headers are a different destination", "", "other", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, addr := startGRPCTraceReceiver(t)
			entry := func(endpoint, header string) exporters.ExporterConfig {
				return exporters.ExporterConfig{
					Type: "otlp", Endpoint: endpoint, Protocol: "grpc", Traces: true, Timeout: 5, SampleRatio: 1,
					Insecure: true, Headers: map[string]string{"x-key": header},
				}
			}
			tp := startTraceProviderFor(t, entry(addr, "k"), entry(tt.secondScheme+addr, tt.secondHeader))

			_, span := tracing.Tracer().Start(t.Context(), "once")
			span.End()
			stopWithTimeout(t, tp)

			srv.mu.Lock()
			defer srv.mu.Unlock()
			if got := len(spansOf(srv.reqs)); got != tt.wantSpans {
				t.Errorf("spans received over gRPC = %d, want %d", got, tt.wantSpans)
			}
		})
	}
}

func TestNewTraceProvider_TLSSettingsThatChangeTheConnectionSeparateDestinations(t *testing.T) {
	_, caFile := writeLoopbackTLS(t)
	tests := []struct {
		name          string
		protocol      string
		first, second func(*exporters.ExporterConfig)
		wantDuplicate bool
	}{
		{"grpc insecure differs", "grpc", func(c *exporters.ExporterConfig) { c.Insecure = true }, func(*exporters.ExporterConfig) {}, false},
		{"grpc certificate_file differs", "grpc", func(*exporters.ExporterConfig) {}, func(c *exporters.ExporterConfig) { c.CertificateFile = caFile }, false},
		{"grpc https with and without insecure", "grpc", func(c *exporters.ExporterConfig) { c.Endpoint, c.Insecure = "https://collector.test:4317", true }, func(c *exporters.ExporterConfig) { c.Endpoint = "https://collector.test:4317" }, true},
		{"grpc https and http with insecure", "grpc", func(c *exporters.ExporterConfig) { c.Endpoint, c.Insecure = "https://collector.test:4317", true }, func(c *exporters.ExporterConfig) { c.Endpoint, c.Insecure = "http://collector.test:4317", true }, false},
		{"http insecure differs", "http", func(c *exporters.ExporterConfig) { c.Insecure = true }, func(*exporters.ExporterConfig) {}, true},
		{"http https certificate_file differs", "http", func(*exporters.ExporterConfig) {}, func(c *exporters.ExporterConfig) { c.CertificateFile = caFile }, false},
		{"http plaintext certificate_file differs", "http", func(c *exporters.ExporterConfig) { c.Endpoint = "http://collector.test" }, func(c *exporters.ExporterConfig) { c.Endpoint, c.CertificateFile = "http://collector.test", caFile }, true},
		{"http plaintext certificate_file differs, certificate first", "http", func(c *exporters.ExporterConfig) { c.Endpoint, c.CertificateFile = "http://collector.test", caFile }, func(c *exporters.ExporterConfig) { c.Endpoint = "http://collector.test" }, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entry := func(tweak func(*exporters.ExporterConfig)) exporters.ExporterConfig {
				c := exporters.ExporterConfig{
					Type: "otlp", Endpoint: "collector.test:4317", Protocol: tt.protocol, Traces: true, Timeout: 5, SampleRatio: 1,
				}
				if tt.protocol == "http" {
					c.Endpoint = "https://collector.test"
				}
				tweak(&c)
				return c
			}
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{entry(tt.first), entry(tt.second)}, nil, logger)
			if err != nil {
				t.Fatalf("NewTraceProvider error = %v, want nil", err)
			}
			_ = tp.Stop(context.Background())
			if got := strings.Contains(logs.String(), "skipping duplicate trace exporter"); got != tt.wantDuplicate {
				t.Errorf("second entry skipped as duplicate = %v, want %v; logs: %s", got, tt.wantDuplicate, logs.String())
			}
		})
	}
}

func TestNewTraceProvider_TraceSettingsMustMatch(t *testing.T) {
	t.Parallel()
	const saltA, saltB = "salt-aaaaaaaaaaaaaaaa", "salt-bbbbbbbbbbbbbbbb"
	first := exporters.ExporterConfig{
		Type: "otlp", Endpoint: "http://a.test:4318", Protocol: "http", Traces: true, Timeout: 5,
		CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5,
		PropagateTraceContext: true,
	}
	tests := []struct {
		key    string
		second exporters.ExporterConfig
	}{
		{"capture_content", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: false, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
		}},
		{"content_max_bytes", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 2048, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
		}},
		{"user_id_mode", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "omit", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
		}},
		{"user_id_salt", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltB, SampleRatio: 0.5, PropagateTraceContext: true,
		}},
		{"sample_ratio", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.25, PropagateTraceContext: true,
		}},
		{"propagate_trace_context", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5,
			PropagateTraceContext: false,
		}},
		{"langsmith_attributes", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
			LangSmithAttrs: exporters.LangSmithAttributesOff,
		}},
		{"inbound_trace_context", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
			InboundTraceContext: "link",
		}},
		{"broker_trace_context", exporters.ExporterConfig{
			Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, Timeout: 5,
			CaptureContent: true, ContentMaxBytes: 1024, UserIDMode: "hashed", UserIDSalt: saltA, SampleRatio: 0.5, PropagateTraceContext: true,
			BrokerTraceContext: true,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.key, func(t *testing.T) {
			t.Parallel()
			tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{first, tt.second}, nil, nil)
			if err == nil {
				_ = tp.Stop(context.Background())
				t.Fatalf("NewTraceProvider with differing %s succeeded, want an error", tt.key)
			}
			msg := err.Error()
			for _, want := range []string{"the same " + tt.key, "http://a.test:4318/v1/traces", "http://b.test:4318/v1/traces"} {
				if !strings.Contains(msg, want) {
					t.Errorf("error %q does not contain %q", msg, want)
				}
			}
			for _, secret := range []string{saltA, saltB} {
				if strings.Contains(msg, secret) {
					t.Errorf("error %q leaks the salt", msg)
				}
			}
		})
	}
}

func TestNewTraceProvider_SaltsAreComparedOnlyInHashedMode(t *testing.T) {
	t.Parallel()
	const saltA, saltB = "salt-aaaaaaaaaaaaaaaa", "salt-bbbbbbbbbbbbbbbb"
	tests := []struct {
		mode    string
		wantErr bool
	}{
		{"raw", false},
		{"omit", false},
		{"hashed", true},
	}
	for _, tt := range tests {
		t.Run(tt.mode, func(t *testing.T) {
			t.Parallel()
			entry := func(endpoint, salt string) exporters.ExporterConfig {
				return exporters.ExporterConfig{
					Type: "otlp", Endpoint: endpoint, Protocol: "http", Traces: true, Timeout: 5,
					ContentMaxBytes: 1024, UserIDMode: tt.mode, UserIDSalt: exporters.RedactedString(salt), SampleRatio: 1,
				}
			}
			tp, err := exporters.NewTraceProvider(t.Context(),
				[]exporters.ExporterConfig{entry("http://a.test:4318", saltA), entry("http://b.test:4318", saltB)}, nil, nil)
			if tp != nil {
				_ = tp.Stop(context.Background())
			}
			if !tt.wantErr {
				if err != nil {
					t.Fatalf("NewTraceProvider with %s mode and differing salts error = %v, want nil", tt.mode, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "the same user_id_salt") {
				t.Fatalf("NewTraceProvider with %s mode and differing salts error = %v, want one naming the same user_id_salt", tt.mode, err)
			}
		})
	}
}

func TestNewTraceProvider_InvalidEntryErrorComesBeforeMismatch(t *testing.T) {
	t.Parallel()
	bad := exporters.ExporterConfig{Endpoint: "http://a.test:4318", Traces: true, TraceConfigError: context.Canceled}
	other := exporters.ExporterConfig{
		Type: "otlp", Endpoint: "http://b.test:4318", Protocol: "http", Traces: true, SampleRatio: 0.5,
	}
	_, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{other, bad}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "invalid trace exporter config for http://a.test:4318") {
		t.Errorf("NewTraceProvider error = %v, want the invalid-entry error for http://a.test:4318", err)
	}
}

func TestNewTraceProvider_FailedExporterBuildShutsDownTheExportersAlreadyBuilt(t *testing.T) {
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	good := httpTraceConfig(rec)
	broken := exporters.ExporterConfig{
		Type: "otlp", Endpoint: "localhost:4317", Protocol: "grpc", Traces: true, Timeout: 5, SampleRatio: 1,
		CertificateFile: "/no/such/cert.pem",
	}
	before := goleak.IgnoreCurrent()

	tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{good, broken}, nil, nil)
	if err == nil {
		_ = tp.Stop(context.Background())
		t.Fatal("NewTraceProvider with an unreadable certificate_file succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "/no/such/cert.pem") {
		t.Errorf("error %q does not name the certificate file", err)
	}
	goleak.VerifyNone(t, before)
}

func TestNewTraceProvider_EndpointCredentialsStayOutOfErrorsAndLogs(t *testing.T) {
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	for _, tc := range []struct{ name, protocol, endpoint string }{
		{"http", "http", "https://user:pw-7f3a9c@host.test/otel?token=tok-2e8b41"},
		{"grpc with scheme", "grpc", "https://user:pw-7f3a9c@host.test:4317?token=tok-2e8b41"},
		{"grpc without scheme", "grpc", "user:pw-7f3a9c@host.test:4317"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertTraceEndpointCredentialsRedacted(t, tc.protocol, tc.endpoint)
		})
	}
}

func assertTraceEndpointCredentialsRedacted(t *testing.T, protocol, endpoint string) {
	t.Helper()
	entry := func(ratio float64) exporters.ExporterConfig {
		return exporters.ExporterConfig{
			Type: "otlp", Endpoint: endpoint, Protocol: protocol, Traces: true, Timeout: 5, SampleRatio: ratio,
			Headers: map[string]string{"x-key": "k"},
		}
	}
	other := exporters.ExporterConfig{
		Type: "otlp", Endpoint: "https://host.test/other", Protocol: "http", Traces: true, Timeout: 5, SampleRatio: 0.25,
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{entry(0.5), entry(0.5), other}, nil, logger)
	if err == nil {
		_ = tp.Stop(context.Background())
		t.Fatal("NewTraceProvider with differing sample_ratio succeeded, want an error")
	}
	if got := err.Error() + logs.String(); strings.Contains(got, "pw-7f3a9c") || strings.Contains(got, "tok-2e8b41") {
		t.Errorf("mismatch error and logs leak endpoint credentials: %q", got)
	}

	logs.Reset()
	tp, err = exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{entry(0.5), entry(0.5)}, nil, logger)
	if err != nil {
		t.Fatalf("NewTraceProvider error = %v, want nil", err)
	}
	if err := tp.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init error = %v, want nil", err)
	}
	_ = tp.Stop(context.Background())
	if got := logs.String(); !strings.Contains(got, "xxxxx@host.test") || strings.Contains(got, "pw-7f3a9c") || strings.Contains(got, "tok-2e8b41") {
		t.Errorf("dedupe and Init logs = %q, want the endpoint with userinfo and query redacted", got)
	}
}

type traceServer struct {
	collectortracepb.UnimplementedTraceServiceServer
	mu          sync.Mutex
	reqs        []*collectortracepb.ExportTraceServiceRequest
	headers     []metadata.MD
	compression []string
}

func (s *traceServer) Export(ctx context.Context, req *collectortracepb.ExportTraceServiceRequest) (*collectortracepb.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	s.mu.Lock()
	s.reqs = append(s.reqs, req)
	s.headers = append(s.headers, md)
	s.mu.Unlock()
	return &collectortracepb.ExportTraceServiceResponse{}, nil
}

func (s *traceServer) HandleRPC(_ context.Context, rs stats.RPCStats) {
	if h, ok := rs.(*stats.InHeader); ok {
		s.mu.Lock()
		s.compression = append(s.compression, h.Compression)
		s.mu.Unlock()
	}
}

func (s *traceServer) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context { return ctx }

func (s *traceServer) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }

func (s *traceServer) HandleConn(context.Context, stats.ConnStats) {}

func startGRPCTraceReceiver(t *testing.T, opts ...grpc.ServerOption) (*traceServer, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := &traceServer{}
	gs := grpc.NewServer(append(opts, grpc.StatsHandler(srv))...)
	collectortracepb.RegisterTraceServiceServer(gs, srv)
	go func() { _ = gs.Serve(lis) }()
	t.Cleanup(gs.Stop)
	return srv, lis.Addr().String()
}

func writeLoopbackTLS(t *testing.T) (credentials.TransportCredentials, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA certificate: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA certificate: %v", err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf certificate: %v", err)
	}
	pair := tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: leafKey}

	caPath := filepath.Join(t.TempDir(), "ca.pem")
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	if err := os.WriteFile(caPath, caPEM, 0o600); err != nil {
		t.Fatalf("write CA PEM: %v", err)
	}
	return credentials.NewServerTLSFromCert(&pair), caPath
}

func TestOTLPTraces_GRPCEndToEnd(t *testing.T) {
	tests := []struct {
		name            string
		endpointScheme  string
		compression     string
		tls             bool
		wantCompression string
	}{
		{"plaintext with a bare host:port", "", "", false, ""},
		{"endpoint with an http scheme", "http://", "", false, ""},
		{"gzip compression", "", "gzip", false, "gzip"},
		{"TLS with a certificate_file", "", "", true, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var serverOpts []grpc.ServerOption
			cfg := exporters.ExporterConfig{
				Type: "otlp", Protocol: "grpc", Traces: true, Timeout: 5, SampleRatio: 1,
				Compression: tt.compression, Headers: map[string]string{"x-api-key": "grpc-key"},
				LangSmithAttrs: exporters.LangSmithAttributesOn,
			}
			if tt.tls {
				creds, caPath := writeLoopbackTLS(t)
				serverOpts = append(serverOpts, grpc.Creds(creds))
				cfg.CertificateFile = caPath
			} else {
				cfg.Insecure = true
			}
			srv, addr := startGRPCTraceReceiver(t, serverOpts...)
			cfg.Endpoint = tt.endpointScheme + addr
			tp := startTraceProviderFor(t, cfg)

			ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{ThreadID: "thread-g"})
			_, span := tracing.Tracer().Start(ctx, "grpc.span")
			span.End()
			stopWithTimeout(t, tp)

			srv.mu.Lock()
			defer srv.mu.Unlock()
			spans := spansOf(srv.reqs)
			if len(spans) != 1 || spans[0].GetName() != "grpc.span" {
				t.Fatalf("spans received over gRPC = %d, want exactly grpc.span", len(spans))
			}
			if got, _ := stringAttr(spans[0].GetAttributes(), "langsmith.metadata.thread_id"); got != "thread-g" {
				t.Errorf("thread_id attribute = %q, want thread-g", got)
			}
			if got := srv.headers[0].Get("x-api-key"); len(got) != 1 || got[0] != "grpc-key" {
				t.Errorf("x-api-key metadata = %v, want [grpc-key]", got)
			}
			if len(srv.compression) != 1 || srv.compression[0] != tt.wantCompression {
				t.Errorf("compression announced by the client = %q, want [%q]", srv.compression, tt.wantCompression)
			}
		})
	}
}

func TestNewTraceProvider_GRPCUnreadableCertificateFailsStartup(t *testing.T) {
	t.Parallel()
	_, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{{
		Type: "otlp", Endpoint: "localhost:4317", Protocol: "grpc", Traces: true, Timeout: 5, SampleRatio: 1,
		CertificateFile: "/no/such/cert.pem",
	}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "/no/such/cert.pem") {
		t.Errorf("NewTraceProvider error = %v, want one naming /no/such/cert.pem", err)
	}
}

func TestNewTraceProvider_SampleRatioHalfKeepsOnlyTheTraceIDJustInsideTheThreshold(t *testing.T) {
	const (
		acceptedAtHalf = "018f0000-0000-7000-9fff-ffffffffffff"
		rejectedAtHalf = "018f0000-0000-7000-a000-000000000000"
	)
	rec := newOTLPHTTPTraceRecorder()
	defer rec.Close()
	cfg := httpTraceConfig(rec)
	cfg.SampleRatio = 0.5
	tp := startTraceProviderFor(t, cfg)

	for name, id := range map[string]string{"accepted": acceptedAtHalf, "rejected": rejectedAtHalf} {
		ctx := tracing.WithSAMTraceID(t.Context(), id)
		_, span := tracing.Tracer().Start(ctx, name)
		span.End()
	}
	stopWithTimeout(t, tp)

	_, reqs, _ := rec.snapshot()
	if got := spanNames(reqs); !slices.Equal(got, []string{"accepted"}) {
		t.Errorf("spans exported at sample_ratio 0.5 = %v, want [accepted]", got)
	}
}

func TestNewTraceProvider_HonoursTheParentSamplingDecision(t *testing.T) {
	tests := []struct {
		name        string
		ratio       float64
		traceparent string
		wantSpans   int
	}{
		{"unsampled remote parent drops the span even at ratio 1", 1, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00", 0},
		{"sampled remote parent keeps the span even at ratio 0", 0, "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01", 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := newOTLPHTTPTraceRecorder()
			defer rec.Close()
			cfg := httpTraceConfig(rec)
			cfg.SampleRatio = tt.ratio
			tp := startTraceProviderFor(t, cfg)

			parent := tracing.ExtractTraceParent(t.Context(), tt.traceparent, "")
			_, span := tracing.Tracer().Start(parent, "child")
			span.End()
			stopWithTimeout(t, tp)

			_, reqs, _ := rec.snapshot()
			if got := len(spansOf(reqs)); got != tt.wantSpans {
				t.Errorf("spans exported under traceparent %s = %d, want %d", tt.traceparent, got, tt.wantSpans)
			}
		})
	}
}

func TestTraceFanOut_LangSmithAttributesFollowTheSetting(t *testing.T) {
	cases := []struct {
		name    string
		setting exporters.LangSmithAttributes
		want    bool
	}{
		{"on", exporters.LangSmithAttributesOn, true},
		{"off", exporters.LangSmithAttributesOff, false},
		{"auto with an endpoint that is not LangSmith", exporters.LangSmithAttributesAuto, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := newOTLPHTTPTraceRecorder()
			defer rec.Close()
			cfg := httpTraceConfig(rec)
			cfg.LangSmithAttrs = tc.setting
			tp := startTraceProviderFor(t, cfg)

			ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{ThreadID: "thread-ls", TaskID: "task-ls"})
			_, span := tracing.Tracer().Start(ctx, "chat m", oteltrace.WithAttributes(attribute.String(tracing.AttrGenAIOperationName, tracing.OperationChat)))
			span.End()
			stopWithTimeout(t, tp)

			_, reqs, _ := rec.snapshot()
			spans := spansOf(reqs)
			if len(spans) != 1 {
				t.Fatalf("spans = %v, want exactly one", spanNames(reqs))
			}
			var langSmithKeys []string
			for _, kv := range spans[0].GetAttributes() {
				if strings.HasPrefix(kv.GetKey(), "langsmith.") {
					langSmithKeys = append(langSmithKeys, kv.GetKey())
				}
			}
			if !tc.want && len(langSmithKeys) > 0 {
				t.Errorf("langsmith attributes %v exported with the setting %q", langSmithKeys, tc.setting)
			}
			if tc.want {
				kind, _ := stringAttr(spans[0].GetAttributes(), tracing.AttrLSSpanKind)
				thread, _ := stringAttr(spans[0].GetAttributes(), "langsmith.metadata.thread_id")
				if kind != tracing.KindLLM || thread != "thread-ls" {
					t.Errorf("langsmith.span.kind = %q, thread_id = %q, want %q and thread-ls", kind, thread, tracing.KindLLM)
				}
			}
			for key, want := range map[string]string{
				tracing.AttrGenAIOperationName:  tracing.OperationChat,
				tracing.AttrGenAIConversationID: "thread-ls",
				tracing.AttrSAMTaskID:           "task-ls",
			} {
				if got, _ := stringAttr(spans[0].GetAttributes(), key); got != want {
					t.Errorf("%s = %q, want %q whatever the setting", key, got, want)
				}
			}
		})
	}
}

func TestTraceProviderInit_SetsTraceContextPropagation(t *testing.T) {
	for _, tt := range []struct {
		name string
		want bool
	}{{"on", true}, {"off", false}} {
		want := tt.want
		t.Run(tt.name, func(t *testing.T) {
			t.Cleanup(func() { tracing.SetTraceContextPropagation(true) })
			tracing.SetTraceContextPropagation(!want)
			cfg := exporters.ExporterConfig{
				Type: "otlp", Endpoint: "localhost:4317", Protocol: "grpc", Traces: true, Timeout: 5, SampleRatio: 1,
				PropagateTraceContext: want,
			}
			tp, err := exporters.NewTraceProvider(t.Context(), []exporters.ExporterConfig{cfg}, nil, nil)
			if err != nil {
				t.Fatalf("NewTraceProvider() error = %v", err)
			}
			if err := tp.Init(t.Context(), nil); err != nil {
				t.Fatalf("Init() error = %v", err)
			}
			t.Cleanup(func() { _ = tp.Stop(context.Background()) })
			if got := tracing.PropagatesTraceContext(); got != want {
				t.Errorf("PropagatesTraceContext() after Init with propagate_trace_context=%v = %v, want %v", want, got, want)
			}
		})
	}
}
