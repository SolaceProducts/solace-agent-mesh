// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
)

type failingEvaluator struct{ err error }

func (f failingEvaluator) Evaluate(context.Context, decision.Request) (decision.Result, error) {
	return decision.Result{}, f.err
}

func TestAnUnavailableScreenKeepsTheProvidersTextOutOfItsMessageButNotOutOfItsChain(t *testing.T) {
	t.Parallel()
	const canary = "PROVIDER-ECHO-the-note-said-my-salary-is-1234"
	cause := &decision.Error{Kind: decision.FailureUnreachable, Err: errors.New("provider said: " + canary)}
	gate := agentmemory.NewDecisionGate(failingEvaluator{err: cause}, agentmemory.DecisionConfig{ScreenSaves: true}, slog.New(slog.DiscardHandler))

	err := gate.ScreenSave(t.Context(), agentmemory.ScopeUser, "My salary is 1234")

	if !errors.Is(err, agentmemory.ErrScreenUnavailable) {
		t.Fatalf("ScreenSave = %v, want ErrScreenUnavailable", err)
	}
	if strings.Contains(err.Error(), canary) {
		t.Errorf("the message %q carries the provider's text", err.Error())
	}
	if !strings.Contains(err.Error(), string(decision.FailureUnreachable)) {
		t.Errorf("the message %q does not name the failure kind", err.Error())
	}
	if !errors.Is(err, cause) {
		t.Error("the cause left the chain, so a budget refusal could no longer be told from an outage")
	}
}
