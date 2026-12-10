// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/observability/tracing/tracingtest"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const scoreSpanTraceID = "0123456789abcdef0123456789abcdef"

type chatSpanJudge struct {
	content string
	err     error
}

func (j *chatSpanJudge) JudgeScore(ctx context.Context, _, _, _ string, _ *llm.SpendAttribution) (string, error) {
	_, span := tracing.Tracer().Start(ctx, tracing.OperationChat)
	span.End()
	return j.content, j.err
}

func llmJudgeEvaluator() *store.EvalEvaluator {
	cs := `{"Yes": 1.0, "No": 0.0}`
	model := "gpt-4o"
	tmpl := "User: {{Prompt}}\nResponse: {{Response}}"
	return &store.EvalEvaluator{Name: "qa", Type: "llm_judge", Model: &model, PromptTemplate: &tmpl, ChoiceScores: &cs}
}

func spansByName(spans tracetest.SpanStubs) map[string]tracetest.SpanStub {
	out := make(map[string]tracetest.SpanStub, len(spans))
	for _, s := range spans {
		out[s.Name] = s
	}
	return out
}

func TestScoreResult_LLMJudgeStartsRootSpanThatParentsTheChatSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	in := ScoreInputs{
		Evaluator: llmJudgeEvaluator(),
		Prompt:    "Q?",
		Response:  "A response.",
		Spend:     &llm.SpendAttribution{TaskID: "task-1", TraceID: "01234567-89ab-cdef-0123-456789abcdef"},
	}

	out := ScoreResult(context.Background(), nil, in, &chatSpanJudge{content: `{"choice": "A", "reasoning": "ok"}`})
	if out.Errored {
		t.Fatalf("ScoreResult errored: %+v", out)
	}

	spans := spansByName(exp.GetSpans())
	root, ok := spans["sam.eval.score llm_judge"]
	if !ok {
		t.Fatalf("spans = %v, want sam.eval.score llm_judge", exp.GetSpans().Snapshots())
	}
	chat, ok := spans[tracing.OperationChat]
	if !ok {
		t.Fatal("no chat span recorded")
	}
	if root.Parent.IsValid() {
		t.Errorf("root span has parent %v, want none", root.Parent)
	}
	if root.SpanKind != trace.SpanKindInternal {
		t.Errorf("root span kind = %v, want internal", root.SpanKind)
	}
	if got := root.SpanContext.TraceID().String(); got != scoreSpanTraceID {
		t.Errorf("trace id = %s, want %s", got, scoreSpanTraceID)
	}
	if chat.Parent.SpanID() != root.SpanContext.SpanID() {
		t.Errorf("chat parent = %s, want root %s", chat.Parent.SpanID(), root.SpanContext.SpanID())
	}
	attrs := map[string]string{}
	for _, kv := range root.Attributes {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	if attrs[tracing.AttrSAMTaskID] != "task-1" {
		t.Errorf("%s = %q, want task-1", tracing.AttrSAMTaskID, attrs[tracing.AttrSAMTaskID])
	}
	if attrs[tracing.AttrSAMTraceID] != "01234567-89ab-cdef-0123-456789abcdef" {
		t.Errorf("%s = %q, want the task trace id", tracing.AttrSAMTraceID, attrs[tracing.AttrSAMTraceID])
	}
}

func TestScoreResult_LLMJudgeWithoutSAMTraceIDMintsOne(t *testing.T) {
	exp := tracingtest.Install(t)
	in := ScoreInputs{Evaluator: llmJudgeEvaluator(), Prompt: "Q?", Response: "A response."}

	ScoreResult(context.Background(), nil, in, &chatSpanJudge{content: `{"choice": "A"}`})

	root, ok := spansByName(exp.GetSpans())["sam.eval.score llm_judge"]
	if !ok {
		t.Fatal("no root span recorded")
	}
	if !root.SpanContext.TraceID().IsValid() {
		t.Error("root span has no valid trace id")
	}
}

func TestScoreResult_ErroredJudgeMarksRootSpanError(t *testing.T) {
	exp := tracingtest.Install(t)
	in := ScoreInputs{Evaluator: llmJudgeEvaluator(), Prompt: "Q?", Response: "A response."}

	out := ScoreResult(context.Background(), nil, in, &chatSpanJudge{err: errors.New("provider down")})
	if !out.Errored {
		t.Fatalf("ScoreResult did not error: %+v", out)
	}

	root, ok := spansByName(exp.GetSpans())["sam.eval.score llm_judge"]
	if !ok {
		t.Fatal("no root span recorded")
	}
	if root.Status.Code != codes.Error {
		t.Errorf("root status = %v, want Error", root.Status.Code)
	}
}

func TestScoreResult_HeuristicEvaluatorStartsNoSpan(t *testing.T) {
	exp := tracingtest.Install(t)
	htype := "valid_json"
	in := ScoreInputs{
		Evaluator: &store.EvalEvaluator{Name: "vj", Type: "heuristic", HeuristicType: &htype},
		Prompt:    "p",
		Response:  `{"k": 1}`,
	}

	ScoreResult(context.Background(), nil, in, nil)

	if got := exp.GetSpans(); len(got) != 0 {
		t.Errorf("recorded %d spans for a heuristic evaluator, want 0", len(got))
	}
}

func TestScoreResult_ParentSpanIsKeptWhenOneExists(t *testing.T) {
	exp := tracingtest.Install(t)
	ctx, parent := tracing.Tracer().Start(context.Background(), "outer")
	in := ScoreInputs{Evaluator: llmJudgeEvaluator(), Prompt: "Q?", Response: "A response."}

	ScoreResult(ctx, nil, in, &chatSpanJudge{content: `{"choice": "A"}`})
	parent.End()

	root, ok := spansByName(exp.GetSpans())["sam.eval.score llm_judge"]
	if !ok {
		t.Fatal("no score span recorded")
	}
	if root.Parent.SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("score span parent = %s, want outer %s", root.Parent.SpanID(), parent.SpanContext().SpanID())
	}
}

func TestScoreInSpan_EndsTheSpanWhenTheScorerPanics(t *testing.T) {
	exp := tracingtest.Install(t)
	in := ScoreInputs{Evaluator: llmJudgeEvaluator(), Prompt: "Q?", Response: "A response."}

	func() {
		defer func() {
			if recover() == nil {
				t.Error("scoreInSpan swallowed the scorer's panic, want it re-raised")
			}
		}()
		scoreInSpan(context.Background(), in, func(context.Context) ScoreOutput { panic("scorer exploded") })
	}()

	root, ok := spansByName(exp.GetSpans())["sam.eval.score llm_judge"]
	if !ok {
		t.Fatal("score span was never exported after the scorer panicked")
	}
	if root.Status.Code != codes.Error {
		t.Errorf("score span status = %v, want Error", root.Status.Code)
	}
}
