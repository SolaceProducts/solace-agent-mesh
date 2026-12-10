// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestGRPCUsesTLS(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		endpoint string
		insecure bool
		want     bool
	}{
		{"https scheme with insecure still uses TLS", "https://collector.test:4317", true, true},
		{"http scheme with insecure is plaintext", "http://collector.test:4317", true, false},
		{"bare host with insecure is plaintext", "collector.test:4317", true, false},
		{"http scheme without insecure uses TLS", "http://collector.test:4317", false, true},
		{"bare host without insecure uses TLS", "collector.test:4317", false, true},
		{"https scheme without insecure uses TLS", "https://collector.test:4317", false, true},
		{"uppercase https scheme with insecure still uses TLS", "HTTPS://collector.test:4317", true, true},
		{"mixed-case https scheme with insecure still uses TLS", "Https://collector.test:4317", true, true},
		{"uppercase http scheme with insecure is plaintext", "HTTP://collector.test:4317", true, false},
		{"mixed-case http scheme without insecure uses TLS", "Http://collector.test:4317", false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := grpcUsesTLS(tt.endpoint, tt.insecure); got != tt.want {
				t.Errorf("grpcUsesTLS(%q, %v) = %v, want %v", tt.endpoint, tt.insecure, got, tt.want)
			}
		})
	}
}

