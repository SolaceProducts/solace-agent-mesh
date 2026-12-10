// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"errors"
	"slices"
	"strconv"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

type InstrumentedLLMClient struct {
	inner    llm.Client
	model    string
	provider string
	metrics  runtime.Metrics
}

func NewInstrumentedLLMClient(inner llm.Client, model string, metrics ...runtime.Metrics) *InstrumentedLLMClient {
	c := &InstrumentedLLMClient{inner: inner, model: model}
	if len(metrics) > 0 {
		c.metrics = metrics[0]
	}
	return c
}

func (c *InstrumentedLLMClient) WithProvider(provider string) *InstrumentedLLMClient {
	c.provider = provider
	return c
}

func (c *InstrumentedLLMClient) providerFor(req *llm.ChatRequest) string {
	if req.ModelOverride != nil && req.ModelOverride.Provider != "" {
		return req.ModelOverride.Provider
	}
	return c.provider
}

func (c *InstrumentedLLMClient) Shutdown() {
	if sd, ok := c.inner.(interface{ Shutdown() }); ok {
		sd.Shutdown()
	}
}

func (c *InstrumentedLLMClient) mp() runtime.Metrics {
	if c.metrics != nil {
		return c.metrics
	}
	return runtime.MetricProvider()
}

func (c *InstrumentedLLMClient) ChatCompletion(ctx context.Context, req *llm.ChatRequest) (resp *llm.ChatResponse, err error) {
	model := req.EffectiveModel(c.model)
	defer NewGenAIMonitor(c.mp(), model).Stop(&err)

	ctx, span := startLLMSpan(ctx, req, model, c.providerFor(req))
	defer func() {
		setLLMResponseAttributes(span, resp)
		setOutputMessageAttributes(span, resp)
		endLLMSpan(span, err)
	}()

	resp, err = c.inner.ChatCompletion(ctx, req)
	if resp != nil && resp.Usage != nil {
		c.recordTokenUsage(model, req.Observability, *resp.Usage)
	}
	return resp, err
}

func (c *InstrumentedLLMClient) ChatCompletionStream(ctx context.Context, req *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	model := req.EffectiveModel(c.model)
	durationMonitor := NewGenAIMonitor(c.mp(), model)
	ttftMonitor := NewGenAITTFTMonitor(c.mp(), model)

	ctx, span := startLLMSpan(ctx, req, model, c.providerFor(req))
	stream, err := c.inner.ChatCompletionStream(ctx, req)
	if err != nil {
		durationMonitor.Stop(&err)
		endLLMSpan(span, err)
		return nil, err
	}

	out := make(chan llm.StreamChunk, 16)
	go func() {
		var streamErr error
		var lastUsage *llm.Usage
		acc := newStreamAccumulator(tracing.RecordsContent(span))
		defer close(out)
		defer durationMonitor.Stop(&streamErr)
		defer func() {
			if lastUsage != nil {
				c.recordTokenUsage(model, req.Observability, *lastUsage)
			}
		}()
		defer func() {
			resp := acc.response()
			setLLMResponseAttributes(span, resp)
			setOutputMessageAttributes(span, resp)
			markStreamCancelled(ctx, span)
			endLLMSpan(span, streamErr)
		}()

		firstToken := true

		for chunk := range stream {
			if firstToken && chunk.Err == nil {
				firstToken = false
				ttftMonitor.Stop(nil)
			}
			if chunk.Err != nil {
				streamErr = chunk.Err
			}
			if chunk.Usage != nil && hasBucketedTokens(*chunk.Usage) {
				lastUsage = chunk.Usage
			}
			acc.add(chunk)

			select {
			case out <- chunk:
			case <-ctx.Done():
				streamErr = ctx.Err()
				return
			}
		}
	}()

	return out, nil
}

