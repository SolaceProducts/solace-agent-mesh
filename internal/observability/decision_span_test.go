// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package observability

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
)

type ctxRecordingEvaluator struct {
	res decision.Result
	err error
	ctx context.Context
}

func (s *ctxRecordingEvaluator) Evaluate(ctx context.Context, _ decision.Request) (decision.Result, error) {
	s.ctx = ctx
	return s.res, s.err
}

func decisionRequest() decision.Request {
	return decision.Request{
		Model: "jev-1",
		Questions: []decision.Question{
			{Key: "q1", Type: decision.TypeBoolean, Instructions: "Is the claim supported?"},
			{Key: "q2", Type: decision.TypeBoolean, Instructions: "Is it recent?"},
		},
	}
}

func decisionResult() decision.Result {
	return decision.Result{
		Usage: decision.Usage{InputTokens: 42, OutputTokens: 7},
		Answers: map[string]decision.Answer{
			"q1": {Type: decision.TypeBoolean, Probability: 0.9},
		},
	}
}

func requireStrAttr(t *testing.T, a map[string]attribute.Value, key, want string) {
	t.Helper()
	if got := a[key].AsString(); got != want {
		t.Fatalf("attribute %q = %q, want %q", key, got, want)
	}
}

func requireIntAttr(t *testing.T, a map[string]attribute.Value, key string, want int64) {
	t.Helper()
	if got := a[key].AsInt64(); got != want {
		t.Fatalf("attribute %q = %d, want %d", key, got, want)
	}
}

func requireAttrContains(t *testing.T, a map[string]attribute.Value, key, substr string) {
	t.Helper()
	if got := a[key].AsString(); !strings.Contains(got, substr) {
		t.Fatalf("attribute %q = %q, want it to contain %q", key, got, substr)
	}
}

func requireNoAttr(t *testing.T, a map[string]attribute.Value, key string) {
	t.Helper()
	if v, ok := a[key]; ok {
		t.Fatalf("attribute %q = %v, want it absent", key, v)
	}
}

func TestInstrumentedEvaluator_NoSpanWithoutParent(t *testing.T) {
	exp := tracingtest.Install(t)
	inner := &ctxRecordingEvaluator{res: decisionResult()}

	_, err := NewInstrumentedEvaluator(inner, "bound", "c", NewRecordingMetrics()).Evaluate(t.Context(), decisionRequest())

	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}
	if spans := exp.GetSpans(); len(spans) != 0 {
		t.Fatalf("exported spans = %+v, want none", spans)
	}
	if oteltrace.SpanContextFromContext(inner.ctx).IsValid() {
		t.Fatalf("inner evaluator received a valid span context, want none")
	}
}

func TestInstrumentedEvaluator_ChatSpanUnderParent(t *testing.T) {
	exp := tracingtest.Install(t)
	parent, parentSpan := tracing.Tracer().Start(t.Context(), "parent")
	inner := &ctxRecordingEvaluator{res: decisionResult()}

	_, err := NewInstrumentedEvaluator(inner, "bound", "c", NewRecordingMetrics()).Evaluate(parent, decisionRequest())
	parentSpan.End()

	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}
	chat := false
	var chatSpanID oteltrace.SpanID
	for _, s := range exp.GetSpans() {
		if s.Name != "chat jev-1" {
			continue
		}
		chat = true
		chatSpanID = s.SpanContext.SpanID()
		if got, want := s.Parent.SpanID(), parentSpan.SpanContext().SpanID(); got != want {
			t.Fatalf("chat span parent = %v, want %v", got, want)
		}
		if got, want := s.SpanKind, oteltrace.SpanKindClient; got != want {
			t.Fatalf("chat span kind = %v, want %v", got, want)
		}
		a := spanAttrs(s)
		requireStrAttr(t, a, "gen_ai.operation.name", "chat")
		requireStrAttr(t, a, "gen_ai.request.model", "jev-1")
		requireIntAttr(t, a, "gen_ai.usage.input_tokens", 42)
		requireIntAttr(t, a, "gen_ai.usage.output_tokens", 7)
		requireIntAttr(t, a, "gen_ai.usage.total_tokens", 49)
		requireAttrContains(t, a, "input.value", "Is the claim supported?")
		requireAttrContains(t, a, "input.value", "Is it recent?")
		requireAttrContains(t, a, "output.value", "q1")
		if got, want := s.Status.Code, codes.Unset; got != want {
			t.Fatalf("chat span status code = %v, want %v", got, want)
		}
	}
	if !chat {
		t.Fatalf("no chat span: %+v", exp.GetSpans())
	}
	if spans := exp.GetSpans(); len(spans) != 2 {
		t.Fatalf("len(spans) = %d, want 2: %+v", len(spans), spans)
	}
	if got := oteltrace.SpanContextFromContext(inner.ctx).SpanID(); got != chatSpanID {
		t.Fatalf("inner evaluator span = %v, want the chat span %v", got, chatSpanID)
	}
}

