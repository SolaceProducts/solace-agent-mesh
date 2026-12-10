// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/logging"
)

const (
	nonStandardMethod       = "_OTHER"
	nonStandardMethodName   = "HTTP"
	errorTypeTimeout        = "timeout"
	errorTypeCanceled       = "canceled"
	errorTypeDNS            = "dns_error"
	errorTypeTLS            = "tls_error"
	errorTypeConnection     = "connection_error"
	ErrorTypeOther          = "_OTHER"
	statusCodeErrorFloor    = 400
	defaultHTTPSPort        = 443
	defaultHTTPPort         = 80
	switchingProtocolStatus = http.StatusSwitchingProtocols
)

var standardMethods = map[string]struct{}{
	http.MethodGet:     {},
	http.MethodHead:    {},
	http.MethodPost:    {},
	http.MethodPut:     {},
	http.MethodDelete:  {},
	http.MethodConnect: {},
	http.MethodOptions: {},
	http.MethodTrace:   {},
	http.MethodPatch:   {},
}

var protocolVersions = map[string]string{
	"HTTP/1.0": "1.0",
	"HTTP/1.1": "1.1",
	"HTTP/2.0": "2",
	"HTTP/3.0": "3",
}

var propagateTraceContext atomic.Bool

func init() { propagateTraceContext.Store(true) }

func SetTraceContextPropagation(enabled bool) { propagateTraceContext.Store(enabled) }

func PropagatesTraceContext() bool { return propagateTraceContext.Load() }

type HTTPClientOptions struct {
	URLTemplate         string
	ResendCount         int
	SuppressPropagation bool
	HideDestination     bool
}

type HTTPClientSpan struct {
	span     trace.Span
	spanCtx  trace.SpanContext
	suppress bool
	once     sync.Once
}

func StartHTTPClientSpan(ctx context.Context, method string, u *url.URL, opts HTTPClientOptions) (context.Context, *HTTPClientSpan) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, nil
	}
	normalized, original := normalizeMethod(method)
	ctx, span := Tracer().Start(ctx, clientSpanName(normalized, opts.URLTemplate), trace.WithSpanKind(trace.SpanKindClient))
	if span.IsRecording() {
		span.SetAttributes(clientAttributes(span, normalized, original, u, opts)...)
	}
	return ctx, &HTTPClientSpan{
		span:     span,
		spanCtx:  span.SpanContext(),
		suppress: opts.SuppressPropagation,
	}
}

func normalizeMethod(method string) (normalized, original string) {
	if method == "" {
		return http.MethodGet, ""
	}
	if upper := strings.ToUpper(method); isStandardMethod(upper) {
		return upper, ""
	}
	return nonStandardMethod, method
}

func isStandardMethod(method string) bool {
	_, ok := standardMethods[method]
	return ok
}

func clientSpanName(normalizedMethod, template string) string {
	name := normalizedMethod
	if normalizedMethod == nonStandardMethod {
		name = nonStandardMethodName
	}
	if template == "" {
		return name
	}
	return name + " " + template
}

func clientAttributes(span trace.Span, method, original string, u *url.URL, opts HTTPClientOptions) []attribute.KeyValue {
	attrs := []attribute.KeyValue{attribute.String(AttrHTTPRequestMethod, method)}
	recordsContent := RecordsContent(span)
	showsCallerChoices := recordsContent || !opts.HideDestination
	if original != "" && showsCallerChoices {
		attrs = append(attrs, attribute.String(AttrHTTPRequestMethodOriginal, original))
	}
	if u != nil && showsCallerChoices {
		attrs = append(attrs, destinationAttributes(u, opts.URLTemplate, recordsContent)...)
	}
	if opts.URLTemplate != "" {
		attrs = append(attrs, attribute.String(AttrURLTemplate, opts.URLTemplate))
	}
	if opts.ResendCount >= 1 {
		attrs = append(attrs, attribute.Int(AttrHTTPRequestResendCount, opts.ResendCount))
	}
	return attrs
}

func destinationAttributes(u *url.URL, template string, recordsContent bool) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	if host := u.Hostname(); host != "" {
		attrs = append(attrs, attribute.String(AttrServerAddress, host))
	}
	if port, ok := effectivePort(u); ok {
		attrs = append(attrs, attribute.Int(AttrServerPort, port))
	}
	return append(attrs, attribute.String(AttrURLFull, SanitizeURL(u, template, recordsContent)))
}

func effectivePort(u *url.URL) (int, bool) {
	if p := u.Port(); p != "" {
		port, err := strconv.Atoi(p)
		return port, err == nil
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return defaultHTTPSPort, true
	case "http":
		return defaultHTTPPort, true
	}
	return 0, false
}

func SanitizeURL(u *url.URL, template string, recordsContent bool) string {
	if u == nil {
		return ""
	}
	if recordsContent {
		clean := *u
		clean.User = nil
		clean.RawQuery = ""
		clean.ForceQuery = false
		clean.Fragment = ""
		clean.RawFragment = ""
		return clean.String()
	}
	origin := u.Scheme + "://" + u.Host
	if template == "" {
		return origin
	}
	if !strings.HasPrefix(template, "/") {
		template = "/" + template
	}
	return origin + template
}

