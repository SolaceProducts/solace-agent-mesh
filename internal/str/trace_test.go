// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package str

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a/remotetool"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/spanrelay"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	samtoolsdk "github.com/SolaceProducts/solace-agent-mesh/pkg/samtoolsdk"
)

const (
	sampledOutTraceParent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-00"
	errorMarker           = "marker-9f31"
)

func remoteParent(t *testing.T) (map[string]string, trace.SpanContext) {
	t.Helper()
	ctx, span := tracing.Tracer().Start(t.Context(), "agent.execute_tool")
	props := map[string]string{}
	tracing.Inject(ctx, props)
	sc := span.SpanContext()
	span.End()
	if props[tracing.PropTraceParent] == "" {
		t.Fatalf("Inject wrote no traceparent for span %s", sc.SpanID())
	}
	return props, sc
}

func spansByPrefix(exp *tracetest.InMemoryExporter, prefix string) tracetest.SpanStubs {
	var out tracetest.SpanStubs
	for _, s := range exp.GetSpans() {
		if strings.HasPrefix(s.Name, prefix) {
			out = append(out, s)
		}
	}
	return out
}

func onlySpan(t *testing.T, exp *tracetest.InMemoryExporter, prefix string) tracetest.SpanStub {
	t.Helper()
	got := spansByPrefix(exp, prefix)
	if len(got) != 1 {
		names := make([]string, 0)
		for _, s := range exp.GetSpans() {
			names = append(names, s.Name)
		}
		t.Fatalf("%d spans named %q*, want 1; all spans: %v", len(got), prefix, names)
	}
	return got[0]
}

func attrsOf(s tracetest.SpanStub) map[string]any {
	out := map[string]any{}
	for _, kv := range s.Attributes {
		if strings.HasPrefix(string(kv.Key), "langsmith.") {
			continue
		}
		out[string(kv.Key)] = kv.Value.AsInterface()
	}
	return out
}

func invokeMessage(t *testing.T, toolName, reqID string, props map[string]string, params remotetool.InvokeParams) *broker.Message {
	t.Helper()
	params.ToolName = toolName
	if params.TaskID == "" {
		params.TaskID = "task-trace"
	}
	if params.Args == nil {
		params.Args = map[string]any{}
	}
	payload, err := json.Marshal(a2a.NewRequest(reqID, remotetool.MethodInvoke, params))
	if err != nil {
		t.Fatal(err)
	}
	msg := broker.NewDeliveredMessage("invoke-"+reqID, remotetool.InvokeTopic("test-ns", toolName), payload, func() {}, nil)
	msg.UserProperties = map[string]string{
		remotetool.PropClientID: "test-agent",
		remotetool.PropUserID:   "test-user",
	}
	for k, v := range props {
		msg.UserProperties[k] = v
	}
	return msg
}

func invokeSync(t *testing.T, w *Worker, entry *ManifestEntry, props map[string]string, params remotetool.InvokeParams) {
	t.Helper()
	w.handleInvocation(t.Context(), invokeMessage(t, entry.ToolName, "req-1", props, params), entry)
}

func newTraceWorker(t *testing.T, svc *testServices, cfg WorkerConfig) *Worker {
	t.Helper()
	if svc == nil {
		svc = &testServices{brk: newTestBroker(t)}
	}
	cfg.WorkerID, cfg.Namespace = "trace-worker", "test-ns"
	if cfg.Sandbox.Mode == "" {
		cfg.Sandbox = SandboxConfig{Mode: "direct", WorkBaseDir: t.TempDir(), DefaultTimeoutSeconds: 30, MaxConcurrentExecutions: 2}
	}
	w := NewWorker(svc, cfg)
	if err := w.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	return w
}

func inProcessTool(name string, handler func(context.Context)) *samtoolsdk.ToolDef {
	return samtoolsdk.NewTool(name, "Trace test tool.",
		func(ctx context.Context, _ struct{}, _ *samtoolsdk.ToolContext) (*samtoolsdk.Result, error) {
			if handler != nil {
				handler(ctx)
			}
			return samtoolsdk.OK("done"), nil
		})
}

