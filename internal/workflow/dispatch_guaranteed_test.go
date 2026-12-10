// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestWorkflowStepRequestsArePublishedGuaranteed(t *testing.T) {
	t.Parallel()
	for _, site := range dispatchSites() {
		t.Run(site.name, func(t *testing.T) {
			t.Parallel()
			e, brk, dispatch := site.dispatch(t)
			defer e.execCtx.Cancel()
			var mu sync.Mutex
			var guaranteed []string
			brk.guaranteedHook = func(topic string) error {
				mu.Lock()
				defer mu.Unlock()
				guaranteed = append(guaranteed, topic)
				return nil
			}
			dispatch()
			var requests []string
			for _, m := range brk.snapshot() {
				if strings.Contains(m.Topic, "/agent/request/") {
					requests = append(requests, m.Topic)
				}
			}
			if len(requests) == 0 {
				t.Fatalf("no step request published; got %v", brk.snapshot())
			}
			mu.Lock()
			defer mu.Unlock()
			for _, topic := range requests {
				if !slices.Contains(guaranteed, topic) {
					t.Errorf("step request on %s was not published guaranteed; guaranteed topics %v", topic, guaranteed)
				}
			}
		})
	}
}

func TestWorkflowStepRequestRefusedByTheBrokerFailsTheStep(t *testing.T) {
	t.Parallel()
	for _, site := range dispatchSites() {
		t.Run(site.name, func(t *testing.T) {
			t.Parallel()
			e, brk, dispatch := site.dispatch(t)
			defer e.execCtx.Cancel()
			brk.guaranteedHook = func(topic string) error {
				if strings.Contains(topic, "/agent/request/") {
					return errors.New("spool over quota")
				}
				return nil
			}
			e.cfg.DefaultNodeTimeout = time.Minute
			if site.name == "map" {
				e.state.Metadata["fan_results"] = make([]any, 1)
				e.state.Metadata["fan_done"] = make([]bool, 1)
				e.state.Metadata["fan_total"] = 1
				e.state.Metadata["fan_completed"] = 0
			}

			dispatch()

			switch site.name {
			case "map":
				results, _ := e.state.Metadata["fan_results"].([]any)
				branch, _ := results[0].(map[string]any)
				if msg, _ := branch["error"].(string); !strings.Contains(msg, "spool over quota") {
					t.Errorf("map branch result = %+v, want an error naming the refused publish", results[0])
				}
			default:
				if e.state.ErrorState == nil || !strings.Contains(e.state.ErrorState.ErrorMessage, "spool over quota") || e.state.ErrorState.FailedNodeID != site.topLevelID {
					t.Errorf("error state = %+v, want node %s failed by the refused publish", e.state.ErrorState, site.topLevelID)
				}
			}
			if site.name == "agent_node" {
				return
			}
			for _, timer := range e.state.Timers {
				if timer.Kind == TimerKindNodeTimeout {
					t.Errorf("node timer left armed after a refused request: %+v", timer)
				}
			}
			if site.name == "loop" {
				branches := e.state.ActiveBranches["loop"]
				if len(branches) == 0 {
					t.Fatal("the loop recorded no branch for the refused iteration")
				}
				subTaskID := branches[len(branches)-1].SubTaskID
				if _, tracked := e.state.NodeForSubTask(subTaskID); tracked {
					t.Errorf("sub-task %s still tracked after a refused loop request", subTaskID)
				}
				if _, recorded := e.state.TargetForSubTask(subTaskID); recorded {
					t.Errorf("target of sub-task %s kept after a refused loop request", subTaskID)
				}
				if exec, _ := e.instance.findExecutionForSubTask(subTaskID); exec != nil {
					t.Errorf("sub-task %s still routed to a run after a refused loop request", subTaskID)
				}
				e.instance.executionsMu.Lock()
				_, indexed := e.instance.subTaskIndex[subTaskID]
				e.instance.executionsMu.Unlock()
				if indexed {
					t.Errorf("sub-task %s left in the instance index after a refused loop request", subTaskID)
				}
			}
		})
	}
}
