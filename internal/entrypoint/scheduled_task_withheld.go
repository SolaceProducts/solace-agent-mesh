// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package entrypoint

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/leader"
)

type withheldScheduledRunHooks struct {
	dueExclusions func(s *ScheduledTaskService) []string
	skipsFire     func(s *ScheduledTaskService, task *store.ScheduledTask) bool
	fired         func(ctx context.Context, s *ScheduledTaskService, task *store.ScheduledTask, run *store.ScheduledTaskExecution, dueMs int64)
	sends         func(ctx context.Context, s *ScheduledTaskService, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time, lookupDown error) (handled bool, outage error)
	endsOverdue   func(ctx context.Context, s *ScheduledTaskService, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time) bool
	stillWaiting  func(s *ScheduledTaskService, now time.Time) []store.ExecutionFilter
	interrupts    func(ctx context.Context, s *ScheduledTaskService, a2aTaskID string, event *a2a.TaskStatusUpdateEvent) bool
	keepsOn       func(task *store.ScheduledTask) bool
	keepsQuiet    func(ctx context.Context, s *ScheduledTaskService, run *store.ScheduledTaskExecution, task *store.ScheduledTask) (bool, error)
	finishes      func(ctx context.Context, s *ScheduledTaskService, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time, platformDown error) (handled, done bool, outage error)
}

var withheldScheduledRuns withheldScheduledRunHooks

func (s *ScheduledTaskService) withheldDueExclusions() []string {
	if withheldScheduledRuns.dueExclusions == nil {
		return nil
	}
	return withheldScheduledRuns.dueExclusions(s)
}

func (s *ScheduledTaskService) withheldSkipsFire(task *store.ScheduledTask) bool {
	return withheldScheduledRuns.skipsFire != nil && withheldScheduledRuns.skipsFire(s, task)
}

func (s *ScheduledTaskService) withheldFired(ctx context.Context, task *store.ScheduledTask, run *store.ScheduledTaskExecution, dueMs int64) {
	if withheldScheduledRuns.fired != nil {
		withheldScheduledRuns.fired(ctx, s, task, run, dueMs)
	}
}

func (s *ScheduledTaskService) withheldSends(ctx context.Context, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time, lookupDown error) (handled bool, outage error) {
	if withheldScheduledRuns.sends == nil {
		return false, nil
	}
	return withheldScheduledRuns.sends(ctx, s, run, task, now, lookupDown)
}

func (s *ScheduledTaskService) withheldEndsOverdue(ctx context.Context, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time) bool {
	return withheldScheduledRuns.endsOverdue != nil && withheldScheduledRuns.endsOverdue(ctx, s, run, task, now)
}

func (s *ScheduledTaskService) withheldStillWaiting(now time.Time) []store.ExecutionFilter {
	if withheldScheduledRuns.stillWaiting == nil {
		return nil
	}
	return withheldScheduledRuns.stillWaiting(s, now)
}

func (s *ScheduledTaskService) withheldInterrupts(ctx context.Context, a2aTaskID string, event *a2a.TaskStatusUpdateEvent) bool {
	return withheldScheduledRuns.interrupts != nil && withheldScheduledRuns.interrupts(ctx, s, a2aTaskID, event)
}

func withheldKeepsOn(task *store.ScheduledTask) bool {
	return withheldScheduledRuns.keepsOn != nil && withheldScheduledRuns.keepsOn(task)
}

func (s *ScheduledTaskService) withheldKeepsQuietSession(ctx context.Context, run *store.ScheduledTaskExecution, task *store.ScheduledTask) (bool, error) {
	if withheldScheduledRuns.keepsQuiet == nil {
		return false, nil
	}
	return withheldScheduledRuns.keepsQuiet(ctx, s, run, task)
}

func (s *ScheduledTaskService) withheldFinishes(ctx context.Context, run *store.ScheduledTaskExecution, task *store.ScheduledTask, now time.Time, platformDown error) (handled, done bool, outage error) {
	if withheldScheduledRuns.finishes == nil {
		return false, false, nil
	}
	return withheldScheduledRuns.finishes(ctx, s, run, task, now, platformDown)
}

var withheldLeaderJobs []func(e *GatewayExecutor) []leader.Job

func (e *GatewayExecutor) withheldJobs() []leader.Job {
	var jobs []leader.Job
	for _, jobsOf := range withheldLeaderJobs {
		jobs = append(jobs, jobsOf(e)...)
	}
	return jobs
}

type withheldControlResource struct {
	endpoints func(e *GatewayExecutor) []control.Endpoint
	handle    func(ctx context.Context, e *GatewayExecutor, method string, path []string, body json.RawMessage, identity *auth.Identity) (any, error)
}

var withheldControlResources = map[string]withheldControlResource{}

func (e *GatewayExecutor) withheldControlEndpoints() []control.Endpoint {
	var endpoints []control.Endpoint
	for _, name := range slices.Sorted(maps.Keys(withheldControlResources)) {
		endpoints = append(endpoints, withheldControlResources[name].endpoints(e)...)
	}
	return endpoints
}
