// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

//go:build !nosolace

package broker

import (
	"fmt"
	"log/slog"
	"sync"

	"solace.dev/go/messaging/pkg/solace"
	"solace.dev/go/messaging/pkg/solace/message"
)

const (
	userPropertyTraceparent = "traceparent"
	userPropertyTracestate  = "tracestate"
)

type traceContextSetter interface {
	SetCreationTraceContext(traceID [16]byte, spanID [8]byte, sampled bool, traceState *string) bool
	SetTransportTraceContext(traceID [16]byte, spanID [8]byte, sampled bool, traceState *string) bool
}

type traceContextGetter interface {
	GetCreationTraceContext() (traceID [16]byte, spanID [8]byte, sampled bool, traceState string, ok bool)
	GetTransportTraceContext() (traceID [16]byte, spanID [8]byte, sampled bool, traceState string, ok bool)
}

type inboundTraceOptions struct {
	preferTransport  func() bool
	creationFallback bool
}

var traceContextUnsupportedOnce sync.Once

func buildTracedMessage(logger *slog.Logger, builder solace.OutboundMessageBuilder, msg *Message) (message.OutboundMessage, error) {
	out, err := builder.BuildWithByteArrayPayload(msg.Payload)
	if err != nil {
		return nil, fmt.Errorf(errBuildMessage, err)
	}
	applyOutboundTraceContext(logger, out, msg.UserProperties)
	return out, nil
}

func applyOutboundTraceContext(logger *slog.Logger, out any, props map[string]string) {
	tc, ok := parseTraceparent(props[userPropertyTraceparent])
	if !ok {
		return
	}
	setter, ok := out.(traceContextSetter)
	if !ok {
		traceContextUnsupportedOnce.Do(func() {
			logger.Warn("solace broker: outbound message does not support trace context; broker distributed tracing will not see this trace",
				"logger_name", logLoggerNameSolaceBroker)
		})
		return
	}
	var state *string
	if s := props[userPropertyTracestate]; s != "" {
		state = &s
	}
	setter.SetCreationTraceContext(tc.traceID, tc.spanID, tc.sampled, state)
	setter.SetTransportTraceContext(tc.traceID, tc.spanID, tc.sampled, state)
}

func applyInboundTraceContext(in any, props map[string]string, opts inboundTraceOptions) {
	getter, ok := in.(traceContextGetter)
	if !ok {
		return
	}
	if opts.preferTransport != nil && opts.preferTransport() {
		traceID, spanID, sampled, state, ok := getter.GetTransportTraceContext()
		if tc := (w3cTraceContext{traceID: traceID, spanID: spanID, sampled: sampled}); ok && !tc.isZero() && continuesTraceparent(tc, props[userPropertyTraceparent]) {
			setTraceProps(props, tc, state)
			return
		}
	}
	if opts.creationFallback && props[userPropertyTraceparent] == "" {
		traceID, spanID, sampled, state, ok := getter.GetCreationTraceContext()
		if tc := (w3cTraceContext{traceID: traceID, spanID: spanID, sampled: sampled}); ok && !tc.isZero() {
			setTraceProps(props, tc, state)
		}
	}
}

func continuesTraceparent(transport w3cTraceContext, traceparent string) bool {
	current, ok := parseTraceparent(traceparent)
	return ok && current.traceID == transport.traceID
}

func setTraceProps(props map[string]string, tc w3cTraceContext, state string) {
	props[userPropertyTraceparent] = tc.format()
	if state != "" {
		props[userPropertyTracestate] = state
		return
	}
	delete(props, userPropertyTracestate)
}
