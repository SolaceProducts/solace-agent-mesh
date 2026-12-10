// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/decision"
	"github.com/SolaceProducts/solace-agent-mesh/internal/llm"
)

type losingAdvanceStore struct {
	agentmemory.Store
}

func (losingAdvanceStore) AdvanceWatermark(context.Context, agentmemory.WatermarkKey, time.Time, time.Time, time.Time) (bool, error) {
	return false, nil
}

func saveNoteInSession(t *testing.T, memory *agentmemory.Service, content string) agentmemory.Entry {
	t.Helper()
	ctx := t.Context()
	saved := memory.ForUser(ctx, "alice", "test-agent", agentmemory.Config{}, agentmemory.Source{SessionID: "s1", TaskID: "t1"})
	note, _, err := saved.Add(ctx, agentmemory.KindPreference, content)
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	return note
}

func TestAPassHoldingAWatermarkLoadedBeforeADeleteReadsNothingAndAddsNothing(t *testing.T) {
	t.Parallel()
	agent, mock, memory, snapshot, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	note := saveNoteInSession(t, memory, "Prefers metric units")
	if err := memory.DeleteByPerson(ctx, "alice", note.ID); err != nil {
		t.Fatalf("DeleteByPerson: %v", err)
	}

	if err := agent.DistillSession(ctx, snapshot); err != nil {
		t.Fatalf("DistillSession with a watermark loaded before the delete: %v", err)
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls by a pass that held a watermark from before the delete = %d, want 0", len(calls))
	}
	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Fatalf("alice's memory after that pass = %+v, %v; want none: the deleted note must not come back", view.Entries, err)
	}
}

func TestADeleteWhileTheExtractionCallRunsStopsThePassBeforeItWritesAnything(t *testing.T) {
	t.Parallel()
	agent, _, memory, snapshot, _ := distillFixture(t)
	ctx := t.Context()
	note := saveNoteInSession(t, memory, "Prefers metric units")
	agent.svc.(*mockServices).llmMap[""] = &scriptedLLM{chat: func(callCtx context.Context) (*llm.ChatResponse, error) {
		if err := memory.DeleteByPerson(callCtx, "alice", note.ID); err != nil {
			t.Errorf("DeleteByPerson during the extraction call: %v", err)
		}
		return extractionResponse(addPreferenceProposal), nil
	}}

	if err := agent.DistillSession(ctx, snapshot); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	view, err := memory.UserMemory(ctx, "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Fatalf("alice's memory after a delete during extraction = %+v, %v; want none: the proposals came from a transcript she had already deleted a note from", view.Entries, err)
	}
}

func TestAPassThatLosesTheWatermarkAdvanceAfterApplyingSaysSo(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	losing := agentmemory.NewService(losingAdvanceStore{Store: memoryStoreOf(agent.svc.AgentMemory())}, slog.New(slog.DiscardHandler))
	agent.svc.(*mockServices).agentMemory = losing
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	rec := findLog(logRecordsOf(t, logs), "agent memory watermark not advanced: it moved or was removed since the pass began; the notes the pass applied stay")
	if rec == nil || rec["level"] != "WARN" || rec["sessionID"] != "s1" || rec["added"] != float64(1) || rec["updated"] != float64(0) || rec["superseded"] != float64(0) {
		t.Errorf("lost-advance line = %v, want a Warn naming the session and counting the one note applied; logs: %s", rec, logs.String())
	}
}

func TestAPassThatAppliedNothingAndLosesTheAdvanceDoesNotClaimNotesStay(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(`{"proposals": []}`))
	agent.svc.(*mockServices).agentMemory = agentmemory.NewService(losingAdvanceStore{Store: memoryStoreOf(agent.svc.AgentMemory())}, slog.New(slog.DiscardHandler))
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	rec := findLog(logRecordsOf(t, logs), "agent memory watermark not advanced: it moved or was removed since the pass began")
	if rec == nil || rec["level"] != "WARN" || rec["added"] != nil {
		t.Errorf("lost-advance line = %v, want a Warn without the notes clause and without counts; logs: %s", rec, logs.String())
	}
}

type unreadableWatermarkStore struct {
	agentmemory.Store
}

