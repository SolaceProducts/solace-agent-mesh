// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func installRequestSpanTracing(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	return tracingtest.Install(t)
}

type submittedRequest struct {
	core    *GatewayCore
	adapter *recordingAdapter
	taskID  string
	sent    *broker.Message
}

func submitWithTracing(t *testing.T, taskID string) submittedRequest {
	t.Helper()
	brk := newConnectedDevBroker(t)
	return submitThrough(t, brk, observability.NewInstrumentedBroker(brk), taskID)
}

func newConnectedDevBroker(t *testing.T) *broker.DevBroker {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	return brk
}

func startTracedCore(t *testing.T, gatewayBroker broker.Broker) (*GatewayCore, *recordingAdapter) {
	t.Helper()
	adapter := &recordingAdapter{}
	core := NewGatewayCore(adapter, map[string]any{"namespace": "test-ns", "gateway_id": "test-gw"})
	core.eventBindActive.Store(true)
	core.SetServices(runtime.NewRuntime(gatewayBroker, nil).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	core.logger = slog.New(slog.DiscardHandler)
	if err := core.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(context.Background()) }) //nolint:contextcheck
	return core, adapter
}

func requestMessage() a2a.Message {
	return a2a.Message{
		Kind: "message", MessageID: "m1", Role: a2a.RoleUser, ContextID: "conversation-1",
		Parts: []a2a.Part{a2a.NewTextPart("What is the weather?")},
	}
}

func submitThrough(t *testing.T, brk *broker.DevBroker, gatewayBroker broker.Broker, taskID string, opts ...SubmitOption) submittedRequest {
	t.Helper()
	core, adapter := startTracedCore(t, gatewayBroker)
	q, err := brk.CreateQueue("trace-agent-q", broker.QueueOptions{Named: true})
	if err != nil {
		t.Fatalf("create queue: %v", err)
	}
	if err = brk.Subscribe(q, a2a.AgentRequestTopic("test-ns", "target-agent")); err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err = core.SubmitTask(t.Context(), "target-agent", taskID, requestMessage(), auth.NewTestSubject(auth.SubjectFields{UserID: "user-1"}), opts...); err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	recvCtx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	sent, err := brk.Receive(recvCtx, q)
	if err != nil || sent == nil {
		t.Fatalf("receive published request: %v", err)
	}
	return submittedRequest{core: core, adapter: adapter, taskID: taskID, sent: sent}
}

func requestSpan(t *testing.T, exp *tracetest.InMemoryExporter, taskID string) tracetest.SpanStub {
	t.Helper()
	for _, s := range exp.GetSpans() {
		if strings.HasPrefix(s.Name, "sam.request ") && spanAttr(s, tracing.AttrSAMTaskID) == taskID {
			return s
		}
	}
	t.Fatalf("no sam.request span exported: %v", exp.GetSpans())
	return tracetest.SpanStub{}
}

func publishSpanUnder(t *testing.T, exp *tracetest.InMemoryExporter, parent tracetest.SpanStub) tracetest.SpanStub {
	t.Helper()
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindProducer && s.Parent.SpanID() == parent.SpanContext.SpanID() {
			return s
		}
	}
	t.Fatalf("no PRODUCER span under %s: %v", parent.Name, exp.GetSpans())
	return tracetest.SpanStub{}
}

func requestSpanCount(exp *tracetest.InMemoryExporter) int {
	n := 0
	for _, s := range exp.GetSpans() {
		if strings.HasPrefix(s.Name, "sam.request ") {
			n++
		}
	}
	return n
}

func spanAttr(s tracetest.SpanStub, key string) string {
	for _, kv := range s.Attributes {
		if string(kv.Key) == key {
			return kv.Value.String()
		}
	}
	return ""
}

func answerMessage(taskID, state, text string) *broker.Message {
	return &broker.Message{Topic: a2a.GatewayResponseTopic("test-ns", "test-gw", taskID),
		Payload: []byte(`{"jsonrpc":"2.0","id":"x","result":{"id":"` + taskID + `","kind":"task","status":{"state":"` + state + `",` +
			`"message":{"kind":"message","messageId":"m","role":"agent","parts":[{"kind":"text","text":"` + text + `"}]}}}}`)}
}

func finalAnswerMessage(taskID, text string) *broker.Message {
	return answerMessage(taskID, "completed", text)
}

