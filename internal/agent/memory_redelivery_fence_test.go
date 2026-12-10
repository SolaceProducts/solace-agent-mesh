// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agent

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
)

func newRedeliveryMemoryAgent(t *testing.T, durable, memoryOn bool) (*Agent, *memSessionStore, *agentmemory.Service) {
	t.Helper()
	agent, _, memory := newMemoryTestAgent(t, memoryOn)
	svc := agent.svc.(*mockServices)
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyAgentMemory, Default: memoryOn})
	reg.Register(features.Definition{Key: features.KeyDurableTaskResume, Default: durable})
	svc.featureRegistry = reg
	if durable {
		agent.checkpoints = newTaskCheckpointer(svc, agent.cfg.Name, newTestAgentBackstops(), agent.logger)
		if agent.checkpoints == nil {
			t.Fatal("expected durable resume to be enabled")
		}
	}
	store, ok := svc.sessions.(*memSessionStore)
	if !ok {
		t.Fatalf("session store is %T, want *memSessionStore", svc.sessions)
	}
	return agent, store, memory
}

func seedRedeliverySession(t *testing.T, agent *Agent, store *memSessionStore) {
	t.Helper()
	sess := &session.Session{AppName: agent.cfg.Name, UserID: "user-1", SessionID: "ctx-1", ContextID: "ctx-1"}
	if err := store.Create(t.Context(), sess); err != nil {
		t.Fatalf("seed session: %v", err)
	}
}

func seedRowsOf(t *testing.T, agent *Agent, store *memSessionStore, taskID string, at time.Time, rows ...session.Message) {
	t.Helper()
	rows = slices.Clone(rows)
	for i := range rows {
		rows[i].TaskID = taskID
		rows[i].Timestamp = at.Add(time.Duration(i) * time.Second)
	}
	if err := store.AppendMessages(t.Context(), agent.cfg.Name, "user-1", "ctx-1", rows); err != nil {
		t.Fatalf("seed rows: %v", err)
	}
}

func redeliver(t *testing.T, agent *Agent) (*TaskExecutionState, *taskRunContext) {
	t.Helper()
	state, rc, early, err := agent.setupTask(t.Context(), continuedTaskID, newUserMessage("hello"),
		a2a.UserProperties{ClientID: "user-1", UserID: "user-1"}, taskDelivery{redelivered: true})
	if err != nil || early != nil {
		t.Fatalf("setupTask = %v, %+v", err, early)
	}
	return state, rc
}

var redeliveredRows = map[string][]session.Message{
	"it continues from its stored turns": {
		{Role: "user", Content: "hello"},
		{Role: "assistant", ToolCalls: []session.ToolCall{{ID: "c1", Name: "memory_search", Arguments: "{}"}}},
		{Role: "tool", Content: "nothing found", ToolCallResult: session.ToolCallResult{ToolCallID: "c1", ToolName: "memory_search"}},
	},
	"it runs again after a failure": {
		{Role: "user", Content: "hello"},
		{Role: "assistant", Content: failedTaskMarkerContent},
	},
	"it only has its question stored": {
		{Role: "user", Content: "hello"},
	},
}

func TestARedeliveredTaskKeepsTheErasureFenceOfItsFirstDelivery(t *testing.T) {
	t.Parallel()
	for _, durable := range []bool{true, false} {
		for name, rows := range redeliveredRows {
			t.Run(map[bool]string{true: "durable resume on, ", false: "durable resume off, "}[durable]+name, func(t *testing.T) {
				t.Parallel()
				agent, store, memory := newRedeliveryMemoryAgent(t, durable, true)
				firstStored := time.Now().Add(-time.Minute)
				seedRedeliverySession(t, agent, store)
				seedRowsOf(t, agent, store, continuedTaskID, firstStored, rows...)
				if _, err := memory.Erase(t.Context(), "user-1"); err != nil {
					t.Fatalf("Erase: %v", err)
				}

				state, rc := redeliver(t, agent)

				if state.CreatedAt.Sub(firstStored).Abs() > 500*time.Millisecond {
					t.Errorf("CreatedAt of the redelivered task = %v, want the time its first row was stored, %v", state.CreatedAt, firstStored)
				}
				if _, _, saveErr := rc.toolCtx.AgentMemory.Add(t.Context(), agentmemory.KindFact, "Lives in Lisbon"); !errors.Is(saveErr, agentmemory.ErrErased) {
					t.Errorf("a save after the user erased and the task was redelivered = %v, want ErrErased", saveErr)
				}
			})
		}
	}
}