func TestInstrumentedEvaluator_SpanModelFallsBackToBoundModel(t *testing.T) {
	exp := tracingtest.Install(t)
	req := decisionRequest()
	req.Model = ""

	_, err := NewInstrumentedEvaluator(&ctxRecordingEvaluator{}, "bound", "c", NewRecordingMetrics()).Evaluate(parentCtx(t), req)

	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}
	var names []string
	for _, s := range exp.GetSpans() {
		names = append(names, s.Name)
	}
	if !slices.Contains(names, "chat bound") {
		t.Fatalf("span names = %q, want one named %q", names, "chat bound")
	}
}

func TestInstrumentedEvaluator_CaptureOffRecordsNoContent(t *testing.T) {
	exp := tracingtest.Install(t)
	tracing.SetContentCapture(false, 0)

	_, err := NewInstrumentedEvaluator(&ctxRecordingEvaluator{res: decisionResult()}, "bound", "c", NewRecordingMetrics()).
		Evaluate(parentCtx(t), decisionRequest())

	if err != nil {
		t.Fatalf("Evaluate() error = %v, want nil", err)
	}
	for _, s := range exp.GetSpans() {
		if s.Name != "chat jev-1" {
			continue
		}
		a := spanAttrs(s)
		requireNoAttr(t, a, "input.value")
		requireNoAttr(t, a, "output.value")
		requireIntAttr(t, a, "gen_ai.usage.input_tokens", 42)
	}
}

func TestInstrumentedEvaluator_ErrorStatus(t *testing.T) {
	const secret = "api key sk-123 rejected: unauthorized"
	tests := []struct {
		name        string
		capture     bool
		wantDesc    string
		wantRecords bool
	}{
		{"capture on", true, secret, true},
		{"capture off", false, "auth_error", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			if !tc.capture {
				tracing.SetContentCapture(false, 0)
			}

			_, err := NewInstrumentedEvaluator(&ctxRecordingEvaluator{err: errors.New(secret)}, "bound", "c", NewRecordingMetrics()).
				Evaluate(parentCtx(t), decisionRequest())

			if err == nil {
				t.Fatalf("Evaluate() error = nil, want an error")
			}
			found := false
			for _, s := range exp.GetSpans() {
				if s.Name != "chat jev-1" {
					continue
				}
				found = true
				if got, want := s.Status.Code, codes.Error; got != want {
					t.Fatalf("status code = %v, want %v", got, want)
				}
				if got := s.Status.Description; got != tc.wantDesc {
					t.Fatalf("status description = %q, want %q", got, tc.wantDesc)
				}
				requireStrAttr(t, spanAttrs(s), "error.type", "auth_error")
				if got := len(s.Events) > 0; got != tc.wantRecords {
					t.Fatalf("span has events = %v, want %v", got, tc.wantRecords)
				}
				if !tc.capture {
					for _, kv := range s.Attributes {
						if strings.Contains(kv.Value.String(), "sk-123") {
							t.Fatalf("secret leaked in %s", kv.Key)
						}
					}
				}
			}
			if !found {
				t.Fatalf("no chat span exported")
			}
		})
	}
}

func TestInstrumentedEvaluator_CancelAndTimeoutNameTheChatSpanErrorType(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"canceled", context.Canceled, "canceled"},
		{"wrapped canceled", fmt.Errorf("evaluate: %w", context.Canceled), "canceled"},
		{"deadline exceeded", context.DeadlineExceeded, "timeout"},
		{"auth failure", errors.New("unauthorized"), "auth_error"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			exp := tracingtest.Install(t)

			_, err := NewInstrumentedEvaluator(&ctxRecordingEvaluator{err: tc.err}, "bound", "c", NewRecordingMetrics()).
				Evaluate(parentCtx(t), decisionRequest())

			if err == nil {
				t.Fatalf("Evaluate() error = nil, want an error")
			}
			for _, s := range exp.GetSpans() {
				if s.Name == "chat jev-1" {
					requireStrAttr(t, spanAttrs(s), "error.type", tc.want)
					return
				}
			}
			t.Fatalf("no chat span exported")
		})
	}
}

type panickingEvaluator struct{}

func (panickingEvaluator) Evaluate(context.Context, decision.Request) (decision.Result, error) {
	panic("provider client blew up")
}

func TestInstrumentedEvaluator_APanicEndsTheChatSpanInError(t *testing.T) {
	exp := tracingtest.Install(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatalf("Evaluate() did not panic, want it to propagate the evaluator's panic")
			}
		}()
		_, _ = NewInstrumentedEvaluator(panickingEvaluator{}, "bound", "c", NewRecordingMetrics()).
			Evaluate(parentCtx(t), decisionRequest())
	}()
	found := false
	for _, s := range exp.GetSpans() {
		if s.Name == "chat jev-1" {
			found = true
			if got, want := s.Status.Code, codes.Error; got != want {
				t.Fatalf("status code = %v, want %v", got, want)
			}
		}
	}
	if !found {
		t.Fatalf("no chat span exported after the evaluator panicked")
	}
}
