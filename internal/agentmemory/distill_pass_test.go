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
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type scriptedDistiller struct {
	run func(ctx context.Context, w agentmemory.Watermark) error
}

func (d scriptedDistiller) DistillSession(ctx context.Context, w agentmemory.Watermark) error {
	return d.run(ctx, w)
}

func logRecords(t *testing.T, raw *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(raw.String()), "\n") {
		if line == "" {
			continue
		}
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestAPassWhereEveryDueSessionIsDeferredIsNotAFailureAndLogsOneLine(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		svc.RegisterDistiller("a", &selectiveDistiller{store: store})
		touchAt(t, store, "budget-1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "budget-2", time.Now().Add(-2*time.Hour))

		handled, err := svc.DistillDue(t.Context())
		if err != nil || handled != 2 {
			t.Fatalf("DistillDue with every session deferred = %d, %v; want 2 handled and no error: a budget block is an expected state, not a failing job", handled, err)
		}
		deferralLines := 0
		for _, rec := range logRecords(t, &logs) {
			if rec["level"] != "INFO" && rec["level"] != "DEBUG" {
				t.Errorf("a deferral was logged at %v: %v", rec["level"], rec)
			}
			if rec["deferred"] != nil {
				deferralLines++
				if rec["deferred"] != float64(2) {
					t.Errorf("deferral line counts %v sessions, want 2", rec["deferred"])
				}
			}
		}
		if deferralLines != 1 {
			t.Errorf("deferrals were logged on %d lines, want one line per pass: %s", deferralLines, logs.String())
		}
	})
}

func TestAPassStillFailsWhenEverySessionThatWasTriedFailed(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)
		svc.RegisterDistiller("a", &selectiveDistiller{store: store})
		touchAt(t, store, "bad-1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "budget-1", time.Now().Add(-2*time.Hour))
		if _, err := svc.DistillDue(t.Context()); err == nil {
			t.Error("DistillDue with one failed and one deferred session = nil error, want the failure reported")
		}
	})
}

func TestAPanickingDistillerIsRecordedLikeAnyFailureAndDoesNotStopThePass(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		var tried []string
		svc.RegisterDistiller("a", scriptedDistiller{run: func(ctx context.Context, w agentmemory.Watermark) error {
			tried = append(tried, w.SessionID)
			if strings.HasPrefix(w.SessionID, "panic-") {
				panic("model client exploded")
			}
			_, err := store.AdvanceWatermark(ctx, w.Key(), w.DistilledThrough, w.DistilledThrough, time.Now())
			return err
		}})
		touchAt(t, store, "panic-1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "healthy", time.Now().Add(-2*time.Hour))

		handled, err := svc.DistillDue(ctx)
		if err != nil || handled != 2 {
			t.Fatalf("DistillDue = %d, %v; want both sessions handled and no error", handled, err)
		}
		if len(tried) != 2 {
			t.Errorf("sessions tried = %v; want the session after the panic tried too", tried)
		}
		w, err := store.GetWatermark(ctx, agentmemory.WatermarkKey{SessionID: "panic-1", AgentName: "a", UserID: "alice"})
		if err != nil || w.Attempts != 1 || !w.NextAttemptAt.After(time.Now()) {
			t.Errorf("watermark after a panic = %+v, %v; want one attempt charged and a later retry time, so it is not first in line again", w, err)
		}
	})
}

