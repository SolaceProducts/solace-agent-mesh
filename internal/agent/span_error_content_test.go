// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"errors"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	errorCanary    = "CANARY-ERRTEXT-8c2d17"
	filenameCanary = "CANARY-FILENAME-3a90e5.csv"
)

func checkNoErrorTextLeak(t *testing.T, spans tracetest.SpanStubs) {
	t.Helper()
	if len(spans) == 0 {
		t.Fatal("got no spans, want at least one to check")
	}
	for _, s := range spans {
		if where := spanLeaks(s, errorCanary); len(where) != 0 {
			t.Errorf("error text leaked into span %q at %v, want no leak", s.Name, where)
		}
		if where := spanLeaks(s, filenameCanary); len(where) != 0 {
			t.Errorf("filename leaked into span %q at %v, want no leak", s.Name, where)
		}
		if s.Status.Code != codes.Error {
			t.Errorf("span %q status code = %v, want %v", s.Name, s.Status.Code, codes.Error)
		}
		errType := toolSpanAttrs(s)[tracing.AttrErrorType].AsString()
		if errType == "" {
			t.Errorf("span %q has an error status without error.type, want error.type set", s.Name)
		}
		if s.Status.Description != errType {
			t.Errorf("span %q status description = %q, want the error type %q", s.Name, s.Status.Description, errType)
		}
	}
}

func TestToolSpanErrorTextStaysOutOfSpansWhenCaptureIsOff(t *testing.T) {
	cases := []struct {
		name   string
		result *tool.Result
		err    error
	}{
		{"dispatch error", nil, errors.New(errorCanary)},
		{"error result", tool.Error(errorCanary), nil},
		{"failed result", &tool.Result{Status: tool.StatusFailed, Message: errorCanary}, nil},
		{"validation failure", tool.ValidationErr(errorCanary), nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installToolTestTracer(t)
			_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
			end(tc.result, tc.err)
			checkNoErrorTextLeak(t, exp.GetSpans())
		})
	}
}

func TestToolSpanKeepsErrorTextWhenCaptureIsOn(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)
	_, end := startToolSpan(t.Context(), "t", &testBuiltinTool{}, "", "c", "{}")
	end(nil, errors.New(errorCanary))

	s := exp.GetSpans()[0]
	if s.Status.Description != errorCanary {
		t.Errorf("status description = %q, want %q", s.Status.Description, errorCanary)
	}
	if len(s.Events) == 0 {
		t.Error("got no exception event, want one with capture on")
	}
}

func TestArtifactSaveSpanErrorAndFilenameStayOutOfSpansWhenCaptureIsOff(t *testing.T) {
	exp := installToolTestTracer(t)
	_, end := startArtifactSaveSpan(t.Context(), filenameCanary, "text/csv", "")
	end(&artifactCreationRecord{Filename: filenameCanary, Status: "error", ErrorMsg: errorCanary})

	spans := exp.GetSpans()
	checkNoErrorTextLeak(t, spans)
	if spans[0].Status.Description != "artifact_save_failed" {
		t.Errorf("status description = %q, want %q", spans[0].Status.Description, "artifact_save_failed")
	}
	if _, ok := toolSpanAttrs(spans[0])["sam.artifact.filename"]; ok {
		t.Error("sam.artifact.filename is set, want it absent with capture off")
	}
}

func TestArtifactSaveSpanRecordsFilenameWhenCaptureIsOn(t *testing.T) {
	exp := installToolTestTracer(t)
	tracing.SetContentCapture(true, 0)
	_, end := startArtifactSaveSpan(t.Context(), filenameCanary, "text/csv", "")
	end(&artifactCreationRecord{Filename: filenameCanary, Status: "error", ErrorMsg: errorCanary})

	s := exp.GetSpans()[0]
	attrs := toolSpanAttrs(s)
	if got := attrs["sam.artifact.filename"].AsString(); got != filenameCanary {
		t.Errorf("sam.artifact.filename = %q, want %q", got, filenameCanary)
	}
	if s.Status.Description != errorCanary {
		t.Errorf("status description = %q, want %q", s.Status.Description, errorCanary)
	}
	if got := attrs[tracing.AttrErrorType].AsString(); got != "artifact_save_failed" {
		t.Errorf("error.type = %q, want %q", got, "artifact_save_failed")
	}
}

func TestTurnSpanErrorsCarryOnlyAnErrorTypeWhenCaptureIsOff(t *testing.T) {
	failedTask := a2a.Task{Status: a2a.TaskStatus{State: a2a.TaskStateFailed}}
	cases := []struct {
		name     string
		resp     *a2a.Response
		err      error
		wantType string
	}{
		{"error", nil, errors.New(errorCanary), "task_error"},
		{"rpc error", &a2a.Response{Error: &a2a.Error{Code: -32603, Message: errorCanary}}, nil, "-32603"},
		{"rpc error without a code", &a2a.Response{Error: &a2a.Error{Message: errorCanary}}, nil, "task_error"},
		{"failed task", &a2a.Response{Result: failedTask}, nil, "task_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			exp := installTurnTestTracing(t)
			tracing.SetContentCapture(false, 0)
			agent, _, _ := newTestAgent()
			_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
			turn.finish(tc.resp, tc.err, false)

			spans := exp.GetSpans()
			checkNoErrorTextLeak(t, spans)
			if spans[0].Status.Description != tc.wantType {
				t.Errorf("status description = %q, want %q", spans[0].Status.Description, tc.wantType)
			}
		})
	}
}

func TestTurnSpanKeepsErrorTextWhenCaptureIsOn(t *testing.T) {
	exp := installTurnTestTracing(t)
	agent, _, _ := newTestAgent()
	_, turn := agent.beginTurn(t.Context(), turnInfo{taskID: "t1"})
	turn.finish(&a2a.Response{Error: &a2a.Error{Code: -32603, Message: errorCanary}}, nil, false)

	s := exp.GetSpans()[0]
	if s.Status.Description != errorCanary {
		t.Errorf("status description = %q, want %q", s.Status.Description, errorCanary)
	}
	if got := toolSpanAttrs(s)[tracing.AttrErrorType].AsString(); got != "-32603" {
		t.Errorf("error.type = %q, want %q", got, "-32603")
	}
}