func (s *HTTPClientSpan) Headers() map[string]string {
	if s == nil || s.suppress || !PropagatesTraceContext() {
		return nil
	}
	carrier := propagation.MapCarrier{}
	propagator().Inject(trace.ContextWithSpanContext(context.Background(), s.spanCtx), carrier)
	traceParent, ok := carrier[PropTraceParent]
	if !ok {
		return nil
	}
	return map[string]string{PropTraceParent: traceParent}
}

func (s *HTTPClientSpan) ApplyHeaders(h http.Header) {
	if h == nil {
		return
	}
	headers := s.Headers()
	if headers == nil {
		return
	}
	h.Del(PropTraceState)
	h.Set(PropTraceParent, headers[PropTraceParent])
}

func (s *HTTPClientSpan) SetProtocolVersion(proto string) {
	if s == nil {
		return
	}
	if version, ok := protocolVersions[proto]; ok {
		s.span.SetAttributes(attribute.String(AttrNetworkProtocolVersion, version))
	}
}

func (s *HTTPClientSpan) End(statusCode int, err error) {
	if s == nil {
		return
	}
	s.once.Do(func() {
		s.finish(statusCode, err)
	})
}

func (s *HTTPClientSpan) EndWithoutResponse(err error) {
	if s == nil || err == nil {
		return
	}
	s.once.Do(func() {
		errorType := ClassifyTransportError(err)
		if errorType == ErrorTypeOther {
			errorType = errorTypeConnection
		}
		s.fail(errorType, err)
	})
}

func (s *HTTPClientSpan) finish(statusCode int, err error) {
	if statusCode > 0 {
		s.span.SetAttributes(attribute.Int(AttrHTTPResponseStatusCode, statusCode))
	}
	switch {
	case statusCode >= statusCodeErrorFloor:
		s.fail(strconv.Itoa(statusCode), err)
	case err != nil:
		s.fail(ClassifyTransportError(err), err)
	default:
		s.span.End()
	}
}

func (s *HTTPClientSpan) fail(errorType string, err error) {
	defer s.span.End()
	s.span.SetAttributes(attribute.String(AttrErrorType, errorType))
	s.span.SetStatus(codes.Error, s.statusDescription(errorType, err))
}

func (s *HTTPClientSpan) statusDescription(errorType string, err error) string {
	if err == nil || !RecordsContent(s.span) {
		return errorType
	}
	return Truncate(logging.RedactURLQueries(logging.UnwrapURLError(err).Error()))
}

func ClassifyTransportError(err error) string {
	var timeoutErr interface{ Timeout() bool }
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var errno syscall.Errno
	switch {
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeoutErr) && timeoutErr.Timeout():
		return errorTypeTimeout
	case errors.Is(err, context.Canceled):
		return errorTypeCanceled
	case errors.As(err, &dnsErr):
		return errorTypeDNS
	case isTLSError(err):
		return errorTypeTLS
	case errors.As(err, &opErr), errors.As(err, &errno) && isConnectionErrno(errno):
		return errorTypeConnection
	}
	return ErrorTypeOther
}

func isTLSError(err error) bool {
	var recordHeader tls.RecordHeaderError
	var certVerify *tls.CertificateVerificationError
	var alert tls.AlertError
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certInvalid x509.CertificateInvalidError
	return errors.As(err, &recordHeader) ||
		errors.As(err, &certVerify) ||
		errors.As(err, &alert) ||
		errors.As(err, &unknownAuthority) ||
		errors.As(err, &hostname) ||
		errors.As(err, &certInvalid)
}

func isConnectionErrno(errno syscall.Errno) bool {
	switch errno {
	case syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.ECONNABORTED, syscall.EPIPE:
		return true
	}
	return false
}

type TransportOptions struct {
	SuppressPropagation bool
	HideDestination     bool
}

func Transport(base http.RoundTripper, opts TransportOptions) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &spanTransport{base: base, opts: opts}
}

type spanTransport struct {
	base http.RoundTripper
	opts TransportOptions
}

func (t *spanTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

func (t *spanTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, span := StartHTTPClientSpan(req.Context(), req.Method, req.URL, HTTPClientOptions{
		SuppressPropagation: t.opts.SuppressPropagation,
		HideDestination:     t.opts.HideDestination,
	})
	if span == nil {
		return t.base.RoundTrip(req)
	}
	if span.Headers() != nil {
		req = req.Clone(ctx)
		span.ApplyHeaders(req.Header)
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		span.End(0, err)
		return resp, err
	}
	span.SetProtocolVersion(resp.Proto)
	if resp.Body == nil || resp.Body == http.NoBody || resp.StatusCode == switchingProtocolStatus {
		span.End(resp.StatusCode, nil)
		return resp, nil
	}
	resp.Body = &spanBody{ReadCloser: resp.Body, span: span, statusCode: resp.StatusCode}
	return resp, nil
}

type spanBody struct {
	io.ReadCloser
	span       *HTTPClientSpan
	statusCode int
}

func (b *spanBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	switch {
	case errors.Is(err, io.EOF):
		b.span.End(b.statusCode, nil)
	case err != nil:
		b.span.End(b.statusCode, err)
	}
	return n, err
}

func (b *spanBody) Close() error {
	b.span.End(b.statusCode, nil)
	return b.ReadCloser.Close()
}
