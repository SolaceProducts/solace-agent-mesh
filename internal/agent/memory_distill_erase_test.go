// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestDistillingAfterAnEraseNeverWritesWhatWasSaidBeforeIt(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal), extractionResponse(addPreferenceProposal))
	ctx := t.Context()

	if _, err := memory.Erase(ctx, "alice"); err != nil {
		t.Fatalf("Erase(alice): %v", err)
	}
	if err := agent.DistillSession(ctx, w); err != nil {
		t.Fatalf("DistillSession with a watermark loaded before the erasure: %v", err)
	}
	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls over conversation from before the erasure = %d, want 0", len(calls))
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Fatalf("alice's memory after distilling pre-erasure messages = %+v, %v; want none", view.Entries, err)
	}
}

func TestDistillingAfterAnEraseStillLearnsWhatWasSaidAfterIt(t *testing.T) {
	t.Parallel()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	if _, err := memory.Erase(ctx, "alice"); err != nil {
		t.Fatalf("Erase(alice): %v", err)
	}
	later := time.Now().Add(time.Minute)
	sess, err := agent.svc.Sessions().Get(ctx, "test-agent", "alice", "s1")
	if err != nil || sess == nil {
		t.Fatalf("Get(s1) = %v, %v", sess, err)
	}
	sess.Messages = append(sess.Messages, session.Message{Role: "user", Content: "Use metric units from now on.", Timestamp: later})
	if saveErr := agent.svc.Sessions().Save(ctx, sess); saveErr != nil {
		t.Fatalf("Save(s1): %v", saveErr)
	}

	retouched := w
	retouched.DistilledThrough = sess.Messages[0].Timestamp.Add(time.Minute)
	if touchErr := memory.Watermarks().TouchSession(ctx, retouched); touchErr != nil {
		t.Fatalf("TouchSession after the erasure: %v", touchErr)
	}
	reloaded, err := memory.Watermarks().GetWatermark(ctx, w.Key())
	if err != nil {
		t.Fatalf("GetWatermark after the erasure: %v", err)
	}

	if distillErr := agent.DistillSession(ctx, reloaded); distillErr != nil {
		t.Fatalf("DistillSession: %v", distillErr)
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 1 {
		t.Fatalf("alice's memory after distilling a message said after the erasure = %+v, %v; want the note", view.Entries, err)
	}
}
