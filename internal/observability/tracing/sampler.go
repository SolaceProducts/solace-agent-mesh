// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing

import (
	"encoding/binary"
	"fmt"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

const (
	randomBitsBelowUUIDVariant = 62
	belowUUIDVariantMask       = 1<<randomBitsBelowUUIDVariant - 1
)

func RatioSampler(ratio float64) sdktrace.Sampler {
	switch {
	case ratio >= 1:
		return sdktrace.AlwaysSample()
	case ratio <= 0:
		return sdktrace.NeverSample()
	}
	return ratioSampler{
		threshold: uint64(ratio * (1 << randomBitsBelowUUIDVariant)),
		desc:      fmt.Sprintf("SAMTraceIDRatio{%g}", ratio),
	}
}

type ratioSampler struct {
	threshold uint64
	desc      string
}

func (s ratioSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	decision := sdktrace.Drop
	if binary.BigEndian.Uint64(p.TraceID[8:16])&belowUUIDVariantMask < s.threshold {
		decision = sdktrace.RecordAndSample
	}
	return sdktrace.SamplingResult{
		Decision:   decision,
		Tracestate: trace.SpanContextFromContext(p.ParentContext).TraceState(),
	}
}

func (s ratioSampler) Description() string { return s.desc }
