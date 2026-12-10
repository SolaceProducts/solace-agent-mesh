// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package agentmemory_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestTheTuningConstantsHaveTheirDocumentedValues(t *testing.T) {
	t.Parallel()
	checks := []struct {
		name      string
		got, want any
	}{
		{"MaxPendingProposalsPerAuthor", agentmemory.MaxPendingProposalsPerAuthor, 20},
		{"ReviewQueueLimit", agentmemory.ReviewQueueLimit, 500},
		{"MaxDistillAttempts", agentmemory.MaxDistillAttempts, 8},
		{"PastSessionLimit", agentmemory.PastSessionLimit, 8},
		{"DistillIdle", agentmemory.DistillIdle, 30 * time.Minute},
		{"DistillBackoffBase", agentmemory.DistillBackoffBase, 10 * time.Minute},
		{"DistillDeferral", agentmemory.DistillDeferral, time.Hour},
		{"distillBatch", agentmemory.DistillBatch, 20},
		{"passageMaxChars", agentmemory.PassageMaxChars, 700},
		{"passageHeadMaxChars", agentmemory.PassageHeadMaxChars, 200},
		{"relativeScoreCut", agentmemory.RelativeScoreCut, 0.25},
		{"SupersededRetention", agentmemory.SupersededRetention, 24 * time.Hour},
		{"RejectedRetention", agentmemory.RejectedRetention, 30 * 24 * time.Hour},
		{"AuditRetention", agentmemory.AuditRetention, 365 * 24 * time.Hour},
		{"WatermarkRetention", agentmemory.WatermarkRetention, 90 * 24 * time.Hour},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestAFailedSessionIsRetriedAfterTenThenTwentyThenFortyMinutes(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		clock := newClock()
		svc := newService(store)
		svc.SetClock(clock.Now)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		touchAt(t, store, "bad-1", clock.Now().Add(-3*time.Hour))

		if _, err := svc.DistillDue(ctx); err == nil {
			t.Fatal("first pass over a failing session returned nil, want its failure reported")
		}
		for i, wait := range []time.Duration{10 * time.Minute, 20 * time.Minute, 40 * time.Minute, 80 * time.Minute} {
			want := i + 1
			clock.Advance(wait - time.Second)
			_, _ = svc.DistillDue(ctx)
			if got := d.attempts("bad-1"); got != want {
				t.Fatalf("attempts a second before the %v backoff ended = %d, want %d", wait, got, want)
			}
			clock.Advance(time.Second)
			_, _ = svc.DistillDue(ctx)
			if got := d.attempts("bad-1"); got != want+1 {
				t.Fatalf("attempts when the %v backoff ended = %d, want %d", wait, got, want+1)
			}
		}
	})
}

func TestADeferredSessionIsTriedAgainAfterExactlyAnHour(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		clock := newClock()
		svc := newService(store)
		svc.SetClock(clock.Now)
		d := &selectiveDistiller{store: store}
		svc.RegisterDistiller("a", d)
		touchAt(t, store, "budget-1", clock.Now().Add(-3*time.Hour))

		_, _ = svc.DistillDue(ctx)
		clock.Advance(time.Hour - time.Second)
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("budget-1"); got != 1 {
			t.Fatalf("tries a second before the hour ended = %d, want 1", got)
		}
		clock.Advance(time.Second)
		_, _ = svc.DistillDue(ctx)
		if got := d.attempts("budget-1"); got != 2 {
			t.Errorf("tries when the hour ended = %d, want 2", got)
		}
	})
}

func TestASessionIsDistilledOnlyOnceItHasBeenIdleForHalfAnHour(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		clock := newClock()
		svc := newService(store)
		svc.SetClock(clock.Now)
		svc.RegisterDistiller("a", &selectiveDistiller{store: store})
		touchAt(t, store, "recent", clock.Now().Add(-29*time.Minute-59*time.Second))
		if handled, err := svc.DistillDue(ctx); err != nil || handled != 0 {
			t.Fatalf("a session idle for 29m59s: handled = %d, %v; want 0", handled, err)
		}
		clock.Advance(2 * time.Second)
		if handled, err := svc.DistillDue(ctx); err != nil || handled != 1 {
			t.Errorf("a session idle for 30m1s: handled = %d, %v; want 1", handled, err)
		}
	})
}

func TestOnePassTakesAtMostTwentySessions(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		svc.RegisterDistiller("a", &selectiveDistiller{store: store})
		for i := range 25 {
			touchAt(t, store, fmt.Sprintf("s%02d", i), time.Now().Add(-3*time.Hour+time.Duration(i)*time.Minute))
		}
		if handled, err := svc.DistillDue(ctx); err != nil || handled != 20 {
			t.Fatalf("first pass over 25 due sessions: handled = %d, %v; want 20", handled, err)
		}
		if handled, err := svc.DistillDue(ctx); err != nil || handled != 5 {
			t.Errorf("second pass: handled = %d, %v; want the other 5", handled, err)
		}
	})
}

func TestAUserSeesTheEightMostRecentOfTheirOtherSessions(t *testing.T) {
	t.Parallel()
	stores(t, func(t *testing.T, store agentmemory.Store) {
		ctx := t.Context()
		svc := newService(store)
		base := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Millisecond)
		for i := range 12 {
			seen := base.Add(time.Duration(i) * time.Minute)
			if err := store.TouchSession(ctx, agentmemory.Watermark{SessionID: fmt.Sprintf("s%02d", i), AgentName: "a", UserID: "alice",
				SessionUserID: "alice", DistilledThrough: seen, LastSeenAt: seen}); err != nil {
				t.Fatalf("TouchSession(s%02d): %v", i, err)
			}
		}
		h := svc.ForUser(ctx, "alice", "a", agentmemory.Config{}, agentmemory.Source{SessionID: "current"})
		past, err := h.PastSessions(ctx)
		if err != nil || len(past) != 8 || past[0].SessionID != "s11" || past[7].SessionID != "s04" {
			t.Errorf("past sessions = %d, %v; want the eight newest, s11 down to s04", len(past), err)
		}
	})
}

func TestAPassageKeepsSevenHundredCharactersAndTheHeadTwoHundred(t *testing.T) {
	t.Parallel()
	svc := newService(agentmemory.NewInMemoryStore())
	h := svc.ForUser(t.Context(), "alice", "a", agentmemory.Config{}, agentmemory.Source{})
	head := repeatToLength("opening line about the weather", 300)
	long := "budget invoice " + repeatToLength("filler words go here", 900)
	said := []agentmemory.Passage{{SessionID: "s1", At: time.Now().Add(-time.Hour), Text: head + "\nfiller one\nfiller two\nfiller three\n" + long}}

	got := h.MatchPassages("budget invoice", said, 3)
	if len(got) != 1 {
		t.Fatalf("passages = %+v, want one", got)
	}
	wantStart := string([]rune(head)[:200]) + "…\n…\nfiller three\n"
	if text := got[0].Text; len(text) < len(wantStart) || text[:len(wantStart)] != wantStart {
		t.Errorf("passage starts %q, want the first 200 characters of the opening line, an ellipsis, a line holding another, then the match", text[:min(len(text), 260)])
	}
	if n := len([]rune(got[0].Text)); n != 701 {
		t.Errorf("passage is %d characters, want 700 plus the closing ellipsis", n)
	}
}

func repeatToLength(unit string, n int) string {
	out := ""
	for len([]rune(out)) < n {
		out += unit + " "
	}
	return string([]rune(out)[:n])
}
