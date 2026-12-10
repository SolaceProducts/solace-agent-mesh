// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tracing_test

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/baggage"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
)

func newTestProvider(t *testing.T) (*tracetest.InMemoryExporter, trace.Tracer) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithIDGenerator(tracing.NewIDGenerator()),
		sdktrace.WithSpanProcessor(tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(exp), true)),
	)
	t.Cleanup(tracing.Install(tp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return exp, tracing.Tracer()
}

func attrMap(s tracetest.SpanStub) map[string]string {
	out := map[string]string{}
	for _, kv := range s.Attributes {
		out[string(kv.Key)] = kv.Value.String()
	}
	return out
}

func spanByName(t *testing.T, exp *tracetest.InMemoryExporter, name string) tracetest.SpanStub {
	t.Helper()
	for _, s := range exp.GetSpans() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("span %q not found in %v", name, exp.GetSpans())
	return tracetest.SpanStub{}
}

func TestInjectExtractRoundTrip(t *testing.T) {
	_, tr := newTestProvider(t)
	ctx, span := tr.Start(context.Background(), "producer")
	defer span.End()

	props := map[string]string{}
	tracing.Inject(ctx, props)

	if props[tracing.PropTraceParent] == "" {
		t.Fatalf("traceparent not injected: %v", props)
	}
	remote := trace.SpanContextFromContext(tracing.Extract(context.Background(), props))
	if !remote.IsRemote() {
		t.Error("extracted span context should be marked remote")
	}
	if remote.TraceID() != span.SpanContext().TraceID() || remote.SpanID() != span.SpanContext().SpanID() {
		t.Errorf("round trip mismatch: got %s/%s want %s/%s",
			remote.TraceID(), remote.SpanID(), span.SpanContext().TraceID(), span.SpanContext().SpanID())
	}
}

func TestInjectDropsStaleTraceState(t *testing.T) {
	_, tr := newTestProvider(t)
	ctx, span := tr.Start(context.Background(), "publish")
	defer span.End()

	props := map[string]string{tracing.PropTraceState: "vendor=stale"}
	tracing.Inject(ctx, props)
	if props[tracing.PropTraceParent] == "" {
		t.Fatal("traceparent not injected")
	}
	if got, ok := props[tracing.PropTraceState]; ok {
		t.Errorf("stale tracestate survived: %q", got)
	}
}

func TestInjectNoSpanLeavesPropsUntouched(t *testing.T) {
	newTestProvider(t)
	const existing = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	props := map[string]string{tracing.PropTraceParent: existing}

	tracing.Inject(context.Background(), props)

	if props[tracing.PropTraceParent] != existing {
		t.Errorf("traceparent overwritten: %q", props[tracing.PropTraceParent])
	}
	tracing.Inject(context.Background(), nil)
}

func TestExtractNoTraceparentIsNoop(t *testing.T) {
	newTestProvider(t)
	ctx := tracing.Extract(context.Background(), map[string]string{"other": "x"})
	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Error("expected no span context")
	}
}

func TestExtractTraceParent(t *testing.T) {
	newTestProvider(t)
	const tp = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	ctx := tracing.ExtractTraceParent(context.Background(), tp, "vendor=x")
	sc := trace.SpanContextFromContext(ctx)
	if sc.TraceID().String() != "0af7651916cd43dd8448eb211c80319c" {
		t.Errorf("trace id: %s", sc.TraceID())
	}
	if sc.TraceState().String() != "vendor=x" {
		t.Errorf("trace state: %q", sc.TraceState().String())
	}
	if trace.SpanContextFromContext(tracing.ExtractTraceParent(context.Background(), "", "")).IsValid() {
		t.Error("empty traceparent must be a no-op")
	}
}

func TestRootSpanUsesSAMTraceID(t *testing.T) {
	exp, tr := newTestProvider(t)
	samID := uuid.Must(uuid.NewV7())

	ctx := tracing.WithSAMTraceID(context.Background(), samID.String())
	ctx, root := tr.Start(ctx, "root")
	_, child := tr.Start(ctx, "child")
	child.End()
	root.End()

	if got := root.SpanContext().TraceID(); got != trace.TraceID(samID) {
		t.Errorf("root trace id = %s, want %s", got, hexNoDash(samID))
	}
	if got := child.SpanContext().TraceID(); got != trace.TraceID(samID) {
		t.Errorf("child trace id = %s, want %s", got, hexNoDash(samID))
	}
	if spanByName(t, exp, "child").Parent.SpanID() != root.SpanContext().SpanID() {
		t.Error("child should be parented to root")
	}
}

