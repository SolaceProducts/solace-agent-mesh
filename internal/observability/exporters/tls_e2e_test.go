// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters_test

import (
	"bytes"
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/grpc/credentials"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/exporters"
)

type otlpSignal struct {
	name   string
	path   string
	marker string
	export func(ctx context.Context, cfg exporters.ExporterConfig) error
}

func otlpSignals() []otlpSignal {
	return []otlpSignal{
		{"traces", "/v1/traces", "tls-span", func(ctx context.Context, cfg exporters.ExporterConfig) error {
			exp, err := exporters.CreateOTLPTraceExporter(ctx, cfg, nil)
			if err != nil {
				return err
			}
			defer func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) }()
			return exp.ExportSpans(ctx, tracetest.SpanStubs{{Name: "tls-span"}}.Snapshots())
		}},
		{"metrics", "/v1/metrics", "tls.counter", func(ctx context.Context, cfg exporters.ExporterConfig) error {
			exp, err := exporters.CreateOTLPMetricExporter(ctx, cfg, nil)
			if err != nil {
				return err
			}
			defer func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) }()
			return exp.Export(ctx, &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{
				Scope: instrumentation.Scope{Name: "tls-scope"},
				Metrics: []metricdata.Metrics{{
					Name: "tls.counter",
					Data: metricdata.Sum[int64]{
						Temporality: metricdata.CumulativeTemporality,
						IsMonotonic: true,
						DataPoints:  []metricdata.DataPoint[int64]{{Value: 7}},
					},
				}},
			}}})
		}},
		{"logs", "/v1/logs", "tls-log", func(ctx context.Context, cfg exporters.ExporterConfig) error {
			exp, err := exporters.CreateOTLPLogExporter(ctx, cfg, nil)
			if err != nil {
				return err
			}
			defer func() { _ = exp.Shutdown(context.WithoutCancel(ctx)) }()
			var rec sdklog.Record
			rec.SetBody(attribute.StringValue("tls-log"))
			return exp.Export(ctx, []sdklog.Record{rec})
		}},
	}
}

type tlsOTLPReceiver struct {
	mu     sync.Mutex
	bodies map[string][]byte
	server *httptest.Server
	caPath string
}

func startTLSOTLPReceiver(t *testing.T) *tlsOTLPReceiver {
	t.Helper()
	r := &tlsOTLPReceiver{bodies: map[string][]byte{}}
	r.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() { _ = req.Body.Close() }()
		body, err := io.ReadAll(req.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		r.mu.Lock()
		r.bodies[req.URL.Path] = append(r.bodies[req.URL.Path], body...)
		r.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(r.server.Close)
	r.caPath = filepath.Join(t.TempDir(), "server.pem")
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: r.server.Certificate().Raw})
	if err := os.WriteFile(r.caPath, certPEM, 0o600); err != nil {
		t.Fatalf("write server certificate: %v", err)
	}
	return r
}

func (r *tlsOTLPReceiver) body(path string) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return bytes.Clone(r.bodies[path])
}

func TestOTLPHTTP_CertificateFileTrustsAnHTTPSReceiver(t *testing.T) {
	t.Parallel()
	for _, sig := range otlpSignals() {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			rec := startTLSOTLPReceiver(t)
			cfg := exporters.ExporterConfig{
				Endpoint: rec.server.URL, Protocol: exporters.ProtocolHTTP, Timeout: 5, CertificateFile: rec.caPath,
			}
			if err := sig.export(t.Context(), cfg); err != nil {
				t.Fatalf("export over HTTPS with certificate_file: %v", err)
			}
			if !bytes.Contains(rec.body(sig.path), []byte(sig.marker)) {
				t.Errorf("receiver body for %s does not contain %q", sig.path, sig.marker)
			}
		})
	}
}

func TestOTLPHTTP_HTTPSReceiverWithoutCertificateFileIsRejected(t *testing.T) {
	t.Parallel()
	for _, sig := range otlpSignals() {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			rec := startTLSOTLPReceiver(t)
			cfg := exporters.ExporterConfig{Endpoint: rec.server.URL, Protocol: exporters.ProtocolHTTP, Timeout: 5}
			if err := sig.export(t.Context(), cfg); err == nil {
				t.Error("export to a self-signed HTTPS receiver without certificate_file must fail")
			}
			if got := rec.body(sig.path); len(got) != 0 {
				t.Errorf("receiver got %d bytes, want none", len(got))
			}
		})
	}
}

func firstByteFromClient(t *testing.T, sig otlpSignal, endpointScheme string, insecure bool) byte {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	first := make(chan byte, 1)
	go func() {
		conn, err := lis.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		b := make([]byte, 1)
		if _, err := io.ReadFull(conn, b); err != nil {
			return
		}
		first <- b[0]
	}()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	cfg := exporters.ExporterConfig{
		Endpoint: endpointScheme + lis.Addr().String(), Protocol: exporters.ProtocolGRPC, Timeout: 60, Insecure: insecure,
	}
	go func() {
		defer close(done)
		_ = sig.export(ctx, cfg)
	}()
	var got byte
	select {
	case got = <-first:
	case <-time.After(10 * time.Second):
		t.Fatal("the client sent no bytes within 10s")
	}
	cancel()
	<-done
	return got
}