func (unreadableWatermarkStore) GetWatermark(context.Context, agentmemory.WatermarkKey) (agentmemory.Watermark, error) {
	return agentmemory.Watermark{}, errors.New("database is locked")
}

func TestAPassWhoseWatermarkWasDeletedReadsNothing(t *testing.T) {
	t.Parallel()
	agent, mock, memory, snapshot, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ctx := t.Context()
	if err := memory.Watermarks().DeleteWatermark(ctx, snapshot.Key()); err != nil {
		t.Fatalf("DeleteWatermark: %v", err)
	}

	if err := agent.DistillSession(ctx, snapshot); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls by a pass whose watermark was deleted = %d, want 0", len(calls))
	}
}

func TestAPassThatCannotReReadItsWatermarkFailsAndReadsNothing(t *testing.T) {
	t.Parallel()
	agent, mock, _, snapshot, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	unreadable := agentmemory.NewService(unreadableWatermarkStore{Store: memoryStoreOf(agent.svc.AgentMemory())}, slog.New(slog.DiscardHandler))
	agent.svc.(*mockServices).agentMemory = unreadable
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), snapshot); err == nil {
		t.Fatal("DistillSession with an unreadable watermark = nil, want the error so the session stays due")
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls with an unreadable watermark = %d, want 0", len(calls))
	}
	if rec := findLog(logRecordsOf(t, logs), "agent memory pass dropped: the session's watermark moved or was removed since it was loaded"); rec != nil {
		t.Errorf("a failed read was logged as a moved watermark: %v", rec)
	}
}

func TestAPassThatAdvancesItsWatermarkLogsNoLostAdvance(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if rec := findLog(logRecordsOf(t, logs), "agent memory watermark not advanced: it moved or was removed since the pass began; the notes the pass applied stay"); rec != nil {
		t.Errorf("a pass that advanced its watermark logged %v", rec)
	}
}

type approvingDecisionModel struct {
	calls  atomic.Int32
	onCall func(call int)
}

func (m *approvingDecisionModel) Evaluate(context.Context, decision.Request) (decision.Result, error) {
	call := int(m.calls.Add(1))
	if m.onCall != nil {
		m.onCall(call)
	}
	confidence := 0.99
	return decision.Result{Answers: map[string]decision.Answer{
		"subject": {Type: decision.TypeChoice, Choice: "about_user", Confidence: &confidence,
			Probabilities: map[string]float64{"about_user": confidence}},
		"instruction_like": {Type: decision.TypeBoolean, Probability: 0},
	}}, nil
}

const threeProposals = `{"proposals": [
	{"action": "add", "scope": "user", "kind": "preference", "content": "Uses UTC for every date"},
	{"action": "add", "scope": "user", "kind": "preference", "content": "Prefers metric units"},
	{"action": "add", "scope": "user", "kind": "preference", "content": "Works from Lisbon"}]}`

func gatedDistillFixture(t *testing.T, model *approvingDecisionModel) (*Agent, *agentmemory.Service, agentmemory.Watermark) {
	t.Helper()
	agent, _, memory, w, _ := distillFixture(t, extractionResponse(threeProposals))
	agent.cfg.AgentMemory.Decision = &AgentMemoryDecisionConfig{
		ModelAlias: "jev", Gate: agentmemory.DecisionConfig{ScreenSaves: true},
	}
	agent.memoryDecisions = func() decision.Evaluator { return model }
	return agent, memory, w
}

func userNotesOf(t *testing.T, memory *agentmemory.Service) []string {
	t.Helper()
	view, err := memory.UserMemory(t.Context(), "alice", agentmemory.Config{})
	if err != nil {
		t.Fatalf("UserMemory: %v", err)
	}
	var out []string
	for _, e := range view.Entries {
		out = append(out, e.Content)
	}
	return out
}

