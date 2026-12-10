// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func touchIdle(t *testing.T, store agentmemory.Store, agent, session string) {
	t.Helper()
	idle := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Millisecond)
	if err := store.TouchSession(t.Context(), agentmemory.Watermark{SessionID: session, AgentName: agent, UserID: "alice",
		SessionUserID: "alice", DistilledThrough: idle, LastSeenAt: idle}); err != nil {
		t.Fatalf("TouchSession(%s): %v", agent, err)
	}
}

func TestTheStoreNamesTheAgentsWithDueSessionsOutsideTheOnesGiven(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		touchIdle(t, store, "support", "s1")
		touchIdle(t, store, "sales", "s2")
		touchIdle(t, store, "billing", "s3")
		fresh := time.Now().UTC().Truncate(time.Millisecond)
		if err := store.TouchSession(t.Context(), agentmemory.Watermark{SessionID: "s4", AgentName: "hr", UserID: "alice", SessionUserID: "alice", DistilledThrough: fresh, LastSeenAt: fresh}); err != nil {
			t.Fatalf("TouchSession(hr): %v", err)
		}
		cases := []struct {
			hosted []string
			want   []string
		}{
			{nil, []string{"billing", "sales", "support"}},
			{[]string{"support"}, []string{"billing", "sales"}},
			{[]string{"support", "sales", "billing"}, []string{}},
		}
		for _, tc := range cases {
			got, err := store.DueAgentsOutside(t.Context(), tc.hosted, time.Now().Add(-agentmemory.DistillIdle), time.Now())
			if err != nil || !slices.Equal(got, tc.want) {
				t.Errorf("agents due outside %v = %v, %v; want %v (a session touched a moment ago is not due)", tc.hosted, got, err, tc.want)
			}
		}
	})
}

func TestADistillPassSaysWhichAgentsItDoesNotHost(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		touchIdle(t, store, "support", "s1")
		touchIdle(t, store, "sales", "s2")
		svc.RegisterDistiller("support", &noopDistiller{})

		if _, err := svc.DistillDue(t.Context()); err != nil {
			t.Fatalf("DistillDue: %v", err)
		}

		var warned []map[string]any
		for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
			rec := map[string]any{}
			if err := json.Unmarshal([]byte(line), &rec); err == nil && rec["level"] == "WARN" {
				warned = append(warned, rec)
			}
		}
		if len(warned) != 1 {
			t.Fatalf("warnings = %v, want one naming the agent this process does not host", warned)
		}
		if agents, _ := warned[0]["agents"].([]any); len(agents) != 1 || agents[0] != "sales" {
			t.Errorf("warning = %v, want it to name sales only", warned[0])
		}
	})
}

func TestADistillPassWithEveryDueAgentHostedWarnsOfNothing(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		touchIdle(t, store, "support", "s1")
		svc.RegisterDistiller("support", &noopDistiller{})
		if _, err := svc.DistillDue(t.Context()); err != nil {
			t.Fatalf("DistillDue: %v", err)
		}
		if strings.Contains(logs.String(), `"level":"WARN"`) {
			t.Errorf("a pass that hosts every due agent warned: %s", logs.String())
		}
	})
}

func TestADistillPassOnAProcessThatHostsNoAgentStillSaysWhatIsDue(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		touchIdle(t, store, "sales", "s1")
		if handled, err := svc.DistillDue(t.Context()); err != nil || handled != 0 {
			t.Fatalf("DistillDue = %d, %v; want nothing handled", handled, err)
		}
		if !strings.Contains(logs.String(), `"agents":["sales"]`) {
			t.Errorf("logs = %s, want a warning naming sales", logs.String())
		}
	})
}

func warnRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err == nil && rec["level"] == "WARN" {
			out = append(out, rec)
		}
	}
	return out
}