func startLLMSpan(ctx context.Context, req *llm.ChatRequest, model, provider string) (context.Context, trace.Span) {
	if !trace.SpanContextFromContext(ctx).IsValid() {
		return ctx, trace.SpanFromContext(ctx)
	}
	attrs := []attribute.KeyValue{
		attribute.String(tracing.AttrGenAIOperationName, tracing.OperationChat),
		attribute.String(tracing.AttrGenAIRequestModel, model),
	}
	if name := genAIProviderName(provider); name != "" {
		attrs = append(attrs, attribute.String(tracing.AttrGenAIProviderName, name))
	}
	if sp := req.Spend; sp != nil {
		ctx = tracing.WithMetadata(ctx, missingMetadata(tracing.MetadataFrom(ctx), sp))
		attrs = appendNonEmpty(attrs,
			tracing.AttrSAMTaskID, sp.TaskID,
			tracing.AttrSAMAgent, sp.AgentName,
			tracing.AttrSAMTraceID, sp.TraceID,
		)
	}
	ctx, span := tracing.Tracer().Start(ctx, tracing.OperationChat+" "+model,
		trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
	setInputMessageAttributes(span, req.Messages)
	return ctx, span
}

func missingMetadata(existing tracing.Metadata, sp *llm.SpendAttribution) tracing.Metadata {
	var m tracing.Metadata
	if existing.ThreadID == "" {
		m.ThreadID = sp.SessionID
	}
	if existing.UserID == "" {
		m.UserID = sp.UserID
	}
	if existing.AgentName == "" {
		m.AgentName = sp.AgentName
	}
	if existing.TaskID == "" {
		m.TaskID = sp.TaskID
	}
	if existing.SAMTraceID == "" {
		m.SAMTraceID = sp.TraceID
	}
	return m
}

func appendNonEmpty(attrs []attribute.KeyValue, kv ...string) []attribute.KeyValue {
	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			attrs = append(attrs, attribute.String(kv[i], kv[i+1]))
		}
	}
	return attrs
}

func setLLMResponseAttributes(span trace.Span, resp *llm.ChatResponse) {
	if resp == nil {
		return
	}
	if resp.Model != "" {
		span.SetAttributes(attribute.String("gen_ai.response.model", resp.Model))
	}
	if resp.FinishReason != "" {
		span.SetAttributes(attribute.StringSlice("gen_ai.response.finish_reasons", []string{resp.FinishReason}))
	}
	if resp.Usage != nil {
		setLLMUsageAttributes(span, *resp.Usage)
	}
}

func setLLMUsageAttributes(span trace.Span, u llm.Usage) {
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	b := u.Buckets()
	span.SetAttributes(
		attribute.Int("gen_ai.usage.input_tokens", u.PromptTokens),
		attribute.Int("gen_ai.usage.output_tokens", u.CompletionTokens),
		attribute.Int("gen_ai.usage.total_tokens", total),
	)
	if b.CacheRead > 0 {
		span.SetAttributes(attribute.Int("gen_ai.usage.cache_read.input_tokens", b.CacheRead))
	}
	if b.CacheWrite > 0 {
		span.SetAttributes(
			attribute.Int("gen_ai.usage.cache_write.input_tokens", b.CacheWrite),
			attribute.Int("gen_ai.usage.cache_creation.input_tokens", b.CacheWrite),
		)
	}
}

func markStreamCancelled(ctx context.Context, span trace.Span) {
	if ctx.Err() != nil {
		span.SetAttributes(attribute.Bool(tracing.AttrSAMLLMCancelled, true))
	}
}

func chatErrorType(err error) string {
	var llmErr *llm.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.As(err, &llmErr) && llmErr.IsRateLimited():
		return "rate_limited"
	case errors.As(err, &llmErr) && llmErr.StatusCode > 0:
		return "http_" + strconv.Itoa(llmErr.StatusCode)
	}
	return "_OTHER"
}

func endLLMSpan(span trace.Span, err error) {
	if err != nil {
		tracing.RecordError(span, err)
		tracing.SetError(span, chatErrorType(err), err.Error())
	}
	span.End()
}

const (
	tokenTypeInput      = "input"
	tokenTypeCacheRead  = "cache_read"
	tokenTypeCacheWrite = "cache_write"
	tokenTypeOutput     = "output"
)

type tokenBucket struct {
	tokenType string
	count     int
}

func tokenBuckets(usage llm.Usage) []tokenBucket {
	b := usage.Buckets()
	return []tokenBucket{
		{tokenTypeInput, b.Input},
		{tokenTypeCacheRead, b.CacheRead},
		{tokenTypeCacheWrite, b.CacheWrite},
		{tokenTypeOutput, b.Output},
	}
}

func hasBucketedTokens(usage llm.Usage) bool {
	return slices.ContainsFunc(tokenBuckets(usage), func(b tokenBucket) bool { return b.count > 0 })
}

func (c *InstrumentedLLMClient) recordTokenUsage(model string, obs llm.ObservabilityContext, usage llm.Usage) {
	recordTokenBuckets(c.mp(), model, obs.ComponentName, obs.OwnerID, tokenBuckets(usage))
}

func recordTokenBuckets(m runtime.Metrics, model, component, owner string, buckets []tokenBucket) {
	for _, bucket := range buckets {
		if bucket.count <= 0 {
			continue
		}
		m.Counter("gen_ai.tokens.used", int64(bucket.count),
			"gen_ai.request.model", model,
			"gen_ai.token.type", bucket.tokenType,
			"component.name", component,
			"owner.id", owner,
		)
	}
}