func TestARedeliveredTaskOfAnAgentWithMemoryOffKeepsMainsTimestamps(t *testing.T) {
	t.Parallel()
	for _, durable := range []bool{true, false} {
		for name, rows := range redeliveredRows {
			t.Run(map[bool]string{true: "durable resume on, ", false: "durable resume off, "}[durable]+name, func(t *testing.T) {
				t.Parallel()
				agent, store, _ := newRedeliveryMemoryAgent(t, durable, false)
				seedRedeliverySession(t, agent, store)
				seedRowsOf(t, agent, store, continuedTaskID, time.Now().Add(-time.Minute), rows...)

				state, _ := redeliver(t, agent)

				if time.Since(state.CreatedAt) > 10*time.Second {
					t.Errorf("CreatedAt = %v on a redelivery of an agent with memory off, want now, as on main", state.CreatedAt)
				}
			})
		}
	}
}

func TestARedeliveredTaskStartsAtItsOwnFirstRowAndNotAnotherTasks(t *testing.T) {
	t.Parallel()
	agent, store, _ := newRedeliveryMemoryAgent(t, false, true)
	seedRedeliverySession(t, agent, store)
	seedRowsOf(t, agent, store, "an-earlier-task", time.Now().Add(-time.Hour), session.Message{Role: "user", Content: "an old question"})
	ownStart := time.Now().Add(-time.Minute)
	seedRowsOf(t, agent, store, continuedTaskID, ownStart, session.Message{Role: "user", Content: "hello"})

	state, _ := redeliver(t, agent)

	if state.CreatedAt.Sub(ownStart).Abs() > 500*time.Millisecond {
		t.Errorf("CreatedAt = %v, want the redelivered task's own first row (%v), not an earlier task's", state.CreatedAt, ownStart)
	}
}

func TestARedeliveredTaskWithNothingStoredStartsNow(t *testing.T) {
	t.Parallel()
	for _, durable := range []bool{true, false} {
		t.Run(map[bool]string{true: "durable resume on", false: "durable resume off"}[durable], func(t *testing.T) {
			t.Parallel()
			agent, _, _ := newRedeliveryMemoryAgent(t, durable, true)

			state, _ := redeliver(t, agent)

			if time.Since(state.CreatedAt) > 10*time.Second {
				t.Errorf("CreatedAt = %v, want now: no row was stored, so the task never started before", state.CreatedAt)
			}
		})
	}
}