func TestOTLPGRPC_TransportMatchesSchemeAndInsecure(t *testing.T) {
	t.Parallel()
	const (
		tlsRecord        byte = 0x16
		http2PrefaceByte byte = 'P'
	)
	tests := []struct {
		name     string
		scheme   string
		insecure bool
		want     byte
	}{
		{"https scheme with insecure sends a TLS handshake", "https://", true, tlsRecord},
		{"http scheme with insecure sends plaintext HTTP/2", "http://", true, http2PrefaceByte},
		{"bare host with insecure sends plaintext HTTP/2", "", true, http2PrefaceByte},
		{"http scheme without insecure sends a TLS handshake", "http://", false, tlsRecord},
		{"bare host without insecure sends a TLS handshake", "", false, tlsRecord},
		{"uppercase https scheme with insecure sends a TLS handshake", "HTTPS://", true, tlsRecord},
		{"uppercase http scheme with insecure sends plaintext HTTP/2", "HTTP://", true, http2PrefaceByte},
		{"mixed-case http scheme without insecure sends a TLS handshake", "Http://", false, tlsRecord},
	}
	for _, sig := range otlpSignals() {
		for _, tt := range tests {
			t.Run(sig.name+" "+tt.name, func(t *testing.T) {
				t.Parallel()
				if got := firstByteFromClient(t, sig, tt.scheme, tt.insecure); got != tt.want {
					t.Errorf("first byte on the wire = %#x, want %#x", got, tt.want)
				}
			})
		}
	}
}

func TestOTLPGRPC_TLSEndpointIgnoresInsecureEnvironmentVariables(t *testing.T) {
	for _, name := range []string{
		"OTEL_EXPORTER_OTLP_INSECURE",
		"OTEL_EXPORTER_OTLP_TRACES_INSECURE",
		"OTEL_EXPORTER_OTLP_METRICS_INSECURE",
		"OTEL_EXPORTER_OTLP_LOGS_INSECURE",
	} {
		t.Setenv(name, "true")
	}
	tests := []struct {
		name   string
		scheme string
	}{
		{"https scheme", "https://"},
		{"bare host", ""},
	}
	for _, sig := range otlpSignals() {
		for _, tt := range tests {
			t.Run(sig.name+" "+tt.name, func(t *testing.T) {
				if got := firstByteFromClient(t, sig, tt.scheme, false); got != 0x16 {
					t.Errorf("first byte on the wire = %#x, want 0x16", got)
				}
			})
		}
	}
}

func TestOTLPHTTP_CertificateFileOfAnUnrelatedCAIsRejected(t *testing.T) {
	t.Parallel()
	for _, sig := range otlpSignals() {
		t.Run(sig.name, func(t *testing.T) {
			t.Parallel()
			rec := startTLSOTLPReceiver(t)
			_, otherCA := writeLoopbackTLS(t)
			cfg := exporters.ExporterConfig{
				Endpoint: rec.server.URL, Protocol: exporters.ProtocolHTTP, Timeout: 5, CertificateFile: otherCA,
			}
			if err := sig.export(t.Context(), cfg); err == nil {
				t.Error("export to an HTTPS receiver whose certificate the certificate_file CA did not sign must fail")
			}
			if got := rec.body(sig.path); len(got) != 0 {
				t.Errorf("receiver got %d bytes, want none", len(got))
			}
		})
	}
}

func grpcServerHandshake(t *testing.T, sig otlpSignal, certificateFile string, serverCreds credentials.TransportCredentials, listener net.Listener) error {
	t.Helper()
	result := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			result <- err
			return
		}
		defer func() { _ = conn.Close() }()
		_, _, err = serverCreds.ServerHandshake(conn)
		result <- err
	}()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	cfg := exporters.ExporterConfig{
		Endpoint: "https://" + listener.Addr().String(), Protocol: exporters.ProtocolGRPC, Timeout: 60, CertificateFile: certificateFile,
	}
	go func() {
		defer close(done)
		_ = sig.export(ctx, cfg)
	}()
	var err error
	select {
	case err = <-result:
	case <-time.After(10 * time.Second):
		err = errors.New("the client did not reach the TLS handshake within 10s")
	}
	cancel()
	<-done
	return err
}

func TestOTLPGRPC_CertificateFileDecidesWhoseHandshakeTheClientAccepts(t *testing.T) {
	t.Parallel()
	for _, sig := range otlpSignals() {
		t.Run(sig.name+" trusts the CA in certificate_file", func(t *testing.T) {
			t.Parallel()
			serverCreds, caPath := writeLoopbackTLS(t)
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			t.Cleanup(func() { _ = lis.Close() })
			if err := grpcServerHandshake(t, sig, caPath, serverCreds, lis); err != nil {
				t.Errorf("TLS handshake with the CA in certificate_file: %v", err)
			}
		})
		t.Run(sig.name+" rejects a server signed by an unrelated CA", func(t *testing.T) {
			t.Parallel()
			serverCreds, _ := writeLoopbackTLS(t)
			_, otherCA := writeLoopbackTLS(t)
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			t.Cleanup(func() { _ = lis.Close() })
			if err := grpcServerHandshake(t, sig, otherCA, serverCreds, lis); err == nil {
				t.Error("TLS handshake succeeded against a server the certificate_file CA did not sign, want failure")
			}
		})
	}
}

func TestOTLPGRPC_InsecureWinsOverTheCertificateEnvironmentVariable(t *testing.T) {
	_, caPath := writeLoopbackTLS(t)
	t.Setenv("OTEL_EXPORTER_OTLP_CERTIFICATE", caPath)
	for _, sig := range otlpSignals() {
		t.Run(sig.name, func(t *testing.T) {
			if got := firstByteFromClient(t, sig, "http://", true); got != 'P' {
				t.Errorf("first byte on the wire = %#x, want plaintext %#x", got, byte('P'))
			}
		})
	}
}
