// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestBuildTracesEndpoint(t *testing.T) {
	cases := []struct{ in, want string }{
		{"http://localhost:4318", "http://localhost:4318/v1/traces"},
		{"http://localhost:4318/", "http://localhost:4318/v1/traces"},
		{"https://api.smith.langchain.com/otel", "https://api.smith.langchain.com/otel/v1/traces"},
		{"https://api.smith.langchain.com/otel/", "https://api.smith.langchain.com/otel/v1/traces"},
		{"https://collector.example.com/v1/traces", "https://collector.example.com/v1/traces"},
		{"https://collector.example.com/v1/traces/", "https://collector.example.com/v1/traces"},
		{"https://x.example.com/otlp/v1/traces", "https://x.example.com/otlp/v1/traces"},
		{"https://x.example.com/api/v2/otlp/v1/traces", "https://x.example.com/api/v2/otlp/v1/traces"},
	}
	for _, c := range cases {
		if got := buildTracesEndpoint(c.in); got != c.want {
			t.Errorf("buildTracesEndpoint(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCreateOTLPTraceExporter_GRPC(t *testing.T) {
	t.Parallel()
	exp, err := CreateOTLPTraceExporter(context.Background(), ExporterConfig{
		Endpoint: "localhost:4317", Protocol: ProtocolGRPC, Traces: true, Timeout: 5, Insecure: true,
		Compression: CompressionGzip,
	}, nil)
	if err != nil {
		t.Fatalf("CreateOTLPTraceExporter(grpc) error = %v, want nil", err)
	}
	_ = exp.Shutdown(context.Background())
}

func TestCreateOTLPTraceExporter_HTTP(t *testing.T) {
	exp, err := CreateOTLPTraceExporter(context.Background(), ExporterConfig{
		Endpoint: "http://localhost:4318", Protocol: ProtocolHTTP, Traces: true, Timeout: 5,
		Compression: CompressionGzip,
	}, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = exp.Shutdown(context.Background())
}

func TestNewTraceProvider_NoTracesReturnsNil(t *testing.T) {
	tp, err := NewTraceProvider(context.Background(), []ExporterConfig{
		{Endpoint: "http://localhost:4318", Protocol: ProtocolHTTP, Metrics: true, Timeout: 5},
	}, nil, nil)
	if err != nil || tp != nil {
		t.Fatalf("got provider=%v err=%v, want nil, nil", tp, err)
	}
}

func TestNewTraceProvider_GRPCUnreadableCertificateIsError(t *testing.T) {
	t.Parallel()
	_, err := NewTraceProvider(context.Background(), []ExporterConfig{
		{Endpoint: "localhost:4317", Protocol: ProtocolGRPC, Traces: true, Timeout: 5, CertificateFile: "/no/such/cert.pem"},
	}, nil, nil)
	if err == nil {
		t.Fatal("expected an error for an unreadable certificate_file")
	}
}

func TestNewTraceProvider_EveryDistinctEntryGetsAnExporterWithoutWarning(t *testing.T) {
	t.Parallel()
	logger, buf := newTestLogger()
	tp, err := NewTraceProvider(context.Background(), []ExporterConfig{
		{Endpoint: "http://first.test:4318", Protocol: ProtocolHTTP, Traces: true, Timeout: 5},
		{Endpoint: "second.test:4317", Protocol: ProtocolGRPC, Traces: true, Timeout: 5, Insecure: true},
	}, nil, logger)
	if err != nil {
		t.Fatalf("NewTraceProvider(http and grpc entries) error = %v, want nil", err)
	}
	defer func() { _ = tp.Stop(context.Background()) }()
	want := []string{"http://first.test:4318/v1/traces", "second.test:4317"}
	if !slices.Equal(tp.endpoints, want) {
		t.Errorf("endpoints = %v, want %v", tp.endpoints, want)
	}
	if strings.Contains(buf.String(), "level=WARN") {
		t.Errorf("fan-out must not warn, got: %s", buf.String())
	}
}