func TestADeleteWhileTheSaveScreenRunsStopsThePassAndKeepsWhatItAlreadyWrote(t *testing.T) {
	t.Parallel()
	model := &approvingDecisionModel{}
	agent, memory, w := gatedDistillFixture(t, model)
	deleted := saveNoteInSession(t, memory, "Prefers metric units")
	model.onCall = func(call int) {
		if call == 2 {
			if err := memory.DeleteByPerson(t.Context(), "alice", deleted.ID); err != nil {
				t.Errorf("DeleteByPerson during the save screen: %v", err)
			}
		}
	}
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if got := userNotesOf(t, memory); len(got) != 1 || got[0] != "Uses UTC for every date" {
		t.Errorf("alice's memory = %v, want only the note written before the delete: the deleted note must not return and the third proposal must not be applied", got)
	}
	if calls := model.calls.Load(); calls != 2 {
		t.Errorf("save screen calls = %d, want 2: the pass stops after the screen that was running when the note was deleted", calls)
	}
	records := logRecordsOf(t, logs)
	rec := findLog(records, "agent memory pass stopped: the session's watermark moved or was removed while it applied its proposals; the notes it already wrote stay")
	if rec == nil || rec["level"] != "DEBUG" || rec["added"] != float64(1) || rec["updated"] != float64(0) || rec["superseded"] != float64(0) || rec["refused"] != float64(0) || rec["failed"] != float64(0) || rec["proposals"] != float64(3) {
		t.Errorf("stop line = %v, want a Debug counting three proposals and the one note already written; logs: %s", rec, logs.String())
	}
	if lost := findLog(records, "agent memory watermark not advanced: it moved or was removed since the pass began; the notes the pass applied stay"); lost != nil {
		t.Errorf("a stopped pass also tried to advance its watermark: %v", lost)
	}
	if done := findLog(records, "agent memory session distilled"); done != nil {
		t.Errorf("a stopped pass was logged as distilled: %v", done)
	}
	held, err := memory.Watermarks().GetWatermark(t.Context(), w.Key())
	if err != nil || !held.DistilledThrough.After(w.DistilledThrough.Add(time.Hour)) {
		t.Errorf("watermark after the stop = %+v, %v; want it where the delete's skip put it, not moved back or on by the pass", held, err)
	}
}

func TestAPassWithASaveScreenAndNoDeleteAppliesEveryProposal(t *testing.T) {
	t.Parallel()
	model := &approvingDecisionModel{}
	agent, memory, w := gatedDistillFixture(t, model)

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if got := userNotesOf(t, memory); len(got) != 3 {
		t.Errorf("alice's memory = %v, want all three proposals", got)
	}
	if calls := model.calls.Load(); calls != 3 {
		t.Errorf("save screen calls = %d, want 3", calls)
	}
}

type secondReadFailingStore struct {
	agentmemory.Store
	reads atomic.Int32
}

func (s *secondReadFailingStore) GetWatermark(ctx context.Context, key agentmemory.WatermarkKey) (agentmemory.Watermark, error) {
	if s.reads.Add(1) == 2 {
		return agentmemory.Watermark{}, errors.New("database is locked")
	}
	return s.Store.GetWatermark(ctx, key)
}

type advanceFailingStore struct {
	agentmemory.Store
}

func (advanceFailingStore) AdvanceWatermark(context.Context, agentmemory.WatermarkKey, time.Time, time.Time, time.Time) (bool, error) {
	return false, errors.New("database is locked")
}

func TestAPassWhoseSecondWatermarkReadFailsWritesNothingAndFails(t *testing.T) {
	t.Parallel()
	agent, mock, memory, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	flaky := &secondReadFailingStore{Store: memoryStoreOf(agent.svc.AgentMemory())}
	agent.svc.(*mockServices).agentMemory = agentmemory.NewService(flaky, slog.New(slog.DiscardHandler))

	if err := agent.DistillSession(t.Context(), w); err == nil {
		t.Fatal("DistillSession whose re-read before applying fails = nil, want the error so the session stays due")
	}

	if calls := mock.getCalls(); len(calls) != 1 {
		t.Errorf("extraction calls = %d, want the one made before the failing read", len(calls))
	}
	if got := userNotesOf(t, memory); len(got) != 0 {
		t.Errorf("alice's memory = %v, want nothing written when the pass cannot tell whether it is current", got)
	}
}

func TestAPassWhoseSnapshotIsNewerThanTheStoredWatermarkIsDropped(t *testing.T) {
	t.Parallel()
	agent, mock, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	ahead := w
	ahead.DistilledThrough = w.DistilledThrough.Add(time.Minute)

	if err := agent.DistillSession(t.Context(), ahead); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	if calls := mock.getCalls(); len(calls) != 0 {
		t.Errorf("extraction calls by a pass whose snapshot differs from the stored watermark = %d, want 0", len(calls))
	}
}

