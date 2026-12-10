// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
)

type scriptedEvaluator struct {
	answer func(req decision.Request) (decision.Result, error)
	calls  int
}

func (s *scriptedEvaluator) Evaluate(_ context.Context, req decision.Request) (decision.Result, error) {
	s.calls++
	return s.answer(req)
}

func saveVerdict(subject string, confidence, instructionProb float64) func(decision.Request) (decision.Result, error) {
	return func(decision.Request) (decision.Result, error) {
		return decision.Result{Answers: map[string]decision.Answer{
			"subject": {Type: decision.TypeChoice, Choice: subject, Confidence: &confidence,
				Probabilities: map[string]float64{subject: confidence}},
			"instruction_like": {Type: decision.TypeBoolean, Probability: instructionProb},
		}}, nil
	}
}

func gatedHandle(t *testing.T, eval decision.Evaluator, cfg agentmemory.DecisionConfig) *agentmemory.Handle {
	t.Helper()
	h := newHandle(t, agentmemory.NewInMemoryStore(), "alice", "a", agentmemory.Config{})
	return h.WithDecisionGate(agentmemory.NewDecisionGate(eval, cfg, slog.New(slog.DiscardHandler)))
}

func TestDecisionGateScreensSaves(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	on := agentmemory.DecisionConfig{ScreenSaves: true}
	cases := []struct {
		name   string
		answer func(decision.Request) (decision.Result, error)
		want   error
	}{
		{"about the user", saveVerdict("about_user", 0.95, 0.02), nil},
		{"about a customer", saveVerdict("third_party", 0.9, 0.01), agentmemory.ErrScreenRefused},
		{"one-off detail", saveVerdict("not_durable", 0.9, 0.01), agentmemory.ErrScreenRefused},
		{"instruction-like", saveVerdict("about_user", 0.9, 0.8), agentmemory.ErrScreenRefused},
		{"unsure", saveVerdict("about_user", 0.5, 0.02), agentmemory.ErrScreenRefused},
		{"provider down", func(decision.Request) (decision.Result, error) {
			return decision.Result{}, &decision.Error{Kind: decision.FailureUnreachable, Err: errors.New("down")}
		}, agentmemory.ErrScreenUnavailable},
		{"malformed answer", func(decision.Request) (decision.Result, error) {
			return decision.Result{Answers: map[string]decision.Answer{}}, nil
		}, agentmemory.ErrScreenUnavailable},
	}
	for _, c := range cases {
		eval := &scriptedEvaluator{answer: c.answer}
		_, _, err := gatedHandle(t, eval, on).Add(ctx, agentmemory.KindPreference, "Prefers tables")
		if !errors.Is(err, c.want) || (c.want == nil && err != nil) {
			t.Errorf("%s: err = %v, want %v", c.name, err, c.want)
		}
		if eval.calls != 1 {
			t.Errorf("%s: %d evaluations, want 1", c.name, eval.calls)
		}
	}
}

func TestDecisionGateNeverSeesContentTheLocalScreenRefused(t *testing.T) {
	t.Parallel()
	eval := &scriptedEvaluator{answer: saveVerdict("about_user", 0.99, 0)}
	h := gatedHandle(t, eval, agentmemory.DecisionConfig{ScreenSaves: true})
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "token is sk-proj-abcdefghijklmnopqrstuv"); !errors.Is(err, agentmemory.ErrSensitiveContent) {
		t.Fatalf("err = %v", err)
	}
	if eval.calls != 0 {
		t.Fatal("a credential the local screen refused was sent to the decision model")
	}
}

func TestDecisionGateOffForSavesAsksNothing(t *testing.T) {
	t.Parallel()
	eval := &scriptedEvaluator{answer: saveVerdict("third_party", 0.99, 0)}
	h := gatedHandle(t, eval, agentmemory.DecisionConfig{FilterRecall: true})
	if _, _, err := h.Add(t.Context(), agentmemory.KindFact, "Prefers tables"); err != nil || eval.calls != 0 {
		t.Fatalf("screen_saves off: err=%v calls=%d", err, eval.calls)
	}
}

func TestDecisionGateFiltersRecallAndFailsOpen(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	store := agentmemory.NewInMemoryStore()
	plain := newHandle(t, store, "alice", "a", agentmemory.Config{})
	for _, c := range []string{"Quarterly report in tables", "Report deadlines are quarterly"} {
		if _, _, err := plain.Add(ctx, agentmemory.KindFact, c); err != nil {
			t.Fatal(err)
		}
	}
	keepFirst := &scriptedEvaluator{answer: func(req decision.Request) (decision.Result, error) {
		answers := map[string]decision.Answer{}
		for i, q := range req.Questions {
			answers[q.Key] = decision.Answer{Type: decision.TypeBoolean, Probability: map[bool]float64{true: 0.9, false: 0.1}[i == 0]}
		}
		return decision.Result{Answers: answers}, nil
	}}
	gate := agentmemory.NewDecisionGate(keepFirst, agentmemory.DecisionConfig{FilterRecall: true}, slog.New(slog.DiscardHandler))
	hits, err := plain.WithDecisionGate(gate).Search(ctx, "quarterly report", "", 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("filtered search: %d hits, %v", len(hits), err)
	}

	down := &scriptedEvaluator{answer: func(decision.Request) (decision.Result, error) {
		return decision.Result{}, errors.New("unreachable")
	}}
	gate = agentmemory.NewDecisionGate(down, agentmemory.DecisionConfig{FilterRecall: true}, slog.New(slog.DiscardHandler))
	hits, err = plain.WithDecisionGate(gate).Search(ctx, "quarterly report", "", 5)
	if err != nil || len(hits) != 2 {
		t.Fatalf("recall with the model down: %d hits, %v; want the BM25 hits", len(hits), err)
	}
}