func TestAnAgentThatOnlyDistilsBeforeCompactionIsHostedAndNeverReportedAsUnhosted(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		touchIdle(t, store, "precompact", "s1")
		owner := &noopDistiller{}
		svc.RegisterHosted("precompact", owner)
		for range 2 {
			if _, err := svc.DistillDue(t.Context()); err != nil {
				t.Fatalf("DistillDue: %v", err)
			}
		}
		if warned := warnRecords(t, &logs); len(warned) != 0 {
			t.Errorf("a hosted agent with no distiller was reported: %v", warned)
		}
		svc.UnregisterHosted("precompact", &noopDistiller{})
		if _, err := svc.DistillDue(t.Context()); err != nil {
			t.Fatalf("DistillDue: %v", err)
		}
		if warned := warnRecords(t, &logs); len(warned) != 0 {
			t.Errorf("another owner's unregister dropped the hosting: %v", warned)
		}
		svc.UnregisterHosted("precompact", owner)
		if _, err := svc.DistillDue(t.Context()); err != nil {
			t.Fatalf("DistillDue: %v", err)
		}
		if warned := warnRecords(t, &logs); len(warned) != 1 {
			t.Errorf("warnings after the agent stopped being hosted = %v, want one", warned)
		}
	})
}

func TestAHostedAgentWithNoDistillerIsNeverHandedASessionToDistillNextToOneThatHasOne(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		var tried []string
		svc.RegisterDistiller("background", scriptedDistiller{run: func(ctx context.Context, w agentmemory.Watermark) error {
			tried = append(tried, w.AgentName+"/"+w.SessionID)
			_, err := store.AdvanceWatermark(ctx, w.Key(), w.DistilledThrough, w.DistilledThrough, time.Now())
			return err
		}})
		svc.RegisterHosted("precompact", &noopDistiller{})
		touchIdle(t, store, "precompact", "s1")
		touchIdle(t, store, "background", "s2")

		handled, err := svc.DistillDue(t.Context())

		if err != nil || handled != 1 || len(tried) != 1 || tried[0] != "background/s2" {
			t.Errorf("DistillDue = %d, %v after trying %v; want only the background agent's session handled", handled, err, tried)
		}
		if strings.Contains(logs.String(), `"level":"ERROR"`) {
			t.Errorf("an error was logged for a pass that had nothing wrong: %s", logs.String())
		}
		w, err := store.GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "precompact", UserID: "alice"})
		if err != nil || w.Attempts != 0 {
			t.Errorf("watermark of the pre-compaction-only agent = %+v, %v; want no attempt charged to it", w, err)
		}
	})
}

func TestTheUnhostedAgentsWarnLogsOnlyWhenTheSetChanges(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		pass := func() {
			t.Helper()
			if _, err := svc.DistillDue(t.Context()); err != nil {
				t.Fatalf("DistillDue: %v", err)
			}
		}
		touchIdle(t, store, "sales", "s1")
		pass()
		pass()
		if warned := warnRecords(t, &logs); len(warned) != 1 {
			t.Fatalf("warnings after two passes over the same unhosted agent = %d, want 1: %s", len(warned), logs.String())
		}
		if !strings.Contains(logs.String(), "still due") {
			t.Errorf("the repeat pass left no Debug line: %s", logs.String())
		}
		touchIdle(t, store, "billing", "s2")
		pass()
		if warned := warnRecords(t, &logs); len(warned) != 2 {
			t.Errorf("warnings after a second agent became unhosted = %d, want 2", len(warned))
		}
		if strings.Contains(logs.String(), "leader that hosts them") || !strings.Contains(logs.String(), "stay undistilled") {
			t.Errorf("warning wording = %s, want it to say the sessions stay undistilled and not promise a leader will distil them", logs.String())
		}
	})
}

func TestTheUnhostedAgentsWarnComesBackAfterTheSetEmptiesAndNamesEveryAgent(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, nil)))
		pass := func() {
			t.Helper()
			if _, err := svc.DistillDue(t.Context()); err != nil {
				t.Fatalf("DistillDue: %v", err)
			}
		}
		touchIdle(t, store, "sales", "s1")
		touchIdle(t, store, "billing", "s2")
		pass()
		warned := warnRecords(t, &logs)
		if len(warned) != 1 {
			t.Fatalf("warnings for two unhosted agents = %d, want 1", len(warned))
		}
		if agents, _ := warned[0]["agents"].([]any); len(agents) != 2 || agents[0] != "billing" || agents[1] != "sales" {
			t.Errorf("warning names %v, want both agents in name order", warned[0]["agents"])
		}

		owner := &noopDistiller{}
		svc.RegisterHosted("sales", owner)
		svc.RegisterHosted("billing", owner)
		pass()
		if warned = warnRecords(t, &logs); len(warned) != 1 {
			t.Fatalf("warnings once both agents are hosted = %d, want no new one", len(warned))
		}

		svc.UnregisterHosted("sales", owner)
		svc.UnregisterHosted("billing", owner)
		pass()
		if warned = warnRecords(t, &logs); len(warned) != 2 {
			t.Errorf("warnings after the set emptied and the same agents came back = %d, want 2", len(warned))
		}

		svc.RegisterHosted("billing", owner)
		touchIdle(t, store, "ops", "s3")
		pass()
		if warned = warnRecords(t, &logs); len(warned) != 3 {
			t.Errorf("warnings after the set changed to other names = %d, want 3", len(warned))
		}
	})
}