func TestSubmitTaskStartsARequestSpanAndPublishesItsTraceparent(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-1")

	if n := requestSpanCount(exp); n != 0 {
		t.Fatalf("%d request spans exported before the task ended, want 0", n)
	}

	traceID := req.sent.UserProperties[a2a.PropTraceID]
	traceparent := req.sent.UserProperties[tracing.PropTraceParent]
	wantHex := strings.ReplaceAll(traceID, "-", "")
	if !strings.HasPrefix(traceparent, "00-"+wantHex+"-") {
		t.Fatalf("traceparent = %q, want it to carry the SAM trace id %s", traceparent, wantHex)
	}

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	span := requestSpan(t, exp, req.taskID)
	if span.SpanKind != trace.SpanKindServer {
		t.Errorf("span kind = %v, want server", span.SpanKind)
	}
	if span.SpanContext.TraceID().String() != wantHex {
		t.Errorf("trace id = %s, want %s", span.SpanContext.TraceID(), wantHex)
	}
	publish := publishSpanUnder(t, exp, span)
	if !strings.Contains(traceparent, publish.SpanContext.SpanID().String()) {
		t.Errorf("published traceparent %q does not point at the request's publish span %s", traceparent, publish.SpanContext.SpanID())
	}
	want := map[string]string{
		tracing.AttrLSSpanKind:                    tracing.KindChain,
		tracing.AttrSAMTaskID:                     req.taskID,
		tracing.AttrSAMTraceID:                    traceID,
		tracing.AttrLSMetaPrefix + "task_id":      req.taskID,
		tracing.AttrLSMetaPrefix + "thread_id":    "conversation-1",
		tracing.AttrGenAIConversationID:           "conversation-1",
		tracing.AttrLSMetaPrefix + "user_id":      "user-1",
		tracing.AttrLSMetaPrefix + "sam_trace_id": traceID,
		tracing.AttrInputValue:                    "What is the weather?",
		tracing.AttrOutputValue:                   "Sunny.",
	}
	for key, val := range want {
		if got := spanAttr(span, key); got != val {
			t.Errorf("attribute %s = %q, want %q", key, got, val)
		}
	}
	if span.Status.Code == codes.Error {
		t.Errorf("successful request has error status %q", span.Status.Description)
	}
}

func TestRequestSpanEndsWithErrorStatusOnAnErrorResponse(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-2")

	receive(req.core, errorResponseMessage(req.taskID))

	if span := requestSpan(t, exp, req.taskID); span.Status.Code != codes.Error || span.Status.Description != "boom" {
		t.Errorf("status = %v %q, want error \"boom\"", span.Status.Code, span.Status.Description)
	}
}

func TestRequestSpanEndsWithErrorStatusOnAnErrorStatusEvent(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-3")

	receive(req.core, errorStatusMessage(req.taskID))

	if span := requestSpan(t, exp, req.taskID); span.Status.Code != codes.Error {
		t.Errorf("status = %v, want error", span.Status.Code)
	}
}

func TestRequestSpanEndsOnTaskTimeout(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-4")

	req.core.endTaskWithError(t.Context(), req.taskID, &a2a.Error{Code: TaskTimeoutErrorCode, Message: "The request timed out."})

	if span := requestSpan(t, exp, req.taskID); span.Status.Code != codes.Error {
		t.Errorf("status = %v, want error", span.Status.Code)
	}
}

func TestRequestSpanEndsOnlyOnce(t *testing.T) {
	installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-5")

	receive(req.core, finalAnswerMessage(req.taskID, "done"))
	req.core.endRequestSpan(req.taskID, nil, &a2a.Error{Message: "late"})
	req.core.ForgetTask(req.taskID)
}

func TestForgottenTaskEndsItsRequestSpan(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-6")

	req.core.ForgetTask(req.taskID)

	span := requestSpan(t, exp, req.taskID)
	if spanAttr(span, tracing.AttrSAMRequestForgotten) != "true" {
		t.Errorf("forgotten attribute = %q, want true", spanAttr(span, tracing.AttrSAMRequestForgotten))
	}
}

func TestSubmitTaskWithTracingOffPublishesNoTraceparent(t *testing.T) {
	req := submitWithTracing(t, "task-span-off")

	if got := req.sent.UserProperties[tracing.PropTraceParent]; got != "" {
		t.Errorf("traceparent = %q with tracing off, want none", got)
	}
	if req.sent.UserProperties[a2a.PropTraceID] == "" {
		t.Error("the SAM trace id must still be published with tracing off")
	}
}

