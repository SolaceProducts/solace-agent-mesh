// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/health"
)

func unopenableStoreURL(t *testing.T) (url string, makeOpenable func()) {
	t.Helper()
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	return "sqlite:///" + filepath.Join(blocker, "workflow.db"), func() {
		if err := os.Remove(blocker); err != nil {
			t.Fatalf("remove blocker: %v", err)
		}
		if err := os.MkdirAll(blocker, 0o700); err != nil {
			t.Fatalf("make store directory: %v", err)
		}
	}
}

func startWithUnopenableStore(t *testing.T, reg *features.Registry) (*WorkflowInstance, func()) {
	t.Helper()
	url, makeOpenable := unopenableStoreURL(t)
	cfg := fourStepWorkflow()
	cfg.HILDatabaseURL = url
	w := NewWorkflowInstance(cfg)
	w.checkpointStoreRetryFirst = 10 * time.Millisecond
	if err := w.Init(t.Context(), nil, &stubServices{brk: &capturingBroker{}, features: reg}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := w.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })
	return w, makeOpenable
}

func storeProblemReported(w *WorkflowInstance) bool {
	return slices.ContainsFunc(w.health.Snapshot(), func(p health.Problem) bool {
		return p.ID == checkpointStoreHealthID && p.Severity == health.Degraded && p.Detail == string(health.DetailWorkflowStoreUnavailable)
	})
}

func TestCheckpointStore_OpenFailureIsRetriedAndReportedUntilItOpens(t *testing.T) {
	t.Parallel()
	w, makeOpenable := startWithUnopenableStore(t, checkpointFlag())
	if w.checkpointStore() != nil {
		t.Fatal("the store opened at a path that cannot hold it")
	}
	if !storeProblemReported(w) {
		t.Fatalf("health problems = %+v, want the store reported as degraded", w.health.Snapshot())
	}
	if err := w.Health(); err != nil {
		t.Errorf("Health() = %v, want the pod kept serving while the store is retried", err)
	}

	makeOpenable()
	waitFor(t, "the store to open on a retry and its problem to clear", func() bool {
		return w.checkpointStore() != nil && !storeProblemReported(w)
	})

	const taskID = "019e0000-0000-7000-8000-00000c0e0f01"
	var acks ackCounter
	req, msg := checkpointRequest(taskID, &acks, false)
	w.handleTaskRequest(t.Context(), *req, msg)
	waitFor(t, "the run's first checkpoint", func() bool {
		row, err := w.runOfTask(t.Context(), taskID)
		return err == nil && row != nil
	})
}

func TestCheckpointStore_StopEndsTheRetry(t *testing.T) {
	t.Parallel()
	url, _ := unopenableStoreURL(t)
	cfg := fourStepWorkflow()
	cfg.HILDatabaseURL = url
	w := NewWorkflowInstance(cfg)
	w.checkpointStoreRetryFirst = time.Hour
	if err := w.Init(t.Context(), nil, &stubServices{brk: &capturingBroker{}, features: checkpointFlag()}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := w.Start(t.Context()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	stopped := make(chan struct{})
	go func() {
		_ = w.Stop(context.Background())
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return while the store open was waiting for its next retry")
	}
}

func TestCheckpointStore_OpenedLateReceivesStepRepliesAndPurges(t *testing.T) {
	t.Parallel()
	url, makeOpenable := unopenableStoreURL(t)
	cfg := fourStepWorkflow()
	cfg.HILDatabaseURL = url
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	w := NewWorkflowInstance(cfg)
	w.checkpointStoreRetryFirst = 10 * time.Millisecond
	w.checkpointPurgeEvery = 20 * time.Millisecond
	if err := w.Init(t.Context(), nil, &stubServices{brk: brk, features: checkpointFlag()}); err != nil {
		t.Fatalf("Init: %v", err)
	}
	startCtx, cancelStart := context.WithCancel(t.Context())
	t.Cleanup(cancelStart)
	if err := w.Start(startCtx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = w.Stop(context.Background()) })

	makeOpenable()
	waitFor(t, "the store to open on a retry", func() bool { return w.checkpointStore() != nil })

	const subTaskID = "sub-after-late-open"
	if err := brk.PublishGuaranteed(t.Context(), a2a.PeerResponseTopic(cfg.Namespace, cfg.Name, subTaskID), &broker.Message{
		Payload: stepReplyPayload(t, subTaskID, "late output"),
	}); err != nil {
		t.Fatalf("publish step reply: %v", err)
	}
	waitFor(t, "the step reply recorded", func() bool {
		payload, found := recordedStepReply(t, w, subTaskID)
		return found && strings.Contains(payload, "late output")
	})

	past := time.Now().Add(-checkpointDeadlineMargin - time.Minute).UnixMilli()
	putCheckpoint(t, w.checkpointStore(), testCheckpoint{
		TaskID: "abandoned", ExecutionID: otherExecution, WorkflowName: "four-steps",
		StateSnapshot: "{}", ExecContext: "{}", DeadlineAt: &past,
	})
	waitFor(t, "the purge to remove the abandoned checkpoint", func() bool {
		row, err := w.runOfTask(t.Context(), "abandoned")
		return err == nil && row == nil
	})
}

func TestCheckpointStore_RetryOnlyWhenTheCheckpointFlagAloneNeedsAMissingStore(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		url   bool
		flags []string
		want  bool
	}{
		{name: "checkpoint flag on, store missing", url: true, flags: []string{features.KeyWorkflowCheckpointResume}, want: true},
		{name: "checkpoint flag off", url: true, flags: nil, want: false},
		{name: "HIL pause owns the store", url: true, flags: []string{features.KeyWorkflowCheckpointResume, "workflow_hil_pause_resume"}, want: false},
		{name: "no database url", url: false, flags: []string{features.KeyWorkflowCheckpointResume}, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := fourStepWorkflow()
			if tc.url {
				cfg.HILDatabaseURL, _ = unopenableStoreURL(t)
			}
			w := NewWorkflowInstance(cfg)
			w.svc = &stubServices{brk: &capturingBroker{}, features: flagsOn(tc.flags...)}
			if got := w.checkpointOnlyStoreMissing(); got != tc.want {
				t.Errorf("checkpointOnlyStoreMissing = %v, want %v", got, tc.want)
			}
		})
	}
	t.Run("store already open", func(t *testing.T) {
		t.Parallel()
		cfg := fourStepWorkflow()
		cfg.HILDatabaseURL = sharedStoreURL(t)
		w := NewWorkflowInstance(cfg)
		w.svc = &stubServices{brk: &capturingBroker{}, features: checkpointFlag()}
		withOpenStore(t, w)
		if w.checkpointOnlyStoreMissing() {
			t.Error("checkpointOnlyStoreMissing = true with the store open, want false")
		}
	})
}