type failingDueAgentsStore struct{ agentmemory.Store }

func (failingDueAgentsStore) DueAgentsOutside(context.Context, []string, time.Time, time.Time) ([]string, error) {
	return nil, errors.New("database unavailable")
}

func TestAStoreFailureWhileLookingForUnhostedAgentsDoesNotStopThePass(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := agentmemory.NewService(failingDueAgentsStore{Store: store}, slog.New(slog.DiscardHandler))
		touchIdle(t, store, "support", "s1")
		d := &countingDistiller{}
		svc.RegisterDistiller("support", d)
		handled, err := svc.DistillDue(t.Context())
		if err != nil || handled != 1 || d.calls != 1 {
			t.Errorf("DistillDue = %d, %v with %d distiller calls, want the due session handled despite the failed lookup", handled, err, d.calls)
		}
	})
}

type countingDistiller struct{ calls int }

func (d *countingDistiller) DistillSession(context.Context, agentmemory.Watermark) error {
	d.calls++
	return nil
}

func TestOnlyDueSessionsMakeAnAgentUnhostedAndEachNameIsListedOnce(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		key := func(agent, session string) agentmemory.WatermarkKey {
			return agentmemory.WatermarkKey{SessionID: session, AgentName: agent, UserID: "alice"}
		}
		touchIdle(t, store, "twice", "s1")
		touchIdle(t, store, "twice", "s2")
		touchIdle(t, store, "done", "s3")
		touchIdle(t, store, "exhausted", "s4")
		touchIdle(t, store, "waiting", "s5")
		doneRow, err := store.GetWatermark(ctx, key("done", "s3"))
		if err != nil {
			t.Fatalf("GetWatermark: %v", err)
		}
		if ok, advErr := store.AdvanceWatermark(ctx, key("done", "s3"), doneRow.DistilledThrough, doneRow.LastSeenAt, time.Now()); advErr != nil || !ok {
			t.Fatalf("AdvanceWatermark: %v, %v", ok, advErr)
		}
		if recErr := store.RecordDistillAttempt(ctx, key("exhausted", "s4"), agentmemory.MaxDistillAttempts, time.Now(), time.Now()); recErr != nil {
			t.Fatalf("RecordDistillAttempt(exhausted): %v", recErr)
		}
		if recErr := store.RecordDistillAttempt(ctx, key("waiting", "s5"), 1, time.Now(), time.Now().Add(time.Hour)); recErr != nil {
			t.Fatalf("RecordDistillAttempt(waiting): %v", recErr)
		}
		got, err := store.DueAgentsOutside(ctx, nil, time.Now().Add(-agentmemory.DistillIdle), time.Now())
		if err != nil || !slices.Equal(got, []string{"twice"}) {
			t.Errorf("agents due = %v, %v; want only the one with undistilled, unexhausted, not-backed-off sessions, listed once", got, err)
		}
	})
}

func TestTheListOfUnhostedAgentsIsCappedAtTwenty(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		for i := range 25 {
			touchIdle(t, store, fmt.Sprintf("agent-%02d", i), "s1")
		}
		got, err := store.DueAgentsOutside(t.Context(), nil, time.Now().Add(-agentmemory.DistillIdle), time.Now())
		if err != nil || len(got) != 20 || got[0] != "agent-00" || got[19] != "agent-19" {
			t.Errorf("agents due = %d %v, %v; want the first 20 in name order", len(got), got, err)
		}
	})
}
