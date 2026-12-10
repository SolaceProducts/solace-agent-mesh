// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/config"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
)

type replaceSteps struct {
	mu    sync.Mutex
	steps []string
}

func (s *replaceSteps) add(step string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, step)
}

func (s *replaceSteps) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.steps)
}

type cardInstance struct {
	*mockInstance
	id         string
	steps      *replaceSteps
	replaceErr error
	firstCard  chan struct{}
	removed    chan struct{}
	stopping   chan struct{}
	release    chan struct{}
}

func (c *cardInstance) Start(ctx context.Context) error {
	c.steps.add("start " + c.id)
	return c.mockInstance.Start(ctx)
}

func (c *cardInstance) StopForReplace(ctx context.Context) error {
	c.steps.add("replace stop " + c.id)
	if c.stopping != nil {
		close(c.stopping)
		<-c.release
	}
	_ = c.Stop(ctx)
	return c.replaceErr
}

func (c *cardInstance) PublishRemovalCard(ctx context.Context) {
	if _, ok := ctx.Deadline(); !ok {
		c.steps.add("removal card without deadline " + c.id)
		return
	}
	c.steps.add("removal card " + c.id)
	close(c.removed)
}

type firstCardInstance struct {
	*cardInstance
}

func (f *firstCardInstance) FirstCardAttempted() <-chan struct{} {
	return f.firstCard
}

type cardRig struct {
	exe       *Executor
	steps     *replaceSteps
	instances []*cardInstance
	configure func(*cardInstance)
	waitCard  bool
}

func newCardRig() *cardRig {
	r := &cardRig{exe: NewExecutor(newTestServices()), steps: &replaceSteps{}}
	r.exe.RegisterKind("agent", func(cfg config.Config) (Instance, error) {
		inst := &cardInstance{
			mockInstance: newMockInstance(cfg.GetString("name"), "agent"),
			id:           cfg.GetString("copy"),
			steps:        r.steps,
			firstCard:    make(chan struct{}),
			removed:      make(chan struct{}),
		}
		if r.configure != nil {
			r.configure(inst)
		}
		r.instances = append(r.instances, inst)
		if r.waitCard {
			return &firstCardInstance{cardInstance: inst}, nil
		}
		return inst, nil
	})
	return r
}

func (r *cardRig) deploy(t *testing.T, copyName, deploymentID string) error {
	t.Helper()
	body, err := json.Marshal(map[string]any{"kind": "agent", "name": "a", "copy": copyName, control.DeploymentIDField: deploymentID})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.exe.HandleManagement(t.Context(), "post", []string{"instances"}, body, nil)
	return err
}

func TestReplacePublishesTheOldRemovalCardAfterTheNewCopyStarts(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	if err := r.deploy(t, "new", "d2"); err != nil {
		t.Fatalf("deploy d2: %v", err)
	}
	want := []string{"start old", "replace stop old", "start new", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestReplacePublishesTheOldRemovalCardWhenTheNewCopyFailsToStart(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	r.configure = func(c *cardInstance) { c.startErr = errors.New("start failed") }
	if err := r.deploy(t, "new", "d2"); err == nil {
		t.Fatal("deploy d2 succeeded, want the start error")
	}
	want := []string{"start old", "replace stop old", "start new", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestReplacePublishesTheOldRemovalCardWhenTheNewCopyFailsToInit(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	r.configure = func(c *cardInstance) { c.initErr = errors.New("init failed") }
	if err := r.deploy(t, "new", "d2"); err == nil {
		t.Fatal("deploy d2 succeeded, want the init error")
	}
	want := []string{"start old", "replace stop old", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestReplacePublishesTheOldRemovalCardWhenTheOldCopyFailsToStop(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	r.configure = func(c *cardInstance) { c.replaceErr = errors.New("stop failed") }
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	r.configure = nil
	if err := r.deploy(t, "new", "d2"); err == nil {
		t.Fatal("deploy d2 succeeded, want the stop error")
	}
	want := []string{"start old", "replace stop old", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestReplaceWaitsForTheNewCopysFirstCardAttempt(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		r := newCardRig()
		r.waitCard = true
		if err := r.deploy(t, "old", "d1"); err != nil {
			t.Fatalf("deploy d1: %v", err)
		}
		if err := r.deploy(t, "new", "d2"); err != nil {
			t.Fatalf("deploy d2: %v", err)
		}
		synctest.Wait()
		r.steps.add("first card new")
		close(r.instances[1].firstCard)
		<-r.instances[0].removed
		want := []string{"start old", "replace stop old", "start new", "first card new", "removal card old"}
		if got := r.steps.snapshot(); !slices.Equal(got, want) {
			t.Fatalf("steps = %v, want %v", got, want)
		}
	})
}

func TestRemoveWithoutDeprovisionPublishesTheRemovalCardAtOnce(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	body, _ := json.Marshal(map[string]any{"deprovision": false})
	if _, err := r.exe.HandleManagement(t.Context(), "delete", []string{"instances", "a"}, body, nil); err != nil {
		t.Fatalf("remove: %v", err)
	}
	want := []string{"start old", "replace stop old", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func TestReplacePublishesTheOldRemovalCardWhenTheExecutorStopsDuringTheReplace(t *testing.T) {
	t.Parallel()
	r := newCardRig()
	r.configure = func(c *cardInstance) {
		c.stopping = make(chan struct{})
		c.release = make(chan struct{})
	}
	if err := r.deploy(t, "old", "d1"); err != nil {
		t.Fatalf("deploy d1: %v", err)
	}
	r.configure = nil
	old := r.instances[0]
	deployed := make(chan error, 1)
	go func() { deployed <- r.deploy(t, "new", "d2") }()
	<-old.stopping
	stopped := make(chan error, 1)
	go func() { stopped <- r.exe.Stop(context.Background()) }()
	deadline := time.After(5 * time.Second)
	for !r.exe.isStopping() {
		select {
		case <-deadline:
			t.Fatal("executor never marked itself stopping")
		default:
			runtime.Gosched()
		}
	}
	close(old.release)
	if err := <-deployed; !errors.Is(err, ErrExecutorStopping) {
		t.Fatalf("deploy d2 = %v, want ErrExecutorStopping", err)
	}
	if err := <-stopped; err != nil {
		t.Fatalf("Stop: %v", err)
	}
	want := []string{"start old", "replace stop old", "removal card old"}
	if got := r.steps.snapshot(); !slices.Equal(got, want) {
		t.Fatalf("steps = %v, want %v", got, want)
	}
}

func (e *Executor) isStopping() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.stopping
}