func TestRequestSpanErrorStatusIsTruncated(t *testing.T) {
	exp := installRequestSpanTracing(t)
	tracing.SetContentCapture(true, 16)
	req := submitWithTracing(t, "task-span-trunc")

	req.core.endRequestSpan(req.taskID, nil, &a2a.Error{Message: strings.Repeat("x", 200)})

	if got := requestSpan(t, exp, req.taskID).Status.Description; len(got) >= 200 || !strings.Contains(got, "truncated") {
		t.Errorf("status description = %q, want it truncated", got)
	}
}

func failedAnswerMessage(taskID string) *broker.Message {
	return answerMessage(taskID, "failed", "tool crashed")
}

func TestRequestSpanEndsWithErrorStatusWhenTheTaskFailed(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-failed")

	receive(req.core, failedAnswerMessage(req.taskID))

	if span := requestSpan(t, exp, req.taskID); span.Status.Code != codes.Error || span.Status.Description != "task failed" {
		t.Errorf("status = %v %q, want error \"task failed\"", span.Status.Code, span.Status.Description)
	}
}

func TestRequestSpanEndsWithTheErrorWhenThePublishFails(t *testing.T) {
	exp := installRequestSpanTracing(t)
	brk := newConnectedDevBroker(t)
	core, _ := startTracedCore(t, observability.NewInstrumentedBroker(&publishRefusingBroker{Broker: brk}))

	err := core.SubmitTask(t.Context(), "target-agent", "task-span-publish", requestMessage(), auth.NewTestSubject(auth.SubjectFields{UserID: "user-1"}))

	if err == nil {
		t.Fatal("SubmitTask succeeded against a broker that refuses every publish")
	}
	span := requestSpan(t, exp, "task-span-publish")
	if span.Status.Code != codes.Error || !strings.Contains(span.Status.Description, "broker unreachable") {
		t.Errorf("status = %v %q, want the publish error", span.Status.Code, span.Status.Description)
	}
}

func TestRequestSpanOmitsContentAndUserWhenCaptureIsOff(t *testing.T) {
	exp := installRequestSpanTracing(t)
	tracing.SetContentCapture(false, 0)
	req := submitWithTracing(t, "task-span-nocapture")

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	span := requestSpan(t, exp, req.taskID)
	for _, key := range []string{tracing.AttrInputValue, tracing.AttrOutputValue, tracing.AttrLSMetaPrefix + "user_id"} {
		for _, kv := range span.Attributes {
			if string(kv.Key) == key {
				t.Errorf("attribute %s = %q is exported with content capture off", key, kv.Value.String())
			}
		}
	}
	if got := spanAttr(span, tracing.AttrLSMetaPrefix+"thread_id"); got != "conversation-1" {
		t.Errorf("thread_id = %q, want conversation-1 (it is not content)", got)
	}
}

func TestRequestSpanCarriesPromptAnswerAndUserWhenCaptureIsOn(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-capture")

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	span := requestSpan(t, exp, req.taskID)
	want := map[string]string{
		tracing.AttrInputValue:                 "What is the weather?",
		tracing.AttrOutputValue:                "Sunny.",
		tracing.AttrLSMetaPrefix + "user_id":   "user-1",
		tracing.AttrLSMetaPrefix + "thread_id": "conversation-1",
	}
	for key, val := range want {
		if got := spanAttr(span, key); got != val {
			t.Errorf("attribute %s = %q, want %q", key, got, val)
		}
	}
}

func TestStoppingTheGatewayEndsItsOpenRequestSpansAsForgotten(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-stop")
	if n := requestSpanCount(exp); n != 0 {
		t.Fatalf("%d request spans exported before the gateway stopped, want 0", n)
	}

	if err := req.core.Stop(context.Background()); err != nil { //nolint:contextcheck
		t.Fatalf("Stop: %v", err)
	}

	if span := requestSpan(t, exp, req.taskID); spanAttr(span, tracing.AttrSAMRequestForgotten) != "true" {
		t.Errorf("forgotten attribute = %q, want true", spanAttr(span, tracing.AttrSAMRequestForgotten))
	}
}

