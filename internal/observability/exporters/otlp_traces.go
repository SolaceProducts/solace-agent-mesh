// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
)

func CreateOTLPTraceExporter(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) (sdktrace.SpanExporter, error) {
	if logger == nil {
		logger = slog.Default()
	}
	switch cfg.Protocol {
	case ProtocolHTTP:
		return createOTLPHTTPTrace(ctx, cfg, logger)
	case ProtocolGRPC:
		return createOTLPGRPCTrace(ctx, cfg, logger)
	default:
		return nil, fmt.Errorf("unsupported protocol: %s", cfg.Protocol)
	}
}

func createOTLPHTTPTrace(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) (sdktrace.SpanExporter, error) {
	endpoint := buildTracesEndpoint(cfg.Endpoint)

	opts := []otlptracehttp.Option{
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithTimeout(time.Duration(cfg.Timeout * float64(time.Second))),
	}
	if len(cfg.Headers) > 0 {
		opts = append(opts, otlptracehttp.WithHeaders(cfg.Headers))
	}
	if comp := mapHTTPTraceCompression(cfg.Compression, logger); comp != otlptracehttp.NoCompression {
		opts = append(opts, otlptracehttp.WithCompression(comp))
	}

	tlsCfg, err := httpTLSConfig(cfg)
	if err != nil {
		return nil, err
	}
	if tlsCfg != nil {
		opts = append(opts, otlptracehttp.WithTLSClientConfig(tlsCfg))
	}

	exp, err := otlptracehttp.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP HTTP trace exporter: %w", err)
	}
	logger.Info("created OTLP HTTP trace exporter",
		"endpoint", logging.RedactURL(endpoint),
		"compression", cfg.Compression,
	)
	return exp, nil
}

func createOTLPGRPCTrace(ctx context.Context, cfg ExporterConfig, logger *slog.Logger) (sdktrace.SpanExporter, error) {
	opts := []otlptracegrpc.Option{
		otlptracegrpc.WithEndpoint(stripScheme(cfg.Endpoint)),
		otlptracegrpc.WithTimeout(time.Duration(cfg.Timeout * float64(time.Second))),
	}
	if len(cfg.Headers) > 0 {
		opts = append(opts, otlptracegrpc.WithHeaders(cfg.Headers))
	}
	creds, err := grpcTransportCredentials(cfg)
	if err != nil {
		return nil, err
	}
	opts = append(opts, otlptracegrpc.WithTLSCredentials(creds))
	if comp := mapGRPCCompression(cfg.Compression, logger); comp != "" {
		opts = append(opts, otlptracegrpc.WithCompressor(comp))
	}

	exp, err := otlptracegrpc.New(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("create OTLP gRPC trace exporter: %w", err)
	}
	logger.Info("created OTLP gRPC trace exporter",
		"endpoint", logging.RedactURL(cfg.Endpoint),
		"compression", cfg.Compression,
		"tls", grpcUsesTLS(cfg.Endpoint, cfg.Insecure),
	)
	return exp, nil
}

func buildTracesEndpoint(base string) string {
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/v1/traces") {
		return base
	}
	if strings.Contains(base, "/otlp/v1/traces") || strings.Contains(base, "/api/v2/otlp/v1/traces") {
		return base
	}
	return base + "/v1/traces"
}

func mapHTTPTraceCompression(s string, logger *slog.Logger) otlptracehttp.Compression {
	switch s {
	case CompressionNone, "":
		return otlptracehttp.NoCompression
	case CompressionGzip:
		return otlptracehttp.GzipCompression
	case CompressionDeflate:
		logger.Warn("HTTP trace exporter: deflate compression is not supported by the OTLP HTTP exporter, falling back to none")
		return otlptracehttp.NoCompression
	default:
		logger.Warn("unknown compression value, falling back to none", "value", s)
		return otlptracehttp.NoCompression
	}
}
