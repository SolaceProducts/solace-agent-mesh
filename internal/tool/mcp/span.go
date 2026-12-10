// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package mcp

import (
	"context"
	"errors"
	"net/url"
	"strconv"

	mcpclient "github.com/mark3labs/mcp-go/client"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.40.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tooltrace"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

const (
	attrMCPMethodName      = "mcp.method.name"
	attrMCPProtocolVersion = "mcp.protocol.version"
	attrMCPSessionID       = "mcp.session.id"
	attrJSONRPCRequestID   = "jsonrpc.request.id"
	attrNetworkTransport   = "network.transport"
	attrNetworkProtocol    = "network.protocol.name"
)

const (
	methodToolsCall  = "tools/call"
	methodInitialize = "initialize"

	transportPipe = "pipe"
	transportTCP  = "tcp"
	protocolHTTP  = "http"

	defaultHTTPPort  = 80
	defaultHTTPSPort = 443

	errTypeResponseTooLarge = "response_too_large"
)

type callSpan struct {
	span   trace.Span
	failed bool
}

func startCallSpan(ctx context.Context, method, toolName string, cfg *ToolsetConfig) (context.Context, *callSpan) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	name := method
	attrs := []attribute.KeyValue{attribute.String(attrMCPMethodName, method)}
	if toolName != "" {
		name = method + " " + toolName
		attrs = append(attrs,
			attribute.String(tracing.AttrGenAIToolName, toolName),
			attribute.String(tracing.AttrGenAIOperationName, tracing.OperationExecuteTool),
		)
	}
	ctx, span := tracing.Tracer().Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient))
	if span.IsRecording() {
		span.SetAttributes(append(attrs, serverAttributes(cfg)...)...)
	}
	return ctx, &callSpan{span: span}
}

func serverAttributes(cfg *ToolsetConfig) []attribute.KeyValue {
	if cfg == nil {
		return nil
	}
	if cfg.ConnectionType == connTypeStdio {
		return []attribute.KeyValue{attribute.String(attrNetworkTransport, transportPipe)}
	}
	attrs := []attribute.KeyValue{
		attribute.String(attrNetworkTransport, transportTCP),
		attribute.String(attrNetworkProtocol, protocolHTTP),
	}
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return attrs
	}
	if host := u.Hostname(); host != "" {
		attrs = append(attrs, attribute.String(tracing.AttrServerAddress, host))
	}
	if port, ok := effectivePort(u); ok {
		attrs = append(attrs, attribute.Int(tracing.AttrServerPort, port))
	}
	return attrs
}

func effectivePort(u *url.URL) (int, bool) {
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		return port, err == nil
	}
	switch u.Scheme {
	case "https":
		return defaultHTTPSPort, true
	case "http":
		return defaultHTTPPort, true
	}
	return 0, false
}

func (s *callSpan) describeCall(conn *mcpclient.Client, requestID string) {
	if s == nil || !s.span.IsRecording() {
		return
	}
	s.span.SetAttributes(
		attribute.String(attrJSONRPCRequestID, requestID),
		attribute.String(attrMCPProtocolVersion, conn.ProtocolVersion()),
	)
	if sessionID := conn.GetSessionId(); sessionID != "" && tracing.RecordsContent(s.span) {
		s.span.SetAttributes(attribute.String(attrMCPSessionID, sessionID))
	}
}

func (s *callSpan) rpcError(code int, message string) {
	if s == nil {
		return
	}
	s.failed = true
	codeText := strconv.Itoa(code)
	s.span.SetAttributes(semconv.RPCResponseStatusCodeKey.String(codeText))
	tracing.SetError(s.span, codeText, message)
}

func (s *callSpan) toolError() {
	if s == nil {
		return
	}
	s.failed = true
	tracing.SetError(s.span, tooltrace.ErrorTypeTool, "")
}

func (s *callSpan) end(err error) {
	if s == nil {
		return
	}
	defer s.span.End()
	if err == nil || s.failed {
		return
	}
	text := ""
	if tracing.RecordsContent(s.span) {
		text = logging.RedactURLQueries(logging.UnwrapURLError(err).Error())
	}
	tracing.SetError(s.span, classifyCallError(err), text)
}

func classifyCallError(err error) string {
	if errors.Is(err, ErrMCPResponseTooLarge) {
		return errTypeResponseTooLarge
	}
	return tracing.ClassifyTransportError(err)
}

func traceparentMeta(ctx context.Context) (string, bool) {
	if !tracing.PropagatesTraceContext() {
		return "", false
	}
	props := map[string]string{}
	tracing.Inject(ctx, props)
	traceparent, ok := props[tracing.PropTraceParent]
	return traceparent, ok
}

func (m *Manager) toolsetConfig(clientID string) *ToolsetConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if shared, ok := m.clients[clientID]; ok {
		return shared.cfg
	}
	return nil
}