func TestTimerOfATaskAnotherInstanceHoldsEndsItsRequestSpanAsForgotten(t *testing.T) {
	exp := installRequestSpanTracing(t)
	db, err := store.Open(store.TestDBURL(t), slog.Default())
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	repo := store.NewTaskRecordRepo(db, "test-gw")
	core, _ := newCapturingCoreWithHard(t, 60, 120)
	core.cfg.GatewayID = "test-gw"
	core.tasks = NewDBTaskRegistry(repo, silentLogger(), "")
	taskID := idgen.New()
	if err := core.tasks.Register(taskID, "", "user-1", TaskIdentity{}); err != nil {
		t.Fatal(err)
	}
	core.beginRequestSpan(t.Context(), taskID, "", &a2a.UserProperties{TraceID: idgen.New(), UserID: "user-1"}, requestMessage(), tracing.Inbound{})
	core.startTaskTimeout(taskID)
	if _, err := repo.Take(t.Context(), taskID, "another-instance"); err != nil {
		t.Fatal(err)
	}

	core.onTaskHardTimeout(t.Context(), taskID, 120)

	if span := requestSpan(t, exp, taskID); spanAttr(span, tracing.AttrSAMRequestForgotten) != "true" {
		t.Errorf("forgotten attribute = %q, want true", spanAttr(span, tracing.AttrSAMRequestForgotten))
	}
}

func rejectedAnswerMessage(taskID string) *broker.Message {
	return answerMessage(taskID, "rejected", "not allowed")
}

func TestRequestSpanEndsWithErrorStatusWhenTheTaskWasRejected(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-rejected")

	receive(req.core, rejectedAnswerMessage(req.taskID))

	if span := requestSpan(t, exp, req.taskID); span.Status.Code != codes.Error {
		t.Errorf("status = %v, want error", span.Status.Code)
	}
}

func TestResubmittingATaskIDEndsTheFirstRequestSpanAsForgotten(t *testing.T) {
	exp := installRequestSpanTracing(t)
	core, _ := startTracedCore(t, newConnectedDevBroker(t))
	props := &a2a.UserProperties{TraceID: idgen.New(), UserID: "user-1"}
	const taskID = "task-span-resubmit"

	core.beginRequestSpan(t.Context(), taskID, "", props, requestMessage(), tracing.Inbound{})
	core.beginRequestSpan(t.Context(), taskID, "", props, requestMessage(), tracing.Inbound{})

	if n := len(exp.GetSpans()); n != 1 {
		t.Fatalf("%d spans exported after the re-submit, want the replaced one only", n)
	}
	if span := requestSpan(t, exp, taskID); spanAttr(span, tracing.AttrSAMRequestForgotten) != "true" {
		t.Errorf("forgotten attribute = %q, want true", spanAttr(span, tracing.AttrSAMRequestForgotten))
	}
	core.endRequestSpan(taskID, nil, nil)
	if n := len(exp.GetSpans()); n != 2 {
		t.Errorf("%d spans exported after the second ended, want 2", n)
	}
}

func TestUnsampledRequestSpansAreNotTracked(t *testing.T) {
	tracingtest.Install(t, sdktrace.WithSampler(sdktrace.NeverSample()))
	core, _ := startTracedCore(t, newConnectedDevBroker(t))

	core.beginRequestSpan(t.Context(), "task-span-unsampled", "", &a2a.UserProperties{TraceID: idgen.New()}, requestMessage(), tracing.Inbound{})

	core.spans.Range(func(key, _ any) bool {
		t.Errorf("unsampled request span %v is tracked", key)
		return true
	})
}

func TestStandbySweepEndsTheRequestSpanOfATaskAnsweredOnTheActiveInstance(t *testing.T) {
	exp := installRequestSpanTracing(t)
	active, standby := twoGatewayInstances(t)
	taskID := idgen.New()
	if err := standby.SubmitTask(t.Context(), "target-agent", taskID, requestMessage(), auth.NewTestSubject(auth.SubjectFields{UserID: "user-1"})); err != nil {
		t.Fatalf("SubmitTask: %v", err)
	}
	receive(active, finalAnswerMessage(taskID, "Sunny."))
	if n := len(exp.GetSpans()); n != 0 {
		t.Fatalf("%d spans exported before the standby swept, want 0", n)
	}

	standby.tasks.(taskRecordSweeper).sweepLive(t.Context())

	if span := requestSpan(t, exp, taskID); spanAttr(span, tracing.AttrSAMRequestForgotten) != "true" {
		t.Errorf("forgotten attribute = %q, want true", spanAttr(span, tracing.AttrSAMRequestForgotten))
	}
}

const requestErrorCanary = "CANARY-REQERR-6b13f0"

