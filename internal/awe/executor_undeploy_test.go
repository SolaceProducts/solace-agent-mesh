// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package awe

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
)

type undeployerInstance struct {
	*removerInstance
	replaceCalled  atomic.Int32
	undeployCalled atomic.Int32
}

func (u *undeployerInstance) StopForUndeploy(ctx context.Context) error {
	u.undeployCalled.Add(1)
	return u.Stop(ctx)
}

func (u *undeployerInstance) StopForReplace(ctx context.Context) error {
	u.replaceCalled.Add(1)
	return u.Stop(ctx)
}

func (u *undeployerInstance) PublishRemovalCard(context.Context) {}

func TestRemovingAnInstanceEndsItsWaitingRunsOnlyWhenItIsUndeployed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                            string
		how                             removal
		wantUndeploy, wantReplace, want int32
	}{
		{name: "an undeploy", how: removeForUndeploy, wantUndeploy: 1},
		{name: "a replace", how: removeForReplace, wantReplace: 1},
		{name: "a removal that deletes the queues", how: removeWithQueues, want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exe := NewExecutor(newTestServices())
			inst := &undeployerInstance{removerInstance: newRemoverInstance("flow", "workflow")}
			exe.AddInstance(inst)
			exe.mu.Lock()
			exe.instances[0].status = StatusRunning
			exe.mu.Unlock()

			if err := exe.removeInstance(t.Context(), "flow", tc.how); err != nil {
				t.Fatalf("remove: %v", err)
			}

			if got := inst.undeployCalled.Load(); got != tc.wantUndeploy {
				t.Errorf("StopForUndeploy called %d times, want %d", got, tc.wantUndeploy)
			}
			if got := inst.replaceCalled.Load(); got != tc.wantReplace {
				t.Errorf("StopForReplace called %d times, want %d", got, tc.wantReplace)
			}
			if got := inst.removeCalled.Load(); got != tc.want {
				t.Errorf("Remove called %d times, want %d", got, tc.want)
			}
		})
	}
}

func TestApplyPlatformAgent_EndsWaitingRunsOnlyOnAnExplicitUndeploy(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		apply        *control.AgentApply
		wantUndeploy int32
	}{
		{name: "an explicit undeploy", apply: &control.AgentApply{Name: "flow", DeploymentID: "dep-2", Undeploy: true}, wantUndeploy: 1},
		{name: "a workflow missing from the desired state", apply: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exe := NewExecutor(newTestServices())
			inst := &undeployerInstance{removerInstance: newRemoverInstance("flow", "workflow")}
			exe.AddInstance(inst)
			exe.mu.Lock()
			exe.instances[0].status = StatusRunning
			exe.instances[0].deploymentID = "dep-1"
			exe.mu.Unlock()

			exe.applyPlatformAgent(t.Context(), "flow", tc.apply)

			if got := inst.undeployCalled.Load(); got != tc.wantUndeploy {
				t.Errorf("StopForUndeploy called %d times, want %d", got, tc.wantUndeploy)
			}
			if got := inst.stopCalled.Load(); got == 0 {
				t.Error("the instance was not stopped")
			}
			if exe.holdsInstance("flow") {
				t.Error("the instance is still held after it was removed")
			}
		})
	}
}
