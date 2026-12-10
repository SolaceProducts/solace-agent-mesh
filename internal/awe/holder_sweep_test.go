// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/session"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

type fakeSweeper struct {
	fakeReporter
	swept [][]string
}

func (f *fakeSweeper) HolderSweep(_ context.Context, cancelled []string) {
	slices.Sort(cancelled)
	f.swept = append(f.swept, cancelled)
}

type failingCancelStore struct{ session.Store }

func (failingCancelStore) ListTaskCancels(context.Context, time.Time) ([]session.TaskCancel, error) {
	return nil, errors.New("database down")
}

func (failingCancelStore) PurgeTaskCancels(context.Context, time.Time) (int, error) {
	return 0, errors.New("database down")
}

func TestHolderSweepHandsEachInstanceItsRecentCancels(t *testing.T) {
	t.Parallel()
	store := session.NewMemoryStore()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())
	ctx := t.Context()
	now := time.Now()
	for _, c := range []session.TaskCancel{
		{TaskID: "t1", AppName: "agent-a", RequestedAt: now},
		{TaskID: "t2", AppName: "agent-a", RequestedAt: now.Add(-time.Minute)},
		{TaskID: "t3", AppName: "workflow-b", RequestedAt: now},
		{TaskID: "stale", AppName: "agent-a", RequestedAt: now.Add(-2 * time.Hour)},
	} {
		if err := store.RecordTaskCancel(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	agentA := &fakeSweeper{fakeReporter: fakeReporter{name: "agent-a"}}
	workflowB := &fakeSweeper{fakeReporter: fakeReporter{name: "workflow-b"}}
	idle := &fakeSweeper{fakeReporter: fakeReporter{name: "idle"}}
	exe.AddInstance(agentA)
	exe.AddInstance(workflowB)
	exe.AddInstance(idle)
	exe.AddInstance(nonReporter{})

	exe.holderSweep(ctx)

	if want := [][]string{{"t1", "t2"}}; !slices.EqualFunc(agentA.swept, want, slices.Equal) {
		t.Errorf("agent-a swept %v, want %v", agentA.swept, want)
	}
	if want := [][]string{{"t3"}}; !slices.EqualFunc(workflowB.swept, want, slices.Equal) {
		t.Errorf("workflow-b swept %v, want %v", workflowB.swept, want)
	}
	if len(idle.swept) != 1 || len(idle.swept[0]) != 0 {
		t.Errorf("an instance with no stored cancels must still get its sweep, got %v", idle.swept)
	}

	exe.purgeTaskCancels(ctx)
	left, _ := store.ListTaskCancels(ctx, time.Time{})
	if len(left) != 3 {
		t.Errorf("purge kept %d cancels, want the 3 from the last hour", len(left))
	}
}

func TestHolderSweepSkipsTheInstancesWhenTheCancelReadFails(t *testing.T) {
	t.Parallel()
	store := failingCancelStore{Store: session.NewMemoryStore()}
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil, runtime.WithSessions(store)).Services())
	sweeper := &fakeSweeper{fakeReporter: fakeReporter{name: "agent-a"}}
	exe.AddInstance(sweeper)

	exe.holderSweep(t.Context())
	exe.purgeTaskCancels(t.Context())

	if len(sweeper.swept) != 0 {
		t.Errorf("swept %v, want no sweep, so the cancels already applied stay known", sweeper.swept)
	}
}

func TestHolderSweepWithoutASessionStoreDoesNothing(t *testing.T) {
	t.Parallel()
	exe := NewExecutor(runtime.NewRuntime(broker.NewDevBroker(), nil).Services())
	sweeper := &fakeSweeper{fakeReporter: fakeReporter{name: "agent-a"}}
	exe.AddInstance(sweeper)

	exe.holderSweep(t.Context())
	exe.purgeTaskCancels(t.Context())

	if len(sweeper.swept) != 0 {
		t.Errorf("swept %v with no session store", sweeper.swept)
	}
}