func TestACancelledPassRecordsNothingAndStopsAtOnce(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var tried []string
		svc.RegisterDistiller("a", scriptedDistiller{run: func(ctx context.Context, w agentmemory.Watermark) error {
			tried = append(tried, w.SessionID)
			cancel()
			return fmt.Errorf("extraction call: %w", ctx.Err())
		}})
		touchAt(t, store, "s1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "s2", time.Now().Add(-2*time.Hour))

		if _, err := svc.DistillDue(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("DistillDue after the context was cancelled = %v, want context.Canceled", err)
		}
		if len(tried) != 1 {
			t.Errorf("sessions tried after cancellation = %v, want only the first", tried)
		}
		for _, id := range []string{"s1", "s2"} {
			w, err := store.GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: id, AgentName: "a", UserID: "alice"})
			if err != nil || w.Attempts != 0 || !w.NextAttemptAt.IsZero() {
				t.Errorf("watermark %s after a cancelled pass = %+v, %v; want untouched", id, w, err)
			}
		}
		if strings.TrimSpace(logs.String()) != "" {
			t.Errorf("a cancelled pass logged: %s", logs.String())
		}
	})
}

func TestAPassStopsBeforeTheNextSessionOnceItsContextIsCancelled(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var tried []string
		svc.RegisterDistiller("a", scriptedDistiller{run: func(context.Context, agentmemory.Watermark) error {
			tried = append(tried, "one")
			cancel()
			return nil
		}})
		touchAt(t, store, "s1", time.Now().Add(-3*time.Hour))
		touchAt(t, store, "s2", time.Now().Add(-2*time.Hour))
		if _, err := svc.DistillDue(ctx); !errors.Is(err, context.Canceled) || len(tried) != 1 {
			t.Errorf("DistillDue = %v after %d sessions tried; want context.Canceled after the first", err, len(tried))
		}
	})
}

func TestADistillerThatHangsIsCutOffAndChargedAnAttempt(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		svc := newService(store)
		svc.SetDistillTimeout(50 * time.Millisecond)
		svc.RegisterDistiller("a", scriptedDistiller{run: func(ctx context.Context, _ agentmemory.Watermark) error {
			<-ctx.Done()
			return ctx.Err()
		}})
		touchAt(t, store, "s1", time.Now().Add(-3*time.Hour))

		if _, err := svc.DistillDue(t.Context()); err == nil {
			t.Error("DistillDue with its only session timed out = nil error, want the failure reported")
		}
		w, err := store.GetWatermark(t.Context(), agentmemory.WatermarkKey{SessionID: "s1", AgentName: "a", UserID: "alice"})
		if err != nil || w.Attempts != 1 {
			t.Errorf("watermark after a timeout = %+v, %v; want one attempt charged", w, err)
		}
	})
}

func TestEachSessionIsGivenFiveMinutesToDistil(t *testing.T) {
	t.Parallel()
	if got := newService(agentmemory.NewInMemoryStore()).DistillTimeout(); got != 5*time.Minute {
		t.Errorf("per-session distillation timeout = %v, want 5m0s", got)
	}
}

func TestARecoveredDistillerPanicIsLoggedOnceAtErrorWithAStackAndNoValue(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		var logs bytes.Buffer
		svc := agentmemory.NewService(store, slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		svc.RegisterDistiller("a", scriptedDistiller{run: func(context.Context, agentmemory.Watermark) error {
			panic("model client exploded with sk-secret-value")
		}})
		touchAt(t, store, "panic-1", time.Now().Add(-3*time.Hour))
		if _, err := svc.DistillDue(t.Context()); err == nil {
			t.Fatal("DistillDue whose only session panicked = nil, want the failure reported")
		}
		panics := 0
		for _, rec := range logRecords(t, &logs) {
			if rec["msg"] != "agent memory distiller panicked" {
				continue
			}
			panics++
			stack, _ := rec["stack"].(string)
			if rec["level"] != "ERROR" || rec["panic"] != "string" || rec["agentName"] != "a" || rec["sessionID"] != "panic-1" || !strings.Contains(stack, "goroutine") {
				t.Errorf("panic log = %v, want Error with the agent, session, panic type and a stack", rec)
			}
		}
		if panics != 1 {
			t.Errorf("panic logged on %d lines, want one: %s", panics, logs.String())
		}
		if strings.Contains(logs.String(), "sk-secret-value") {
			t.Errorf("the panic value reached the log: %s", logs.String())
		}
	})
}
