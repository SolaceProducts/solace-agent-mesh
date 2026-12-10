// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"log/slog"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
)

const outOfCredits = "Agent error: out of credits"

func totalsTrial(errMsg string, scores ...*store.EvalRunScore) *store.EvalRunResultWithScores {
	reply := "pong"
	res := &store.EvalRunResult{AgentResponse: &reply}
	if errMsg != "" {
		res.ErrorMessage = &errMsg
	}
	return &store.EvalRunResultWithScores{EvalRunResult: res, Scores: scores}
}

func totalsScore(evaluatorID string, errored bool) *store.EvalRunScore {
	score := 1.0
	if errored {
		score = 0
	}
	return &store.EvalRunScore{EvaluatorID: evaluatorID, Score: score, Errored: &errored}
}

func TestRunFinalStatusFollowsWhatTheTrialsAndJudgesDid(t *testing.T) {
	t.Parallel()
	judge := &store.EvalEvaluator{ID: "judge", Type: evaluatorTypeLLMJudge}
	heuristic := &store.EvalEvaluator{ID: "contains", Type: evaluatorTypeHeuristic}
	exp := &store.EvalExperiment{TargetType: store.EvalTargetTypeAgent}

	for _, tc := range []struct {
		name       string
		evaluators []*store.EvalEvaluator
		rows       []*store.EvalRunResultWithScores
		want       string
	}{
		{
			name:       "every trial replied and was graded",
			evaluators: []*store.EvalEvaluator{judge},
			rows:       []*store.EvalRunResultWithScores{totalsTrial("", totalsScore("judge", false)), totalsTrial("", totalsScore("judge", false))},
			want:       StatusCompleted,
		},
		{
			name:       "every trial replied but every judge call failed, so nothing was graded",
			evaluators: []*store.EvalEvaluator{judge},
			rows:       []*store.EvalRunResultWithScores{totalsTrial("", totalsScore("judge", true)), totalsTrial("", totalsScore("judge", true))},
			want:       StatusFailed,
		},
		{
			name:       "some trials errored and the judge failed on the ones that replied",
			evaluators: []*store.EvalEvaluator{judge},
			rows:       []*store.EvalRunResultWithScores{totalsTrial(outOfCredits), totalsTrial("", totalsScore("judge", true))},
			want:       StatusFailed,
		},
		{
			name:       "a score on an errored trial grades the error text, not a reply",
			evaluators: []*store.EvalEvaluator{heuristic},
			rows: []*store.EvalRunResultWithScores{
				totalsTrial(outOfCredits, totalsScore("contains", false)),
				totalsTrial("", totalsScore("contains", true)),
			},
			want: StatusFailed,
		},
		{
			name:       "every trial errored",
			evaluators: []*store.EvalEvaluator{judge},
			rows:       []*store.EvalRunResultWithScores{totalsTrial(outOfCredits), totalsTrial(outOfCredits)},
			want:       StatusFailed,
		},
		{
			name:       "one trial graded while the others failed stays a run with warnings",
			evaluators: []*store.EvalEvaluator{judge},
			rows: []*store.EvalRunResultWithScores{
				totalsTrial("", totalsScore("judge", false)),
				totalsTrial("", totalsScore("judge", true)),
				totalsTrial(outOfCredits),
			},
			want: StatusCompletedWithWarnings,
		},
		{
			name:       "one evaluator graded while another's judge failed stays a run with warnings",
			evaluators: []*store.EvalEvaluator{judge, heuristic},
			rows:       []*store.EvalRunResultWithScores{totalsTrial("", totalsScore("judge", true), totalsScore("contains", false))},
			want:       StatusCompletedWithWarnings,
		},
		{
			name:       "a trial that replied but has no score rows was not graded",
			evaluators: []*store.EvalEvaluator{judge},
			rows:       []*store.EvalRunResultWithScores{totalsTrial("")},
			want:       StatusFailed,
		},
		{
			name: "a run whose evaluator list is missing or unreadable graded nothing",
			rows: []*store.EvalRunResultWithScores{totalsTrial("")},
			want: StatusFailed,
		},
		{
			name:       "a run with no trials completes",
			evaluators: []*store.EvalEvaluator{judge},
			want:       StatusCompleted,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := totalRows(tc.rows, exp, tc.evaluators, slog.New(slog.DiscardHandler)).finalStatus()
			if got != tc.want {
				t.Errorf("totalRows(...).finalStatus() = %q, want %q", got, tc.want)
			}
		})
	}
}