func TestInvokeSpan_InProcessToolNestsUnderIt(t *testing.T) {
	exp := tracingtest.Install(t)
	props, parent := remoteParent(t)
	w := newTraceWorker(t, nil, WorkerConfig{InProcessTools: []*samtoolsdk.ToolDef{
		inProcessTool("trace_echo", func(ctx context.Context) {
			_, child := tracing.Tracer().Start(ctx, "tool.work")
			child.End()
		}),
	}})

	invokeSync(t, w, w.manifest.GetTool("trace_echo"), props, remotetool.InvokeParams{TimeoutSeconds: 7, SandboxProfile: "strict"})

	span := onlySpan(t, exp, "sam.str.invoke")
	if span.Name != "sam.str.invoke trace_echo" {
		t.Errorf("span name = %q, want %q", span.Name, "sam.str.invoke trace_echo")
	}
	if span.SpanKind != trace.SpanKindServer {
		t.Errorf("span kind = %v, want server", span.SpanKind)
	}
	if span.Parent.SpanID() != parent.SpanID() || span.SpanContext.TraceID() != parent.TraceID() {
		t.Errorf("parent = %s/%s, want %s/%s", span.Parent.TraceID(), span.Parent.SpanID(), parent.TraceID(), parent.SpanID())
	}
	if !span.Parent.IsRemote() {
		t.Error("parent of the invoke span is not remote")
	}
	want := map[string]any{
		"gen_ai.tool.name":        "trace_echo",
		"sam.str.backend":         "in_process",
		"sam.str.sandbox_profile": "strict",
		"sam.tool.timeout_ms":     int64(7000),
		"sam.str.outcome":         "ok",
	}
	if diff := cmp.Diff(want, attrsOf(span)); diff != "" {
		t.Errorf("invoke span attributes (-want +got):\n%s", diff)
	}
	if span.Status.Code != codes.Unset {
		t.Errorf("status = %v, want unset", span.Status)
	}
	work := onlySpan(t, exp, "tool.work")
	if work.Parent.SpanID() != span.SpanContext.SpanID() {
		t.Errorf("tool span parent = %s, want the invoke span %s", work.Parent.SpanID(), span.SpanContext.SpanID())
	}
	if got := len(spansByPrefix(exp, "sam.str.sandbox")) + len(spansByPrefix(exp, "sam.str.k8s_job")); got != 0 {
		t.Errorf("%d backend child spans for an in-process tool, want none", got)
	}
}

func TestInvokeSpan_BuiltinToolHasBuiltinBackendAndNoChild(t *testing.T) {
	exp := tracingtest.Install(t)
	props, _ := remoteParent(t)
	w := newTraceWorker(t, nil, WorkerConfig{})

	invokeSync(t, w, &ManifestEntry{ToolName: "load_skill", IsBuiltin: true}, props, remotetool.InvokeParams{})

	span := onlySpan(t, exp, "sam.str.invoke")
	got := attrsOf(span)
	if got["sam.str.backend"] != "builtin" {
		t.Errorf("sam.str.backend = %v, want builtin", got["sam.str.backend"])
	}
	if _, ok := got["sam.str.sandbox_mode"]; ok {
		t.Errorf("sam.str.sandbox_mode set on a builtin span: %v", got)
	}
	if got["error.type"] != string(remotetool.ErrToolNotAvailable) {
		t.Errorf("error.type = %v, want %s", got["error.type"], remotetool.ErrToolNotAvailable)
	}
	if got := len(spansByPrefix(exp, "sam.str.sandbox")); got != 0 {
		t.Errorf("%d sandbox spans for a builtin tool, want none", got)
	}
}

func argsRecorderScript(t *testing.T, argsOut string) string {
	t.Helper()
	return writeScript(t, t.TempDir(), "record.sh", fmt.Sprintf(`cp "$1" %q
RF=$(sed -n 's/.*"result_file":"\([^"]*\)".*/\1/p' "$1")
printf '{"result":{"status":"success"},"error":""}' > "$RF"`, argsOut))
}

func readRunnerTrace(t *testing.T, path string) (map[string]any, bool) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading recorded runner_args.json: %v", err)
	}
	var args map[string]any
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatalf("decoding runner_args.json: %v", err)
	}
	tr, ok := args["trace"].(map[string]any)
	return tr, ok
}