func TestRootSpanRandomWithoutSAMTraceID(t *testing.T) {
	_, tr := newTestProvider(t)
	_, a := tr.Start(context.Background(), "a")
	_, b := tr.Start(context.Background(), "b")
	a.End()
	b.End()
	if !a.SpanContext().TraceID().IsValid() || a.SpanContext().TraceID() == b.SpanContext().TraceID() {
		t.Error("expected distinct valid random trace ids")
	}
}

func TestWithSAMTraceIDIgnoresInvalid(t *testing.T) {
	_, tr := newTestProvider(t)
	ctx := tracing.WithSAMTraceID(context.Background(), "not-a-uuid")
	_, s := tr.Start(ctx, "x")
	s.End()
	if !s.SpanContext().TraceID().IsValid() {
		t.Error("expected a valid random trace id")
	}
}

func TestMetadataStampedOnParentAndChild(t *testing.T) {
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	tracing.SetContentCapture(true, 0)
	exp, tr := newTestProvider(t)
	ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{
		ThreadID: "ctx-1", UserID: "alice", AgentName: "orchestrator", TaskID: "task-1", SAMTraceID: "sam-1",
	})
	ctx, parent := tr.Start(ctx, "parent")
	_, child := tr.Start(ctx, "child")
	child.End()
	parent.End()

	for _, name := range []string{"parent", "child"} {
		got := attrMap(spanByName(t, exp, name))
		want := map[string]string{
			"langsmith.metadata.thread_id":    "ctx-1",
			"langsmith.metadata.user_id":      "alice",
			"langsmith.metadata.agent_name":   "orchestrator",
			"langsmith.metadata.task_id":      "task-1",
			"langsmith.metadata.sam_trace_id": "sam-1",
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: %s = %q, want %q", name, k, got[k], v)
			}
		}
	}
}

func TestLangSmithProcessorDerivesTheSpanKindFromTheGenAIOperation(t *testing.T) {
	exp, tr := newTestProvider(t)
	cases := map[string]string{
		tracing.OperationChat:        tracing.KindLLM,
		tracing.OperationExecuteTool: tracing.KindTool,
		tracing.OperationInvokeAgent: tracing.KindChain,
		"":                           tracing.KindChain,
	}
	for op, want := range cases {
		var opts []trace.SpanStartOption
		if op != "" {
			opts = append(opts, trace.WithAttributes(attribute.String(tracing.AttrGenAIOperationName, op)))
		}
		_, s := tr.Start(context.Background(), "op-"+op, opts...)
		s.End()
		if got := attrMap(spanByName(t, exp, "op-"+op))[tracing.AttrLSSpanKind]; got != want {
			t.Errorf("operation %q: %s = %q, want %q", op, tracing.AttrLSSpanKind, got, want)
		}
	}
}

func newProviderWithoutLangSmith(t *testing.T) (*tracetest.InMemoryExporter, trace.Tracer) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(tracing.NewMetadataProcessor(sdktrace.NewSimpleSpanProcessor(exp), false)),
	)
	t.Cleanup(tracing.Install(tp))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	return exp, tracing.Tracer()
}

func TestMetadataBecomesVendorNeutralAttributesWithLangSmithOff(t *testing.T) {
	t.Cleanup(func() { tracing.SetUserIDMode(tracing.UserIDModeRaw, nil) })
	tracing.SetUserIDMode(tracing.UserIDModeHashed, []byte(testUserIDSalt))
	exp, tr := newProviderWithoutLangSmith(t)
	ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{
		ThreadID: "ctx-1", UserID: testUserID, AgentName: "orchestrator", TaskID: "task-1", SAMTraceID: "sam-1",
	})
	_, s := tr.Start(ctx, "child", trace.WithAttributes(attribute.String(tracing.AttrGenAIOperationName, tracing.OperationChat)))
	s.End()

	got := attrMap(spanByName(t, exp, "child"))
	want := map[string]string{
		tracing.AttrGenAIConversationID: "ctx-1",
		tracing.AttrUserID:              testUserIDHashed,
		tracing.AttrGenAIAgentName:      "orchestrator",
		tracing.AttrSAMTaskID:           "task-1",
		tracing.AttrSAMTraceID:          "sam-1",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for k := range got {
		if strings.HasPrefix(k, "langsmith.") {
			t.Errorf("unexpected %s with LangSmith attributes off", k)
		}
	}
}