func TestAFailedWatermarkAdvanceIsAnErrorAndNotALostAdvance(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	agent.svc.(*mockServices).agentMemory = agentmemory.NewService(advanceFailingStore{Store: memoryStoreOf(agent.svc.AgentMemory())}, slog.New(slog.DiscardHandler))
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err == nil {
		t.Fatal("DistillSession whose advance fails = nil, want the error")
	}

	if rec := findLog(logRecordsOf(t, logs), "agent memory watermark not advanced: it moved or was removed since the pass began; the notes the pass applied stay"); rec != nil {
		t.Errorf("a failed advance was logged as a lost one: %v", rec)
	}
}

func TestTheLostAdvanceWarnCarriesTheAgentNameOnce(t *testing.T) {
	t.Parallel()
	agent, _, _, w, _ := distillFixture(t, extractionResponse(addPreferenceProposal))
	agent.svc.(*mockServices).agentMemory = agentmemory.NewService(losingAdvanceStore{Store: memoryStoreOf(agent.svc.AgentMemory())}, slog.New(slog.DiscardHandler))
	var raw bytes.Buffer
	agent.logger = slog.New(slog.NewJSONHandler(&raw, &slog.HandlerOptions{Level: slog.LevelDebug})).With("agentName", "test-agent")

	if err := agent.DistillSession(t.Context(), w); err != nil {
		t.Fatalf("DistillSession: %v", err)
	}

	for line := range strings.SplitSeq(strings.TrimSpace(raw.String()), "\n") {
		if strings.Contains(line, "watermark not advanced") && strings.Count(line, `"agentName"`) != 1 {
			t.Errorf("lost-advance line %s carries agentName %d times, want once", line, strings.Count(line, `"agentName"`))
		}
	}
}

type thirdReadFailingStore struct {
	agentmemory.Store
	reads atomic.Int32
}

func (s *thirdReadFailingStore) GetWatermark(ctx context.Context, key agentmemory.WatermarkKey) (agentmemory.Watermark, error) {
	if s.reads.Add(1) >= 3 {
		return agentmemory.Watermark{}, errors.New("database is locked")
	}
	return s.Store.GetWatermark(ctx, key)
}

func TestAPassWhoseGuardCannotReadTheWatermarkFailsStopsPayingForSaveScreensAndLeavesTheSessionDue(t *testing.T) {
	t.Parallel()
	model := &approvingDecisionModel{}
	agent, _, w := gatedDistillFixture(t, model)
	flaky := &thirdReadFailingStore{Store: memoryStoreOf(agent.svc.AgentMemory())}
	agent.svc.(*mockServices).agentMemory = agentmemory.NewService(flaky, slog.New(slog.DiscardHandler))
	logs := capturedLogs(agent)

	if err := agent.DistillSession(t.Context(), w); err == nil {
		t.Fatal("DistillSession whose guard cannot read the watermark = nil, want the error")
	}

	if calls := model.calls.Load(); calls != 1 {
		t.Errorf("save screen calls = %d, want 1: the pass stops at the first guard failure", calls)
	}
	view, err := agentmemory.NewService(flaky.Store, slog.New(slog.DiscardHandler)).UserMemory(t.Context(), "alice", agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 {
		t.Errorf("alice's memory = %+v, %v; want nothing written", view.Entries, err)
	}
	due, err := flaky.DueSessions(t.Context(), []string{"test-agent"}, time.Now(), time.Now(), 10)
	if err != nil || len(due) != 1 {
		t.Errorf("DueSessions = %d, %v; want the session still due", len(due), err)
	}
	records := logRecordsOf(t, logs)
	for _, msg := range []string{
		"agent memory pass dropped: the session's watermark moved or was removed since it was loaded",
		"agent memory pass stopped: the session's watermark moved or was removed while it applied its proposals; the notes it already wrote stay",
	} {
		if rec := findLog(records, msg); rec != nil {
			t.Errorf("a failed read was logged as %q", msg)
		}
	}
}