func TestInvokeSpan_DirectSubprocessHasSandboxChildAndRunnerTrace(t *testing.T) {
	skipOnWindows(t)
	exp := tracingtest.Install(t)
	props, parent := remoteParent(t)
	argsOut := filepath.Join(t.TempDir(), "args.json")
	w := newTraceWorker(t, nil, WorkerConfig{})
	entry := &ManifestEntry{ToolName: "sub_tool", Executable: argsRecorderScript(t, argsOut)}

	invokeSync(t, w, entry, props, remotetool.InvokeParams{})

	invoke := onlySpan(t, exp, "sam.str.invoke")
	sandbox := onlySpan(t, exp, "sam.str.sandbox")
	if sandbox.Name != "sam.str.sandbox sub_tool" {
		t.Errorf("sandbox span name = %q", sandbox.Name)
	}
	if sandbox.SpanKind != trace.SpanKindInternal {
		t.Errorf("sandbox span kind = %v, want internal", sandbox.SpanKind)
	}
	if sandbox.Parent.SpanID() != invoke.SpanContext.SpanID() {
		t.Errorf("sandbox parent = %s, want invoke span %s", sandbox.Parent.SpanID(), invoke.SpanContext.SpanID())
	}
	if invoke.Parent.SpanID() != parent.SpanID() {
		t.Errorf("invoke parent = %s, want %s", invoke.Parent.SpanID(), parent.SpanID())
	}
	if !sandbox.EndTime.Before(invoke.EndTime) && !sandbox.EndTime.Equal(invoke.EndTime) {
		t.Errorf("sandbox ended at %v, after the invoke span ended at %v", sandbox.EndTime, invoke.EndTime)
	}
	wantInvoke := map[string]any{
		"gen_ai.tool.name":     "sub_tool",
		"sam.str.backend":      "sandbox",
		"sam.str.sandbox_mode": "direct",
		"sam.tool.timeout_ms":  int64(30000),
		"sam.str.outcome":      "ok",
	}
	if diff := cmp.Diff(wantInvoke, attrsOf(invoke)); diff != "" {
		t.Errorf("invoke span attributes (-want +got):\n%s", diff)
	}
	wantSandbox := map[string]any{"gen_ai.tool.name": "sub_tool", "sam.str.sandbox_mode": "direct"}
	if diff := cmp.Diff(wantSandbox, attrsOf(sandbox)); diff != "" {
		t.Errorf("sandbox span attributes (-want +got):\n%s", diff)
	}

	got, ok := readRunnerTrace(t, argsOut)
	if !ok {
		t.Fatal("runner_args.json has no trace object while the sandbox span records")
	}
	wantTrace := map[string]any{
		"traceparent":             fmt.Sprintf("00-%s-%s-01", sandbox.SpanContext.TraceID(), sandbox.SpanContext.SpanID()),
		"capture_content":         true,
		"content_max_bytes":       float64(tracing.DefaultContentMaxBytes),
		"propagate_trace_context": tracing.PropagatesTraceContext(),
	}
	if diff := cmp.Diff(wantTrace, got); diff != "" {
		t.Errorf("runner_args trace (-want +got):\n%s", diff)
	}
}

func TestRunnerArgsTrace_AbsentUnlessTheSandboxSpanRecords(t *testing.T) {
	skipOnWindows(t)
	tests := []struct {
		name  string
		props func(*testing.T) map[string]string
	}{
		{"no traceparent", func(*testing.T) map[string]string { return nil }},
		{"sampled-out parent", func(*testing.T) map[string]string {
			return map[string]string{tracing.PropTraceParent: sampledOutTraceParent}
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			argsOut := filepath.Join(t.TempDir(), "args.json")
			w := newTraceWorker(t, nil, WorkerConfig{})
			entry := &ManifestEntry{ToolName: "sub_tool", Executable: argsRecorderScript(t, argsOut)}

			invokeSync(t, w, entry, tt.props(t), remotetool.InvokeParams{})

			if _, ok := readRunnerTrace(t, argsOut); ok {
				t.Error("runner_args.json carries a trace object although no span records")
			}
			if got := len(exp.GetSpans()); got != 0 {
				t.Errorf("%d spans exported, want none", got)
			}
		})
	}
}

func TestInvokeSpan_NoSpanWithoutTraceparentOrWithSampledOutParent(t *testing.T) {
	tests := []struct {
		name  string
		props map[string]string
	}{
		{"no traceparent", nil},
		{"sampled-out parent", map[string]string{tracing.PropTraceParent: sampledOutTraceParent}},
		{"malformed traceparent", map[string]string{tracing.PropTraceParent: "garbage"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			w := newTraceWorker(t, nil, WorkerConfig{InProcessTools: []*samtoolsdk.ToolDef{inProcessTool("trace_echo", nil)}})

			invokeSync(t, w, w.manifest.GetTool("trace_echo"), tt.props, remotetool.InvokeParams{})

			if got := exp.GetSpans(); len(got) != 0 {
				t.Errorf("%d spans exported for %s, want none: %v", len(got), tt.name, got.Snapshots())
			}
		})
	}
}