func TestGRPCExporters_LogEffectiveTLSForHTTPSEndpointWithInsecure(t *testing.T) {
	t.Parallel()
	creators := map[string]func(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) error{
		"traces": func(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) error {
			exp, err := CreateOTLPTraceExporter(ctx, cfg, logger)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
		"metrics": func(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) error {
			exp, err := CreateOTLPMetricExporter(ctx, cfg, logger)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
		"logs": func(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) error {
			exp, err := CreateOTLPLogExporter(ctx, cfg, logger)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
	}
	tlsField := regexp.MustCompile(`\btls=(\w+)`)
	for signal, create := range creators {
		t.Run(signal, func(t *testing.T) {
			t.Parallel()
			logger, buf := newTestLogger()
			cfg := ExporterConfig{Endpoint: "https://collector.test:4317", Protocol: ProtocolGRPC, Timeout: 5, Insecure: true}
			if err := create(t.Context(), cfg, logger); err != nil {
				t.Fatalf("create exporter: %v", err)
			}
			m := tlsField.FindStringSubmatch(buf.String())
			if len(m) < 2 || m[1] != "true" {
				t.Errorf("created-exporter log tls field = %v, want true; log: %s", m, buf.String())
			}
			if bytes.Contains(buf.Bytes(), []byte("insecure=")) {
				t.Errorf("created-exporter log must not carry the raw insecure setting: %s", buf.String())
			}
		})
	}
}

var warnMessagePattern = regexp.MustCompile(`level=WARN msg="([^"]*)"`)

func warnMessages(buf *bytes.Buffer) []string {
	var out []string
	for _, m := range warnMessagePattern.FindAllStringSubmatch(buf.String(), -1) {
		out = append(out, m[1])
	}
	return out
}

func TestValidateExporterConfig_TLSWarnings(t *testing.T) {
	t.Parallel()
	const (
		grpcHTTPSInsecure = "gRPC exporter endpoint uses https://, so 'insecure: true' is ignored and the connection uses TLS"
		grpcHTTPNotSecure = "gRPC exporter endpoint uses http:// but 'insecure' is not true, so the connection uses TLS; set 'insecure: true' for plaintext"
		httpInsecure      = "'insecure' has no effect for protocol http; the endpoint scheme decides whether TLS is used"
		httpCertPlaintext = "'certificate_file' is unused because the http exporter endpoint uses plaintext http://"
	)
	tests := []struct {
		name     string
		endpoint string
		protocol string
		extra    map[string]any
		want     []string
	}{
		{"grpc https with insecure", "https://collector.test:4317", "grpc", map[string]any{"insecure": true}, []string{grpcHTTPSInsecure}},
		{"grpc http without insecure", "http://collector.test:4317", "grpc", nil, []string{grpcHTTPNotSecure}},
		{"grpc http with insecure false", "http://collector.test:4317", "grpc", map[string]any{"insecure": false}, []string{grpcHTTPNotSecure}},
		{"http with insecure true", "https://collector.test:4318", "http", map[string]any{"insecure": true}, []string{httpInsecure}},
		{"http plaintext endpoint with certificate_file", "http://collector.test:4318", "http", map[string]any{"certificate_file": "/etc/ca.pem"}, []string{httpCertPlaintext}},
		{"grpc uppercase https with insecure", "HTTPS://collector.test:4317", "grpc", map[string]any{"insecure": true}, []string{grpcHTTPSInsecure}},
		{"grpc mixed-case http without insecure", "Http://collector.test:4317", "grpc", nil, []string{grpcHTTPNotSecure}},
		{"http uppercase plaintext endpoint with certificate_file", "HTTP://collector.test:4318", "http", map[string]any{"certificate_file": "/etc/ca.pem"}, []string{httpCertPlaintext}},
		{"grpc uppercase http with insecure", "HTTP://collector.test:4317", "grpc", map[string]any{"insecure": true}, nil},
		{"grpc https alone", "https://collector.test:4317", "grpc", nil, nil},
		{"grpc http with insecure", "http://collector.test:4317", "grpc", map[string]any{"insecure": true}, nil},
		{"grpc bare host with insecure", "collector.test:4317", "grpc", map[string]any{"insecure": true}, nil},
		{"grpc bare host without insecure", "collector.test:4317", "grpc", nil, nil},
		{"grpc https with certificate_file", "https://collector.test:4317", "grpc", map[string]any{"certificate_file": "/etc/ca.pem"}, nil},
		{"http with insecure false", "http://collector.test:4318", "http", map[string]any{"insecure": false}, nil},
		{"http https with certificate_file", "https://collector.test:4318", "http", map[string]any{"certificate_file": "/etc/ca.pem"}, nil},
		{"http plaintext alone", "http://collector.test:4318", "http", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			logger, buf := newTestLogger()
			raw := map[string]any{"type": "otlp", "endpoint": tt.endpoint, "protocol": tt.protocol, "metrics": true}
			for k, v := range tt.extra {
				raw[k] = v
			}
			if _, err := ValidateExporterConfig(raw, logger); err != nil {
				t.Fatalf("ValidateExporterConfig() error = %v, want nil", err)
			}
			if got := warnMessages(buf); !slices.Equal(got, tt.want) {
				t.Errorf("warnings = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestValidateExporterConfig_TLSWarningRedactsEndpointCredentials(t *testing.T) {
	t.Parallel()
	logger, buf := newTestLogger()
	raw := map[string]any{
		"type": "otlp", "endpoint": "https://user:hunter2@collector.test:4317?token=abc", "protocol": "grpc",
		"metrics": true, "insecure": true,
	}
	if _, err := ValidateExporterConfig(raw, logger); err != nil {
		t.Fatalf("ValidateExporterConfig() error = %v, want nil", err)
	}
	if got := len(warnMessages(buf)); got != 1 {
		t.Fatalf("warning count = %d, want 1; log: %s", got, buf.String())
	}
	if !bytes.Contains(buf.Bytes(), []byte("endpoint=https://xxxxx@collector.test:4317")) {
		t.Errorf("warning must carry the redacted endpoint, got: %s", buf.String())
	}
	for _, secret := range []string{"hunter2", "token=abc", "user:"} {
		if bytes.Contains(buf.Bytes(), []byte(secret)) {
			t.Errorf("warning leaked %q: %s", secret, buf.String())
		}
	}
}

func TestHTTPExporters_UnusableCertificateFileFailsCreation(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.pem")
	notPEM := filepath.Join(dir, "not-a-cert.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	creators := map[string]func(ctx context.Context, cfg ExporterConfig) error{
		"traces": func(ctx context.Context, cfg ExporterConfig) error {
			_, err := CreateOTLPTraceExporter(ctx, cfg, nil)
			return err
		},
		"metrics": func(ctx context.Context, cfg ExporterConfig) error {
			_, err := CreateOTLPMetricExporter(ctx, cfg, nil)
			return err
		},
		"logs": func(ctx context.Context, cfg ExporterConfig) error {
			_, err := CreateOTLPLogExporter(ctx, cfg, nil)
			return err
		},
	}
	for signal, create := range creators {
		t.Run(signal+" with a missing file", func(t *testing.T) {
			t.Parallel()
			cfg := ExporterConfig{Endpoint: "https://collector.test:4318", Protocol: ProtocolHTTP, Timeout: 5, CertificateFile: missing}
			err := create(t.Context(), cfg)
			want := `read CA bundle "` + missing + `": open ` + missing + `: no such file or directory`
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
		})
		t.Run(signal+" with a file holding no certificate", func(t *testing.T) {
			t.Parallel()
			cfg := ExporterConfig{Endpoint: "https://collector.test:4318", Protocol: ProtocolHTTP, Timeout: 5, CertificateFile: notPEM}
			err := create(t.Context(), cfg)
			want := `parse CA bundle "` + notPEM + `": no PEM certs found`
			if err == nil || err.Error() != want {
				t.Errorf("error = %v, want %q", err, want)
			}
		})
	}
}

func TestHTTPExporters_CertificateFileIsIgnoredForPlaintextEndpoint(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	notPEM := filepath.Join(dir, "not-a-cert.pem")
	if err := os.WriteFile(notPEM, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	creators := map[string]func(ctx context.Context, cfg ExporterConfig) error{
		"traces": func(ctx context.Context, cfg ExporterConfig) error {
			exp, err := CreateOTLPTraceExporter(ctx, cfg, nil)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
		"metrics": func(ctx context.Context, cfg ExporterConfig) error {
			exp, err := CreateOTLPMetricExporter(ctx, cfg, nil)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
		"logs": func(ctx context.Context, cfg ExporterConfig) error {
			exp, err := CreateOTLPLogExporter(ctx, cfg, nil)
			if err == nil {
				_ = exp.Shutdown(context.WithoutCancel(ctx))
			}
			return err
		},
	}
	files := map[string]string{
		"a valid certificate_file":   writeTestCAPEM(t, dir),
		"a missing certificate_file": filepath.Join(dir, "missing.pem"),
		"a non-PEM certificate_file": notPEM,
	}
	for signal, create := range creators {
		for name, file := range files {
			t.Run(signal+" with "+name, func(t *testing.T) {
				t.Parallel()
				cfg := ExporterConfig{Endpoint: "http://collector.test:4318", Protocol: ProtocolHTTP, Timeout: 5, CertificateFile: file}
				if err := create(t.Context(), cfg); err != nil {
					t.Errorf("create exporter for a plaintext endpoint: %v", err)
				}
			})
		}
	}
}

func writeTestCAPEM(t *testing.T, dir string) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	path := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write CA PEM: %v", err)
	}
	return path
}