func requireRequestErrorHasOnlyAType(t *testing.T, span tracetest.SpanStub, wantType string) {
	t.Helper()
	if span.Status.Code != codes.Error || span.Status.Description != wantType {
		t.Errorf("status = %v %q, want error %q", span.Status.Code, span.Status.Description, wantType)
	}
	if got := spanAttr(span, tracing.AttrErrorType); got != wantType {
		t.Errorf("error.type = %q, want %q", got, wantType)
	}
	for _, kv := range span.Attributes {
		if strings.Contains(kv.Value.String(), requestErrorCanary) {
			t.Errorf("error text leaked into attribute %s with capture off", kv.Key)
		}
	}
	for _, ev := range span.Events {
		for _, kv := range ev.Attributes {
			if strings.Contains(kv.Value.String(), requestErrorCanary) {
				t.Errorf("error text leaked into event %s attribute %s with capture off", ev.Name, kv.Key)
			}
		}
	}
}

func TestRequestSpanErrorTextStaysOutOfTheSpanWhenCaptureIsOff(t *testing.T) {
	cases := []struct {
		name     string
		task     *a2a.Task
		rpcErr   *a2a.Error
		wantType string
	}{
		{"rpc error with a code", nil, &a2a.Error{Code: -32603, Message: requestErrorCanary}, "-32603"},
		{"rpc error without a code", nil, &a2a.Error{Message: requestErrorCanary}, "rpc_error"},
		{"failed task", &a2a.Task{Status: a2a.TaskStatus{State: a2a.TaskStateFailed}}, nil, "task_failed"},
		{"rejected task", &a2a.Task{Status: a2a.TaskStatus{State: a2a.TaskStateRejected}}, nil, "task_rejected"},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installRequestSpanTracing(t)
			tracing.SetContentCapture(false, 0)
			req := submitWithTracing(t, "task-span-errtype-"+strconv.Itoa(i))

			req.core.endRequestSpan(req.taskID, tc.task, tc.rpcErr)

			requireRequestErrorHasOnlyAType(t, requestSpan(t, exp, req.taskID), tc.wantType)
		})
	}
}

func TestRequestSpanKeepsErrorTextAndTypeWhenCaptureIsOn(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-errtext-on")

	req.core.endRequestSpan(req.taskID, nil, &a2a.Error{Code: -32603, Message: requestErrorCanary})

	span := requestSpan(t, exp, req.taskID)
	if span.Status.Description != requestErrorCanary {
		t.Errorf("status description = %q, want the error text", span.Status.Description)
	}
	if got := spanAttr(span, tracing.AttrErrorType); got != "-32603" {
		t.Errorf("error.type = %q, want -32603", got)
	}
}

func TestRequestSpanPublishFailureTextStaysOutOfTheSpanWhenCaptureIsOff(t *testing.T) {
	exp := installRequestSpanTracing(t)
	tracing.SetContentCapture(false, 0)
	brk := newConnectedDevBroker(t)
	core, _ := startTracedCore(t, observability.NewInstrumentedBroker(&publishRefusingBroker{Broker: brk}))

	if err := core.SubmitTask(t.Context(), "target-agent", "task-span-publish-off", requestMessage(), auth.NewTestSubject(auth.SubjectFields{UserID: "user-1"})); err == nil {
		t.Fatal("SubmitTask succeeded against a broker that refuses every publish")
	}

	span := requestSpan(t, exp, "task-span-publish-off")
	if span.Status.Code != codes.Error || span.Status.Description != "rpc_error" {
		t.Errorf("status = %v %q, want Error with description rpc_error", span.Status.Code, span.Status.Description)
	}
	if got := spanAttr(span, tracing.AttrErrorType); got != "rpc_error" {
		t.Errorf("error.type = %q, want rpc_error", got)
	}
	if strings.Contains(span.Status.Description, "broker unreachable") {
		t.Errorf("status description %q carries the publish error text", span.Status.Description)
	}
}

func TestRequestSpanNamesTheTargetAgent(t *testing.T) {
	exp := installRequestSpanTracing(t)
	req := submitWithTracing(t, "task-span-target")

	receive(req.core, finalAnswerMessage(req.taskID, "Sunny."))

	if got := spanAttr(requestSpan(t, exp, req.taskID), tracing.AttrSAMAgent); got != "target-agent" {
		t.Errorf("%s = %q, want the target agent %q", tracing.AttrSAMAgent, got, "target-agent")
	}
}