func TestInvokeSpan_KubernetesJobBackendHasJobChildWithEvents(t *testing.T) {
	exp := tracingtest.Install(t)
	props, parent := remoteParent(t)
	kube := &fakeKube{}
	runner, entry := newIsolatedTestRunner(t, kube)
	w := newTraceWorker(t, nil, WorkerConfig{})
	w.runner = runner

	invokeSync(t, w, entry, props, remotetool.InvokeParams{})

	invoke := onlySpan(t, exp, "sam.str.invoke")
	job := onlySpan(t, exp, "sam.str.k8s_job")
	if job.Name != "sam.str.k8s_job where_am_i" || job.SpanKind != trace.SpanKindInternal {
		t.Errorf("job span = %q kind %v", job.Name, job.SpanKind)
	}
	if job.Parent.SpanID() != invoke.SpanContext.SpanID() || invoke.Parent.SpanID() != parent.SpanID() {
		t.Errorf("job parent = %s (want %s), invoke parent = %s (want %s)",
			job.Parent.SpanID(), invoke.SpanContext.SpanID(), invoke.Parent.SpanID(), parent.SpanID())
	}
	if got := attrsOf(invoke); got["sam.str.backend"] != "kubernetes_job" {
		t.Errorf("sam.str.backend = %v, want kubernetes_job", got["sam.str.backend"])
	}
	if _, ok := attrsOf(invoke)["sam.str.sandbox_mode"]; ok {
		t.Error("sam.str.sandbox_mode set on a kubernetes_job invoke span")
	}
	var events []string
	var runningAt time.Time
	for _, e := range job.Events {
		events = append(events, e.Name)
		if e.Name == "pod_running" {
			runningAt = e.Time
		}
	}
	if diff := cmp.Diff([]string{"pod_running", "job_done"}, events); diff != "" {
		t.Errorf("job span events (-want +got):\n%s", diff)
	}
	if want := time.Date(2030, 1, 1, 0, 0, 2, 0, time.UTC); !runningAt.Equal(want) {
		t.Errorf("pod_running at %v, want the container's StartedAt %v", runningAt, want)
	}

	var secret struct {
		StringData map[string]string `json:"stringData"`
	}
	kube.mu.Lock()
	body := kube.createdSecret
	kube.mu.Unlock()
	if err := json.Unmarshal(body, &secret); err != nil {
		t.Fatalf("decoding the job secret %q: %v", body, err)
	}
	var args struct {
		Trace *spanrelay.Config `json:"trace"`
	}
	if err := json.Unmarshal([]byte(secret.StringData[isolatedSecretKey]), &args); err != nil {
		t.Fatalf("decoding the secret's runner args: %v", err)
	}
	wantParent := fmt.Sprintf("00-%s-%s-01", job.SpanContext.TraceID(), job.SpanContext.SpanID())
	if args.Trace == nil || args.Trace.TraceParent != wantParent {
		t.Errorf("job secret trace = %+v, want traceparent %s", args.Trace, wantParent)
	}
}

func TestInvokeSpan_KubernetesJobWithoutTraceparentRecordsNothing(t *testing.T) {
	exp := tracingtest.Install(t)
	kube := &fakeKube{}
	runner, entry := newIsolatedTestRunner(t, kube)
	w := newTraceWorker(t, nil, WorkerConfig{})
	w.runner = runner

	invokeSync(t, w, entry, nil, remotetool.InvokeParams{})

	if got := exp.GetSpans(); len(got) != 0 {
		t.Errorf("%d spans exported without traceparent, want none", len(got))
	}
	if strings.Contains(string(kube.createdSecret), `"trace"`) {
		t.Error("job secret carries a trace object without a recording span")
	}
}

