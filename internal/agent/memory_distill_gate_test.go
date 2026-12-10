// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/budget"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

func TestBackgroundExtractionGoesThroughTheDecisionGate(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	agent.cfg.AgentMemory.Decision = &AgentMemoryDecisionConfig{
		ModelAlias: "jev", Gate: agentmemory.DecisionConfig{ScreenSaves: true, FilterRecall: true},
	}
	ctx := t.Context()

	if err := agent.DistillSession(ctx, w); err == nil {
		t.Fatal("DistillSession with a save screen that cannot run = nil, want the failure so the span is retried")
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Errorf("alice's memory after an unscreened extraction = %+v, %v; want nothing saved while the screen is down", view.Entries, err)
	}
}

func TestADistillPassThatLoadedItsSpanBeforeATouchLeavesTheSessionDue(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(`{"proposals": []}`))
	ctx := t.Context()
	if err := memory.Watermarks().TouchSession(ctx, agentmemory.Watermark{
		SessionID: "s1", AgentName: "test-agent", UserID: "alice", SessionUserID: "alice", LastSeenAt: time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}

	if err := agent.DistillSession(ctx, w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}
	due, err := memory.Watermarks().DueSessions(ctx, []string{"test-agent"}, time.Now(), time.Now(), 10)
	if err != nil || len(due) != 1 {
		t.Errorf("DueSessions after a touch landed during the pass = %d sessions, %v; want the session still due", len(due), err)
	}
}

func TestOverBudgetExtractionIsDeferredNotFailed(t *testing.T) {
	t.Parallel()
	exhausted := fmt.Errorf("extraction call: %w", &budget.ExhaustedError{Tier: budget.TierUser})
	if got := deferIfOverBudget(exhausted); !errors.Is(got, agentmemory.ErrDistillDeferred) || !errors.Is(got, budget.ErrExhausted) {
		t.Errorf("deferIfOverBudget(over budget) = %v; want it marked deferred and still an exhausted-budget error", got)
	}
	broken := errors.New("model unavailable")
	if got := deferIfOverBudget(broken); errors.Is(got, agentmemory.ErrDistillDeferred) || !errors.Is(got, broken) {
		t.Errorf("deferIfOverBudget(model unavailable) = %v; want it unchanged", got)
	}
	if got := deferIfOverBudget(nil); got != nil {
		t.Errorf("deferIfOverBudget(nil) = %v, want nil", got)
	}
}

type exhaustedLLM struct{}

func (exhaustedLLM) ChatCompletion(context.Context, *llm.ChatRequest) (*llm.ChatResponse, error) {
	return nil, &budget.ExhaustedError{Tier: budget.TierUser}
}

func (exhaustedLLM) ChatCompletionStream(context.Context, *llm.ChatRequest) (<-chan llm.StreamChunk, error) {
	return nil, &budget.ExhaustedError{Tier: budget.TierUser}
}

func TestDistillingForAnOverBudgetUserReportsADeferralAndMovesNothing(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t)
	agent.svc.(*mockServices).llmMap[""] = exhaustedLLM{}
	err := agent.DistillSession(t.Context(), w)
	if !errors.Is(err, agentmemory.ErrDistillDeferred) {
		t.Fatalf("DistillSession for an over-budget user = %v, want a deferral", err)
	}
	held, getErr := memory.Watermarks().GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "test-agent", UserID: "alice"})
	if getErr != nil || !held.DistilledThrough.Equal(w.DistilledThrough) {
		t.Errorf("watermark after a deferral = %+v, %v; want it unmoved", held, getErr)
	}
}
