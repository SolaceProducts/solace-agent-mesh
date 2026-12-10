// Copyright Solace Corporation
//
// Use of this software is governed by the Apache License, Version 2.0
// (Apache-2.0) included in the LICENSE-APACHE file.

package samtoolsdk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/spanrelay"
)

const (
	traceTestTraceID = "0af7651916cd43dd8448eb211c80319c"
	traceTestSpanID  = "b7ad6b7169203331"
)

type traceParams struct {
	URL string `json:"url" desc:"The URL to fetch"`
}

func traceHandler(ctx context.Context, p traceParams, _ *ToolContext) (*Result, error) {
	ctx, span := tracing.Tracer().Start(ctx, "tool.work")
	defer span.End()
	if p.URL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL+"/secret/path?token=abc", nil)
		if err != nil {
			return nil, err
		}
		resp, err := tracing.Transport(nil, tracing.TransportOptions{}).RoundTrip(req)
		if err != nil {
			return nil, err
		}
		_ = resp.Body.Close()
	}
	return OK("done"), nil
}

func runTraceTool(t *testing.T, trace *spanrelay.Config, url string) map[string]json.RawMessage {
	t.Helper()
	t.Cleanup(func() {
		tracing.SetContentCapture(false, 0)
		tracing.SetTraceContextPropagation(true)
	})
	tmpDir := t.TempDir()
	resultFile := filepath.Join(tmpDir, "result.json")
	args := runnerArgs{
		ToolName:   "trace",
		Args:       map[string]any{"url": url},
		ResultFile: resultFile,
		OutputDir:  tmpDir,
	}
	if trace != nil {
		traceData, marshalErr := json.Marshal(trace)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		args.Trace = traceData
	}
	argsData, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	argsFile := filepath.Join(tmpDir, "runner_args.json")
	if err = os.WriteFile(argsFile, argsData, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = execute([]*ToolDef{NewTool("trace", "Traces", traceHandler)}, argsFile); err != nil {
		t.Fatalf("execute: %v", err)
	}
	data, err := os.ReadFile(resultFile)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("parse result: %v", err)
	}
	return raw
}

func traceConfig(capture bool) *spanrelay.Config {
	return &spanrelay.Config{
		TraceParent:           "00-" + traceTestTraceID + "-" + traceTestSpanID + "-01",
		CaptureContent:        capture,
		ContentMaxBytes:       1024,
		PropagateTraceContext: true,
	}
}

func TestExecute_TraceWritesSpansUnderTheSandboxSpan(t *testing.T) {
	raw := runTraceTool(t, traceConfig(false), "")

	var spans []spanrelay.Span
	if err := json.Unmarshal(raw["spans"], &spans); err != nil {
		t.Fatalf("spans: %v (raw %s)", err, raw["spans"])
	}
	if len(spans) != 1 {
		t.Fatalf("spans = %+v, want exactly tool.work", spans)
	}
	got := spans[0]
	if got.Name != "tool.work" || got.TraceID != traceTestTraceID || got.ParentSpanID != traceTestSpanID {
		t.Errorf("span = %+v, want tool.work in trace %s under %s", got, traceTestTraceID, traceTestSpanID)
	}
	if _, ok := raw["spans_dropped"]; ok {
		t.Errorf("spans_dropped present with nothing dropped: %s", raw["spans_dropped"])
	}
	if string(raw["error"]) != `""` {
		t.Errorf("error = %s, want empty", raw["error"])
	}
}

func TestExecute_WithoutTraceWritesNoSpansKeys(t *testing.T) {
	raw := runTraceTool(t, nil, "")

	for _, key := range []string{"spans", "spans_dropped"} {
		if _, ok := raw[key]; ok {
			t.Errorf("result.json has %q without a trace config", key)
		}
	}
	if len(raw) != 2 {
		t.Errorf("result.json has %d keys, want only result and error", len(raw))
	}
}

func TestExecute_TraceWithCaptureOffRecordsTheOriginOnly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("traceparent") == "" {
			t.Error("tool request carried no traceparent")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	raw := runTraceTool(t, traceConfig(false), srv.URL)

	var spans []spanrelay.Span
	if err := json.Unmarshal(raw["spans"], &spans); err != nil {
		t.Fatal(err)
	}
	var urlFull string
	var httpParent string
	var workID string
	for _, s := range spans {
		if s.Name == "tool.work" {
			workID = s.SpanID
		}
		if s.Name == "POST" {
			httpParent = s.ParentSpanID
			for _, a := range s.Attributes {
				if a.Key == tracing.AttrURLFull {
					_ = json.Unmarshal(a.Value, &urlFull)
				}
			}
		}
	}
	if urlFull != srv.URL {
		t.Errorf("url.full = %q, want the origin %q only", urlFull, srv.URL)
	}
	if httpParent != workID || workID == "" {
		t.Errorf("POST parent = %q, want the tool.work span %q", httpParent, workID)
	}
}

func TestExecute_TraceWithCaptureOnKeepsThePathWithoutTheQuery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	raw := runTraceTool(t, traceConfig(true), srv.URL)

	var spans []spanrelay.Span
	if err := json.Unmarshal(raw["spans"], &spans); err != nil {
		t.Fatal(err)
	}
	var urlFull string
	for _, s := range spans {
		for _, a := range s.Attributes {
			if a.Key == tracing.AttrURLFull {
				_ = json.Unmarshal(a.Value, &urlFull)
			}
		}
	}
	if want := srv.URL + "/secret/path"; urlFull != want {
		t.Errorf("url.full = %q, want %q", urlFull, want)
	}
}

func TestExecute_TraceErrorResultStillCarriesSpans(t *testing.T) {
	raw := runTraceTool(t, traceConfig(false), "http://127.0.0.1:1")

	if string(raw["error"]) == `""` {
		t.Fatal("expected a tool error for an unreachable URL")
	}
	var spans []spanrelay.Span
	if err := json.Unmarshal(raw["spans"], &spans); err != nil || len(spans) < 2 {
		t.Fatalf("spans = %s (err %v), want tool.work and the failed POST", raw["spans"], err)
	}
}