func TestInvokeSpan_OutcomeAndErrorMapping(t *testing.T) {
	skipOnWindows(t)
	scriptDir := t.TempDir()
	okScript := writeScript(t, scriptDir, "ok.sh", `RF=$(sed -n 's/.*"result_file":"\([^"]*\)".*/\1/p' "$1")
printf '{"result":{"status":"success"},"error":""}' > "$RF"`)
	toolErrScript := writeScript(t, scriptDir, "toolerr.sh", `RF=$(sed -n 's/.*"result_file":"\([^"]*\)".*/\1/p' "$1")
printf '{"result":null,"error":"tool exploded `+errorMarker+` MY_API_KEY=zebra-secret-text"}' > "$RF"`)
	slowScript := writeScript(t, scriptDir, "slow.sh", `sleep 30`)

	type row struct {
		name        string
		capture     bool
		wantOutcome string
		wantErrType string
		wantStatus  codes.Code
		wantDesc    func(string) bool
		run         func(t *testing.T, props map[string]string)
	}
	descIs := func(want string) func(string) bool { return func(got string) bool { return got == want } }
	descHas := func(sub string) func(string) bool {
		return func(got string) bool {
			return strings.Contains(got, sub) && !strings.Contains(got, "zebra-secret-text")
		}
	}
	subprocess := func(script string, timeoutSeconds int) func(*testing.T, map[string]string) {
		return func(t *testing.T, props map[string]string) {
			w := newTraceWorker(t, nil, WorkerConfig{})
			entry := &ManifestEntry{ToolName: "sub_tool", Executable: script, TimeoutSeconds: timeoutSeconds}
			invokeSync(t, w, entry, props, remotetool.InvokeParams{})
		}
	}
	rows := []row{
		{
			name: "ok", wantOutcome: "ok", wantStatus: codes.Unset, wantDesc: descIs(""),
			run: subprocess(okScript, 0),
		},
		{
			name: "tool timeout", wantOutcome: "error", wantErrType: "TOOL_TIMEOUT", wantStatus: codes.Error, wantDesc: descIs("TOOL_TIMEOUT"),
			run: subprocess(slowScript, 1),
		},
		{
			name: "tool error with capture off", wantOutcome: "error", wantErrType: "TOOL_ERROR", wantStatus: codes.Error, wantDesc: descIs("TOOL_ERROR"),
			run: subprocess(toolErrScript, 0),
		},
		{
			name: "tool error with capture on is redacted", capture: true, wantOutcome: "error", wantErrType: "TOOL_ERROR", wantStatus: codes.Error,
			wantDesc: descHas(errorMarker),
			run:      subprocess(toolErrScript, 0),
		},
		{
			name: "memory exceeded", wantOutcome: "error", wantErrType: "TOOL_MEMORY_EXCEEDED", wantStatus: codes.Error, wantDesc: descIs("TOOL_MEMORY_EXCEEDED"),
			run: func(t *testing.T, props map[string]string) {
				r := newComputeQueueRunnerWith(t, 2, 2)
				g := newFakeGuard(t)
				g.track(100, "running", nil)
				g.mem[100] = 800 << 20
				g.used.Store(testLimit * 90 / 100)
				g.tick()
				r.memGuard = g.memoryGuard
				w := newTraceWorker(t, nil, WorkerConfig{})
				w.runner = r
				entry := &ManifestEntry{ToolName: "sub_tool", Executable: okScript, TimeoutSeconds: 1}
				invokeSync(t, w, entry, props, remotetool.InvokeParams{})
			},
		},
		{
			name: "authentication failure", wantOutcome: "error", wantErrType: "AUTHENTICATION_FAILED", wantStatus: codes.Error, wantDesc: descIs("AUTHENTICATION_FAILED"),
			run: func(t *testing.T, props map[string]string) {
				svc := &testServices{brk: newTestBroker(t), authenticator: &fakeAuthenticator{err: fmt.Errorf("bad signature %s", errorMarker)}}
				w := newTraceWorker(t, svc, WorkerConfig{})
				props[remotetool.PropAuthToken] = "bad-jwt"
				invokeSync(t, w, &ManifestEntry{ToolName: "sub_tool", Executable: okScript}, props, remotetool.InvokeParams{})
			},
		},
		{
			name: "canceled", wantOutcome: "canceled", wantStatus: codes.Unset, wantDesc: descIs(""),
			run: func(t *testing.T, props map[string]string) {
				w := newTraceWorker(t, nil, WorkerConfig{})
				entry := &ManifestEntry{ToolName: "sub_tool", Executable: slowScript}
				done := make(chan struct{})
				go func() {
					defer close(done)
					w.handleInvocation(t.Context(), invokeMessage(t, "sub_tool", "req-cancel", props, remotetool.InvokeParams{}), entry)
				}()
				deadline := time.Now().Add(5 * time.Second)
				for !w.cancelInvocation("req-cancel") {
					if time.Now().After(deadline) {
						t.Fatal("invocation never registered its cancel function")
					}
					time.Sleep(10 * time.Millisecond)
				}
				select {
				case <-done:
				case <-time.After(10 * time.Second):
					t.Fatal("canceled invocation did not return")
				}
			},
		},
		{
			name: "left for redelivery", wantOutcome: "left_for_redelivery", wantStatus: codes.Unset, wantDesc: descIs(""),
			run: func(t *testing.T, props map[string]string) {
				w := newTraceWorker(t, nil, WorkerConfig{})
				w.leavingCalls.Store(true)
				invokeSync(t, w, &ManifestEntry{ToolName: "sub_tool", Executable: okScript}, props, remotetool.InvokeParams{})
			},
		},
	}
	for _, tt := range rows {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			tracing.SetContentCapture(tt.capture, 0)
			props, _ := remoteParent(t)

			tt.run(t, props)

			span := onlySpan(t, exp, "sam.str.invoke")
			attrs := attrsOf(span)
			if attrs["sam.str.outcome"] != tt.wantOutcome {
				t.Errorf("sam.str.outcome = %v, want %s", attrs["sam.str.outcome"], tt.wantOutcome)
			}
			errType, _ := attrs["error.type"].(string)
			if errType != tt.wantErrType {
				t.Errorf("error.type = %q, want %q", errType, tt.wantErrType)
			}
			if span.Status.Code != tt.wantStatus {
				t.Errorf("status code = %v, want %v", span.Status.Code, tt.wantStatus)
			}
			if !tt.wantDesc(span.Status.Description) {
				t.Errorf("status description = %q", span.Status.Description)
			}
			if !tt.capture {
				dump := fmt.Sprint(span.Status, attrs, span.Events)
				if strings.Contains(dump, errorMarker) || strings.Contains(dump, "zebra-secret-text") || strings.Contains(dump, "timed out") {
					t.Errorf("error text on a span with capture off: %s", dump)
				}
			}
		})
	}
}

