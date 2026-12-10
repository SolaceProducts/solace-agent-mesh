// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package exporters

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const traceShutdownTimeout = 5 * time.Second

type TraceProvider struct {
	mu      sync.Mutex
	stopped bool
	lastErr error
	restore func()

	tp        *sdktrace.TracerProvider
	proc      sdktrace.SpanProcessor
	res       *resource.Resource
	cfg       ExporterConfig
	langSmith bool
	endpoints []string
	logger    *slog.Logger
}

func NewTraceProvider(ctx context.Context, configs []ExporterConfig, res *resource.Resource, logger *slog.Logger) (*TraceProvider, error) {
	if logger == nil {
		logger = slog.Default()
	}

	var enabled []ExporterConfig
	for _, c := range configs {
		if c.Traces {
			enabled = append(enabled, c)
		}
	}
	if len(enabled) == 0 {
		return nil, nil
	}
	for _, c := range enabled {
		if c.TraceConfigError != nil {
			return nil, fmt.Errorf("invalid trace exporter config for %s: %w", logging.RedactURL(c.Endpoint), c.TraceConfigError)
		}
	}
	if err := checkTraceSettingsMatch(enabled); err != nil {
		return nil, err
	}
	chosen := enabled[0]

	var procs fanOutProcessor
	var kept []ExporterConfig
	shutdownBuilt := func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), traceShutdownTimeout)
		defer cancel()
		_ = procs.Shutdown(stopCtx)
	}
	for _, c := range enabled {
		if i := slices.IndexFunc(kept, func(k ExporterConfig) bool { return sameTraceDestination(k, c) }); i >= 0 {
			logger.Debug("skipping duplicate trace exporter; it targets the same destination as an earlier entry",
				"endpoint", displayTraceEndpoint(c), "first", displayTraceEndpoint(kept[i]))
			continue
		}
		exp, err := CreateOTLPTraceExporter(ctx, c, logger)
		if err != nil {
			shutdownBuilt()
			return nil, fmt.Errorf("create OTLP trace exporter for %s: %w", logging.RedactURL(c.Endpoint), err)
		}
		kept = append(kept, c)
		procs = append(procs, sdktrace.NewBatchSpanProcessor(exp))
	}

	langSmith := langSmithAttributesEnabled(enabled)
	proc := tracing.NewMetadataProcessor(procs, langSmith)
	opts := []sdktrace.TracerProviderOption{
		sdktrace.WithSampler(sdktrace.ParentBased(tracing.RatioSampler(chosen.SampleRatio))),
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(proc),
	}
	if res != nil {
		opts = append(opts, sdktrace.WithResource(res))
	} else {
		res = resource.Default()
	}
	endpoints := make([]string, len(kept))
	for i, c := range kept {
		endpoints[i] = displayTraceEndpoint(c)
	}
	return &TraceProvider{
		tp:        sdktrace.NewTracerProvider(opts...),
		proc:      proc,
		res:       res,
		cfg:       chosen,
		langSmith: langSmith,
		endpoints: endpoints,
		logger:    logger,
	}, nil
}

func traceEndpoint(c ExporterConfig) string {
	if c.Protocol == ProtocolGRPC {
		return stripScheme(c.Endpoint)
	}
	return buildTracesEndpoint(c.Endpoint)
}

func displayTraceEndpoint(c ExporterConfig) string {
	if c.Protocol == ProtocolGRPC {
		return stripScheme(logging.RedactURL(c.Endpoint))
	}
	return logging.RedactURL(buildTracesEndpoint(c.Endpoint))
}

func sameTraceDestination(a, b ExporterConfig) bool {
	return a.Protocol == b.Protocol &&
		traceEndpoint(a) == traceEndpoint(b) &&
		maps.Equal(a.Headers, b.Headers) &&
		sameTraceTransport(a, b)
}

func sameTraceTransport(a, b ExporterConfig) bool {
	usesTLS := traceUsesTLS(a)
	return usesTLS == traceUsesTLS(b) && (!usesTLS || a.CertificateFile == b.CertificateFile)
}