func TestMetadataKeepsAttributesTheSpanAlreadyHas(t *testing.T) {
	exp, tr := newTestProvider(t)
	ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{TaskID: "from-context"})
	ctx = tracing.WithMetadata(ctx, tracing.Metadata{AgentName: "From Context"})
	_, s := tr.Start(ctx, "explicit", trace.WithAttributes(
		attribute.String(tracing.AttrSAMTaskID, "from-span"),
		attribute.String(tracing.AttrGenAIAgentName, "From Span"),
	))
	s.End()

	span := spanByName(t, exp, "explicit")
	for key, want := range map[attribute.Key]string{
		tracing.AttrSAMTaskID:      "from-span",
		tracing.AttrGenAIAgentName: "From Span",
	} {
		var values []string
		for _, kv := range span.Attributes {
			if kv.Key == key {
				values = append(values, kv.Value.AsString())
			}
		}
		if len(values) != 1 || values[0] != want {
			t.Errorf("%s values = %v, want only the span's own [%s]", key, values, want)
		}
	}
}

func TestMetadataUserIDOnlyWithContentCapture(t *testing.T) {
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	for _, capture := range []bool{true, false} {
		tracing.SetContentCapture(capture, 0)
		exp, tr := newTestProvider(t)
		ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{ThreadID: "ctx-1", UserID: "alice@example.com"})
		_, s := tr.Start(ctx, "span")
		s.End()

		got := attrMap(spanByName(t, exp, "span"))
		userID, present := got["langsmith.metadata.user_id"]
		if capture && userID != "alice@example.com" {
			t.Errorf("capture on: user_id = %q, want it stamped", userID)
		}
		if !capture && present {
			t.Errorf("capture off: user_id = %q, want it absent", userID)
		}
		if got["langsmith.metadata.thread_id"] != "ctx-1" {
			t.Errorf("capture=%v: thread_id must not depend on content capture: %v", capture, got)
		}
	}
}

func TestMetadataSkipsEmptyFields(t *testing.T) {
	exp, tr := newTestProvider(t)
	ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{ThreadID: "ctx-1"})
	_, s := tr.Start(ctx, "only-thread")
	s.End()

	got := attrMap(spanByName(t, exp, "only-thread"))
	if got["langsmith.metadata.thread_id"] != "ctx-1" {
		t.Errorf("thread_id missing: %v", got)
	}
	for k := range got {
		if strings.HasPrefix(k, tracing.AttrLSMetaPrefix) && k != "langsmith.metadata.thread_id" {
			t.Errorf("unexpected empty-field attribute %s", k)
		}
	}
}

func TestWithMetadataMergeSemantics(t *testing.T) {
	ctx := tracing.WithMetadata(context.Background(), tracing.Metadata{ThreadID: "t1", UserID: "u1", AgentName: "a1"})
	ctx = tracing.WithMetadata(ctx, tracing.Metadata{AgentName: "a2", TaskID: "task-2"})

	got := tracing.MetadataFrom(ctx)
	want := tracing.Metadata{ThreadID: "t1", UserID: "u1", AgentName: "a2", TaskID: "task-2"}
	if got != want {
		t.Errorf("merged = %+v, want %+v", got, want)
	}
	if (tracing.MetadataFrom(context.Background()) != tracing.Metadata{}) {
		t.Error("empty ctx should yield zero Metadata")
	}
}