func TestInvokeSpan_AuthRejectionStartsSpanBeforeTheCallRuns(t *testing.T) {
	tests := []struct {
		name   string
		denied map[string]bool
		params remotetool.InvokeParams
	}{
		{"tool access denied", map[string]bool{"trace_echo": true}, remotetool.InvokeParams{}},
		{"volume owner mismatch", nil, remotetool.InvokeParams{
			UserID:         "someone-else",
			VolumeBindings: []remotetool.VolumeBinding{{VolumeID: "vol-1", MountPath: "/workspace"}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			props, parent := remoteParent(t)
			svc := &testServices{brk: newTestBroker(t), authenticator: &fakeAuthenticator{identity: &auth.Identity{UserID: "u"}}, toolAuth: &denyToolAuthorizer{denied: tt.denied}}
			w := newTraceWorker(t, svc, WorkerConfig{InProcessTools: []*samtoolsdk.ToolDef{inProcessTool("trace_echo", nil)}})
			props[remotetool.PropAuthToken] = "tok"

			invokeSync(t, w, w.manifest.GetTool("trace_echo"), props, tt.params)

			span := onlySpan(t, exp, "sam.str.invoke")
			if span.Parent.SpanID() != parent.SpanID() || span.Status.Code != codes.Error {
				t.Errorf("rejected call span: parent %s status %v, want parent %s with an error status", span.Parent.SpanID(), span.Status, parent.SpanID())
			}
			if got := attrsOf(span)["error.type"]; got != string(remotetool.ErrAuthenticationFailed) {
				t.Errorf("error.type = %v, want %s", got, remotetool.ErrAuthenticationFailed)
			}
			if got := attrsOf(span)["sam.str.outcome"]; got != "error" {
				t.Errorf("sam.str.outcome = %v, want error", got)
			}
		})
	}
}

func TestSandboxSpan_NotStartedWithoutAParentSpan(t *testing.T) {
	skipOnWindows(t)
	exp := tracingtest.Install(t)
	argsOut := filepath.Join(t.TempDir(), "args.json")
	runner := newTestRunner(t)
	entry := &ManifestEntry{ToolName: "sub_tool", Executable: argsRecorderScript(t, argsOut)}

	if _, invokeErr := runner.Execute(t.Context(), minimalParams(), entry, &artifact.ScopedService{Inner: memory.New(), Scope: "agent", Namespace: "test"}, nil); invokeErr != nil {
		t.Fatalf("Execute: %+v", invokeErr)
	}

	if got := exp.GetSpans(); len(got) != 0 {
		t.Errorf("%d spans exported with no parent span, want none", len(got))
	}
	if _, ok := readRunnerTrace(t, argsOut); ok {
		t.Error("runner_args.json carries a trace object with no parent span")
	}
}

func spanWriterScript(t *testing.T) string {
	t.Helper()
	return resultFragmentScript(t, `"spans_dropped":3,"spans":`+relayedSpansJSON)
}

const relayedSpansJSON = `[{"trace_id":"$TID","span_id":"00000000000000a1","parent_span_id":"$SID","name":"POST","kind":"client","start_unix_nano":1,"end_unix_nano":2},{"trace_id":"0123456789abcdef0123456789abcdef","span_id":"00000000000000a2","parent_span_id":"$SID","name":"forged","kind":"client","start_unix_nano":1,"end_unix_nano":2}]`

func resultFragmentScript(t *testing.T, fragment string) string {
	t.Helper()
	return writeScript(t, t.TempDir(), "spans.sh", `RF=$(sed -n 's/.*"result_file":"\([^"]*\)".*/\1/p' "$1")
TP=$(sed -n 's/.*"traceparent":"\([^"]*\)".*/\1/p' "$1")
TID=$(echo "$TP" | cut -d- -f2)
SID=$(echo "$TP" | cut -d- -f3)
cat > "$RF" <<EOF
{"result":{"status":"success"},"error":"",`+fragment+`}
EOF`)
}

func TestSandboxSpan_RelaysTheToolsSpansAndCountsTheOnesItDrops(t *testing.T) {
	skipOnWindows(t)
	exp := tracingtest.Install(t)
	props, _ := remoteParent(t)
	w := newTraceWorker(t, nil, WorkerConfig{})
	entry := &ManifestEntry{ToolName: "sub_tool", Executable: spanWriterScript(t)}

	invokeSync(t, w, entry, props, remotetool.InvokeParams{})

	sandbox := onlySpan(t, exp, "sam.str.sandbox")
	post := onlySpan(t, exp, "POST")
	if post.Parent.SpanID() != sandbox.SpanContext.SpanID() {
		t.Errorf("relayed span parent = %s, want sandbox span %s", post.Parent.SpanID(), sandbox.SpanContext.SpanID())
	}
	if post.SpanKind != trace.SpanKindClient {
		t.Errorf("relayed span kind = %v, want client", post.SpanKind)
	}
	if got := len(spansByPrefix(exp, "forged")); got != 0 {
		t.Errorf("%d spans from a foreign trace were exported, want none", got)
	}
	if got := attrsOf(sandbox)["sam.str.spans_dropped"]; got != int64(4) {
		t.Errorf("sam.str.spans_dropped = %v, want 4 (3 cut by the tool, 1 rejected)", got)
	}
}

func TestSandboxSpan_MalformedSpanFieldsDoNotFailTheToolCall(t *testing.T) {
	skipOnWindows(t)
	tests := []struct {
		name        string
		fragment    string
		wantSpans   []string
		wantDropped int64
	}{
		{"spans is an object", `"spans":{},"spans_dropped":2`, nil, 3},
		{"spans_dropped is a fraction", `"spans_dropped":1.5,"spans":` + relayedSpansJSON, []string{"POST"}, 2},
		{"both malformed", `"spans":"nope","spans_dropped":"many"`, nil, 2},
		{"spans is oversized", `"spans":[` + strings.TrimSuffix(strings.Repeat(relayedSpansJSON[1:len(relayedSpansJSON)-1]+",", 2*spanrelay.MaxBytes/100), ",") + `]`, nil, 1},
		{"spans_dropped is huge", `"spans_dropped":9223372036854775807`, nil, maxToolSpansDropped},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			props, _ := remoteParent(t)
			w := newTraceWorker(t, nil, WorkerConfig{})
			entry := &ManifestEntry{ToolName: "sub_tool", Executable: resultFragmentScript(t, tt.fragment)}

			invokeSync(t, w, entry, props, remotetool.InvokeParams{})

			invoke := onlySpan(t, exp, "sam.str.invoke")
			if got := attrsOf(invoke)["sam.str.outcome"]; got != "ok" {
				t.Errorf("tool call outcome = %v, want ok", got)
			}
			var relayed []string
			for _, name := range []string{"POST", "forged"} {
				for _, s := range spansByPrefix(exp, name) {
					relayed = append(relayed, s.Name)
				}
			}
			if diff := cmp.Diff(tt.wantSpans, relayed); diff != "" {
				t.Errorf("relayed spans (-want +got):\n%s", diff)
			}
			sandbox := onlySpan(t, exp, "sam.str.sandbox")
			if got := attrsOf(sandbox)["sam.str.spans_dropped"]; got != tt.wantDropped {
				t.Errorf("sam.str.spans_dropped = %v, want %d", got, tt.wantDropped)
			}
		})
	}
}