func TestAStoredRowFromTheFutureNeverMakesATaskStartLater(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		stored time.Time
		want   time.Time
	}{
		{"an earlier row", now.Add(-time.Minute), now.Add(-time.Minute)},
		{"a row from the future", now.Add(time.Minute), now},
		{"no row", time.Time{}, now},
	}
	for _, tc := range cases {
		if got := earlierOf(now, tc.stored); !got.Equal(tc.want) {
			t.Errorf("%s: earlierOf = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestAFirstDeliveryStartsNowWhateverTheSessionHolds(t *testing.T) {
	t.Parallel()
	agent, store, _ := newRedeliveryMemoryAgent(t, false, true)
	seedRedeliverySession(t, agent, store)
	seedRowsOf(t, agent, store, continuedTaskID, time.Now().Add(-time.Minute), session.Message{Role: "user", Content: "hello"})

	state, _, early, err := agent.setupTask(t.Context(), continuedTaskID, newUserMessage("hello"),
		a2a.UserProperties{ClientID: "user-1", UserID: "user-1"}, taskDelivery{})
	if err != nil || early != nil {
		t.Fatalf("setupTask = %v, %+v", err, early)
	}

	if time.Since(state.CreatedAt) > 10*time.Second {
		t.Errorf("CreatedAt = %v on a first delivery, want now", state.CreatedAt)
	}
}

func redeliveryStartLines(t *testing.T, rowsAt time.Time, rows ...session.Message) (debug, warn map[string]any) {
	t.Helper()
	agent, store, _ := newRedeliveryMemoryAgent(t, false, true)
	logs := capturedLogs(agent)
	seedRedeliverySession(t, agent, store)
	if len(rows) > 0 {
		for i := range rows {
			rows[i].TaskID = continuedTaskID
			rows[i].Timestamp = rowsAt
		}
		if err := store.AppendMessages(t.Context(), agent.cfg.Name, "user-1", "ctx-1", rows); err != nil {
			t.Fatalf("seed rows: %v", err)
		}
	}
	redeliver(t, agent)
	records := logRecordsOf(t, logs)
	return findLog(records, "redelivered task starts now: no stored row has a usable time"), findLog(records, "redelivered task starts now: its first stored row is in the future")
}

func TestARedeliveredTaskThatStartsNowBecauseNoStoredRowHasAUsableTimeSaysSo(t *testing.T) {
	t.Parallel()
	debug, warn := redeliveryStartLines(t, time.Time{}, session.Message{Role: "user", Content: "hello"})
	if debug == nil || debug["level"] != "DEBUG" || debug["taskID"] != continuedTaskID {
		t.Errorf("zero-time line = %v, want a Debug line naming the task", debug)
	}
	if warn != nil {
		t.Errorf("a row with no time logged the future-row warning: %v", warn)
	}
}

func TestARedeliveredTaskWhoseFirstStoredRowIsInTheFutureWarnsOfClockSkew(t *testing.T) {
	t.Parallel()
	debug, warn := redeliveryStartLines(t, time.Now().Add(time.Hour), session.Message{Role: "user", Content: "hello"})
	if warn == nil || warn["level"] != "WARN" || warn["taskID"] != continuedTaskID {
		t.Errorf("future-row line = %v, want a Warn naming the task", warn)
	}
	if skew, ok := warn["aheadSeconds"].(float64); !ok || skew < 3000 {
		t.Errorf("future-row line = %v, want how far ahead the row is", warn)
	}
	if debug != nil {
		t.Errorf("a future row logged the zero-time line: %v", debug)
	}
}

func TestARedeliveredTaskWithAUsableStoredTimeLogsNeitherLine(t *testing.T) {
	t.Parallel()
	debug, warn := redeliveryStartLines(t, time.Now().Add(-time.Minute), session.Message{Role: "user", Content: "hello"})
	if debug != nil || warn != nil {
		t.Errorf("lines for a usable stored time: %v %v, want none", debug, warn)
	}
}

func TestARedeliveredTaskWithNoRowsAtAllLogsTheZeroTimeLine(t *testing.T) {
	t.Parallel()
	debug, warn := redeliveryStartLines(t, time.Time{})
	if debug == nil || warn != nil {
		t.Errorf("lines with nothing stored: %v %v, want only the Debug line", debug, warn)
	}
}

func TestOnlyARedeliveryOfAnAgentWithMemoryOnLogsHowItsStartWasChosen(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		memoryOn    bool
		redelivered bool
	}{
		{"a first delivery with memory on", true, false},
		{"a redelivery with memory off", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			agent, store, _ := newRedeliveryMemoryAgent(t, false, tc.memoryOn)
			logs := capturedLogs(agent)
			seedRedeliverySession(t, agent, store)

			_, _, early, err := agent.setupTask(t.Context(), continuedTaskID, newUserMessage("hello"),
				a2a.UserProperties{ClientID: "user-1", UserID: "user-1"}, taskDelivery{redelivered: tc.redelivered})
			if err != nil || early != nil {
				t.Fatalf("setupTask = %v, %+v", err, early)
			}

			records := logRecordsOf(t, logs)
			if rec := findLog(records, "redelivered task starts now: no stored row has a usable time"); rec != nil {
				t.Errorf("logged the start choice: %v", rec)
			}
		})
	}
}