func TestTruncate(t *testing.T) {
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })

	tracing.SetContentCapture(true, 10)
	if !tracing.CaptureContent() {
		t.Fatal("CaptureContent should be true")
	}
	if got := tracing.Truncate("short"); got != "short" {
		t.Errorf("short string changed: %q", got)
	}
	if got := tracing.Truncate("0123456789"); got != "0123456789" {
		t.Errorf("string at limit changed: %q", got)
	}
	if got := tracing.Truncate("0123456789ABC"); got != "0123456789…[truncated]" {
		t.Errorf("got %q", got)
	}
	if got := tracing.Truncate("aééééééé"); got != "aéééé…[truncated]" {
		t.Errorf("rune boundary: got %q", got)
	}

	tracing.SetContentCapture(false, 0)
	if tracing.CaptureContent() {
		t.Error("CaptureContent should be false")
	}
	long := strings.Repeat("x", 40000)
	if got := tracing.Truncate(long); len(got) != 32768+len("…[truncated]") {
		t.Errorf("default limit not applied: len=%d", len(got))
	}
}

func TestTruncateReplacesInvalidUTF8(t *testing.T) {
	t.Cleanup(func() { tracing.SetContentCapture(false, 0) })
	tracing.SetContentCapture(true, 10)

	if got := tracing.Truncate("ok\xff\xfe"); got != "ok\uFFFD" {
		t.Errorf("short invalid string: got %q", got)
	}
	got := tracing.Truncate("ab\xffcdefghijklmnop")
	if !utf8.ValidString(got) {
		t.Errorf("long invalid string left invalid UTF-8 in the kept prefix: %q", got)
	}
	if want := "ab\uFFFDcdefg…[truncated]"; got != want {
		t.Errorf("long invalid string: got %q, want %q", got, want)
	}
}

func TestInstallRestoresPreviousProvider(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sdktrace.NewSimpleSpanProcessor(exp)))
	restore := tracing.Install(tp)

	_, s := tracing.Tracer().Start(context.Background(), "installed")
	s.End()
	if len(exp.GetSpans()) != 1 {
		t.Fatalf("installed provider recorded %d spans, want 1", len(exp.GetSpans()))
	}

	restore()
	_, s = tracing.Tracer().Start(context.Background(), "restored")
	s.End()
	if len(exp.GetSpans()) != 1 {
		t.Errorf("restored provider still recorded spans: %d", len(exp.GetSpans()))
	}
	if s.SpanContext().IsValid() {
		t.Error("the default provider must be a no-op")
	}
}

func TestDefaultPropagatorRelaysNothing(t *testing.T) {
	const existing = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	props := map[string]string{tracing.PropTraceParent: existing, "baggage": "k=v"}
	ctx := tracing.Extract(context.Background(), props)
	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Error("default propagator must not extract a remote span context")
	}
}

func TestInstalledPropagatorIgnoresBaggage(t *testing.T) {
	newTestProvider(t)
	ctx := tracing.Extract(context.Background(), map[string]string{
		tracing.PropTraceParent: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
		"baggage":               "k=v",
	})
	if !trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("traceparent should be extracted")
	}
	if got := baggage.FromContext(ctx).Len(); got != 0 {
		t.Errorf("baggage extracted: %d members", got)
	}
}