func jobSpanLog(traceID, parentSpanID string) string {
	spans := `[{"trace_id":"` + traceID + `","span_id":"00000000000000a1","parent_span_id":"` + parentSpanID + `","name":"POST","kind":"client","start_unix_nano":1,"end_unix_nano":2}]`
	return "@@SAM_RESULT_BEGIN\n" + `{"result": {"ok": true}, "error": "", "spans": ` + spans + "}\n@@SAM_RESULT_END\n"
}

func traceParentInSecret(t *testing.T, secret []byte) (traceID, spanID string) {
	t.Helper()
	var body struct {
		StringData map[string]string `json:"stringData"`
	}
	if err := json.Unmarshal(secret, &body); err != nil {
		t.Errorf("decoding the created secret: %v", err)
		return "", ""
	}
	var args struct {
		Trace struct {
			TraceParent string `json:"traceparent"`
		} `json:"trace"`
	}
	if err := json.Unmarshal([]byte(body.StringData[isolatedSecretKey]), &args); err != nil {
		t.Errorf("decoding runner_args.json from the secret: %v", err)
		return "", ""
	}
	parts := strings.Split(args.Trace.TraceParent, "-")
	if len(parts) != 4 {
		t.Errorf("runner_args.json traceparent = %q, want a W3C traceparent", args.Trace.TraceParent)
		return "", ""
	}
	return parts[1], parts[2]
}