func traceUsesTLS(c ExporterConfig) bool {
	if c.Protocol == ProtocolGRPC {
		return grpcUsesTLS(c.Endpoint, c.Insecure)
	}
	return hasScheme(c.Endpoint, schemeHTTPS)
}

func checkTraceSettingsMatch(enabled []ExporterConfig) error {
	first := enabled[0]
	for _, c := range enabled[1:] {
		for _, f := range []struct {
			key  string
			same bool
		}{
			{"capture_content", c.CaptureContent == first.CaptureContent},
			{"content_max_bytes", c.ContentMaxBytes == first.ContentMaxBytes},
			{"user_id_mode", c.UserIDMode == first.UserIDMode},
			{"user_id_salt", c.UserIDSalt == first.UserIDSalt || first.UserIDMode != string(tracing.UserIDModeHashed)},
			{"sample_ratio", c.SampleRatio == first.SampleRatio},
			{"propagate_trace_context", c.PropagateTraceContext == first.PropagateTraceContext},
			{"langsmith_attributes", c.LangSmithAttrs.normalized() == first.LangSmithAttrs.normalized()},
			{"inbound_trace_context", c.InboundTraceContext == first.InboundTraceContext},
			{"broker_trace_context", c.BrokerTraceContext == first.BrokerTraceContext},
		} {
			if !f.same {
				return fmt.Errorf("exporters that set traces: true must use the same %s; %s and %s differ",
					f.key, displayTraceEndpoint(first), displayTraceEndpoint(c))
			}
		}
	}
	return nil
}

func (p *TraceProvider) Init(_ context.Context, _ config.Config) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restore != nil {
		return nil
	}
	tracing.SetContentCapture(p.cfg.CaptureContent, p.cfg.ContentMaxBytes)
	tracing.SetTraceContextPropagation(p.cfg.PropagateTraceContext)
	tracing.SetUserIDMode(tracing.UserIDMode(p.cfg.UserIDMode), []byte(p.cfg.UserIDSalt))
	tracing.SetInboundMode(p.cfg.InboundTraceContext)
	tracing.SetBrokerTraceContext(p.cfg.BrokerTraceContext)
	restoreTracer := tracing.Install(p.tp)
	restoreRelay := tracing.InstallRelaySink(p.exportRelayed)
	p.restore = func() {
		restoreRelay()
		restoreTracer()
	}
	p.logger.Info("OTLP tracing enabled",
		"endpoints", p.endpoints,
		"sampleRatio", p.cfg.SampleRatio,
		"captureContent", p.cfg.CaptureContent,
		"propagateTraceContext", p.cfg.PropagateTraceContext,
		"userIDMode", p.cfg.UserIDMode,
		"langSmithAttributes", p.langSmith,
		"inboundTraceContext", p.cfg.InboundTraceContext,
		"brokerTraceContext", p.cfg.BrokerTraceContext)
	return nil
}

type relayedSpan struct {
	sdktrace.ReadOnlySpan
	res *resource.Resource
}

func (s relayedSpan) Resource() *resource.Resource { return s.res }

func (p *TraceProvider) exportRelayed(spans []sdktrace.ReadOnlySpan) {
	for _, s := range spans {
		p.proc.OnEnd(relayedSpan{ReadOnlySpan: s, res: p.res})
	}
}

func (p *TraceProvider) Start(_ context.Context) error { return nil }

func (p *TraceProvider) Stop(ctx context.Context) error {
	p.mu.Lock()
	if p.stopped {
		err := p.lastErr
		p.mu.Unlock()
		return err
	}
	p.stopped = true
	p.mu.Unlock()
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, traceShutdownTimeout)
		defer cancel()
	}
	err := p.tp.Shutdown(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.restore != nil {
		p.restore()
		p.restore = nil
		tracing.SetUserIDMode(tracing.UserIDModeRaw, nil)
		tracing.SetInboundMode(tracing.DefaultInboundMode)
		tracing.SetBrokerTraceContext(false)
	}
	if err != nil {
		p.lastErr = fmt.Errorf("shutdown OTLP trace provider: %w", err)
	}
	return p.lastErr
}

func (p *TraceProvider) Health() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastErr
}