func TestAttributeKeysMatchContract(t *testing.T) {
	cases := map[string]string{
		tracing.AttrLSSpanKind:   "langsmith.span.kind",
		tracing.AttrLSMetaPrefix: "langsmith.metadata.",
		tracing.AttrInputValue:   "input.value",
		tracing.AttrOutputValue:  "output.value",
		tracing.AttrSAMTraceID:   "sam.trace_id",
		tracing.AttrSAMTaskID:    "sam.task_id",
		tracing.AttrSAMAgent:     "sam.agent_name",
		tracing.AttrSAMPaused:    "sam.turn.paused",

		tracing.AttrSAMTurnResumed:           "sam.turn.resumed",
		tracing.AttrSAMTurnCancelled:         "sam.turn.cancelled",
		tracing.AttrSAMTurnHandedOff:         "sam.turn.handed_off",
		tracing.AttrSAMTurnDroppedRedelivery: "sam.turn.dropped_redelivery",
		tracing.AttrSAMToolPendingAuth:       "sam.tool.pending_auth",
		tracing.AttrSAMLLMCancelled:          "sam.llm.cancelled",
		tracing.AttrSAMRequestForgotten:      "sam.request.forgotten",
		tracing.AttrErrorType:                "error.type",
		tracing.AttrSAMToolKind:              "sam.tool.kind",
		tracing.AttrSAMToolCategory:          "sam.tool.category",
		tracing.AttrSAMWorkflowID:            "sam.workflow.id",
		tracing.AttrSAMWorkflowNodeID:        "sam.workflow.node_id",
		tracing.AttrUserID:                   "user.id",

		tracing.AttrGenAIOperationName:  "gen_ai.operation.name",
		tracing.AttrGenAIProviderName:   "gen_ai.provider.name",
		tracing.AttrGenAIRequestModel:   "gen_ai.request.model",
		tracing.AttrGenAIConversationID: "gen_ai.conversation.id",
		tracing.AttrGenAIAgentID:        "gen_ai.agent.id",
		tracing.AttrGenAIAgentName:      "gen_ai.agent.name",
		tracing.AttrGenAIAgentVersion:   "gen_ai.agent.version",
		tracing.AttrGenAIWorkflowName:   "gen_ai.workflow.name",
		tracing.AttrGenAIToolName:       "gen_ai.tool.name",
		tracing.AttrGenAIToolType:       "gen_ai.tool.type",
		tracing.AttrGenAIToolCallID:     "gen_ai.tool.call.id",
	}
	for got, want := range cases {
		if got != want {
			t.Errorf("key %q, want %q", got, want)
		}
	}
}

func hexNoDash(u uuid.UUID) string { return strings.ReplaceAll(u.String(), "-", "") }

const (
	testUserID         = "alice@example.com"
	testUserIDSalt     = "0123456789abcdef-salt"
	testUserIDHashed   = "h1:50284e800e79be80e16d30c01221a082c2814686b266de6022a1092be83f4008"
	userIDMetadataAttr = "langsmith.metadata.user_id"
)

func TestMetadataUserIDModes(t *testing.T) {
	cases := []struct {
		name        string
		mode        tracing.UserIDMode
		capture     bool
		wantPresent bool
		want        string
	}{
		{"raw with capture on", tracing.UserIDModeRaw, true, true, testUserID},
		{"raw with capture off", tracing.UserIDModeRaw, false, false, ""},
		{"default mode with capture on", "", true, true, testUserID},
		{"hashed with capture on", tracing.UserIDModeHashed, true, true, testUserIDHashed},
		{"hashed with capture off", tracing.UserIDModeHashed, false, true, testUserIDHashed},
		{"omit with capture on", tracing.UserIDModeOmit, true, false, ""},
		{"omit with capture off", tracing.UserIDModeOmit, false, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(func() {
				tracing.SetContentCapture(false, 0)
				tracing.SetUserIDMode(tracing.UserIDModeRaw, nil)
			})
			tracing.SetContentCapture(tc.capture, 0)
			tracing.SetUserIDMode(tc.mode, []byte(testUserIDSalt))
			exp, tr := newTestProvider(t)
			ctx := tracing.WithMetadata(t.Context(), tracing.Metadata{ThreadID: "ctx-1", UserID: testUserID})
			_, s := tr.Start(ctx, "span")
			s.End()

			got := attrMap(spanByName(t, exp, "span"))
			userID, present := got[userIDMetadataAttr]
			if present != tc.wantPresent || userID != tc.want {
				t.Errorf("user_id = %q (present=%v), want %q (present=%v)", userID, present, tc.want, tc.wantPresent)
			}
			neutral, neutralPresent := got[tracing.AttrUserID]
			if neutralPresent != tc.wantPresent || neutral != tc.want {
				t.Errorf("%s = %q (present=%v), want %q (present=%v)", tracing.AttrUserID, neutral, neutralPresent, tc.want, tc.wantPresent)
			}
			if got["langsmith.metadata.thread_id"] != "ctx-1" {
				t.Errorf("thread_id must not depend on the user id mode: %v", got)
			}
		})
	}
}

func TestHashUserIDKnownAnswerForAnotherSalt(t *testing.T) {
	want := "h1:cbf38538b0f2292ff701d667d2aa000395d2bf4efe1abd5028502b836c2a6779"
	if got := tracing.HashUserID([]byte(testUserIDSalt+"x"), testUserID); got != want {
		t.Errorf("HashUserID with the salt plus x = %q, want %q", got, want)
	}
}