func TestInvokeSpan_KubernetesJobRelaysSpansOnlyForJobsItCreated(t *testing.T) {
	tests := []struct {
		name        string
		jobExists   bool
		wantRelayed bool
		staleParent bool
	}{
		{name: "created here", jobExists: false, wantRelayed: true},
		{name: "adopted from another delivery", jobExists: true, wantRelayed: false, staleParent: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exp := tracingtest.Install(t)
			props, parent := remoteParent(t)
			kube := &fakeKube{jobExists: tt.jobExists, podLogFor: func(secret []byte) string {
				if tt.staleParent {
					return jobSpanLog(parent.TraceID().String(), "00000000000000b1")
				}
				traceID, spanID := traceParentInSecret(t, secret)
				return jobSpanLog(traceID, spanID)
			}}
			runner, entry := newIsolatedTestRunner(t, kube)
			w := newTraceWorker(t, nil, WorkerConfig{})
			w.runner = runner

			invokeSync(t, w, entry, props, remotetool.InvokeParams{})

			job := onlySpan(t, exp, "sam.str.k8s_job")
			if got := attrsOf(job)["sam.str.spans_dropped"]; got != nil {
				t.Errorf("sam.str.spans_dropped = %v, want unset", got)
			}
			relayed := spansByPrefix(exp, "POST")
			if !tt.wantRelayed {
				if len(relayed) != 0 {
					t.Errorf("%d spans relayed from an adopted Job, want none", len(relayed))
				}
				return
			}
			if len(relayed) != 1 {
				t.Fatalf("%d spans relayed from the Job, want 1", len(relayed))
			}
			if relayed[0].Parent.SpanID() != job.SpanContext.SpanID() {
				t.Errorf("relayed span parent = %s, want the k8s_job span %s", relayed[0].Parent.SpanID(), job.SpanContext.SpanID())
			}
			if relayed[0].SpanContext.TraceID() != parent.TraceID() {
				t.Errorf("relayed span trace = %s, want the agent's trace %s", relayed[0].SpanContext.TraceID(), parent.TraceID())
			}
		})
	}
}

func TestSandboxSpan_EndsOnceTheToolResultIsRead(t *testing.T) {
	skipOnWindows(t)
	exp := tracingtest.Install(t)
	_, span := tracing.Tracer().Start(t.Context(), spanNameSandbox+" sub_tool")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(`{"result":null,"error":"tool failed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	workDir, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workDir.Close() })
	logger := slog.New(slog.DiscardHandler)
	runner := &SandboxRunner{logger: logger}
	call := toolCall{
		params:       &remotetool.InvokeParams{},
		entry:        &ManifestEntry{ToolName: "sub_tool"},
		artifactSvc:  &artifact.ScopedService{Inner: memory.New(), Scope: "agent", Namespace: "test"},
		log:          logger,
		workDir:      workDir,
		sandboxSpan:  span,
		sandboxStart: time.Now(),
	}

	_, invokeErr := runner.finishResult(t.Context(), call, 1)

	if invokeErr == nil || invokeErr.Code != remotetool.ErrToolError {
		t.Fatalf("finishResult error = %+v, want a tool error", invokeErr)
	}
	if span.IsRecording() {
		t.Error("sandbox span still recording after finishResult returned")
	}
	if got := len(spansByPrefix(exp, spanNameSandbox)); got != 1 {
		t.Errorf("%d ended sandbox spans, want 1", got)
	}
}
