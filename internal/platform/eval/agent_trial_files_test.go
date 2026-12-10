// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package eval

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact/memory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const trialPrincipal = "alice"

type agentTrialFilesFixture struct {
	db      *store.DB
	scoped  *artifact.ScopedService
	files   *FileDeletes
	svc     *ExecutionService
	exp     *store.EvalExperiment
	example *store.EvalExample
	run     *store.EvalRun
	runID   string
}

func newAgentTrialFilesFixture(t *testing.T) *agentTrialFilesFixture {
	t.Helper()
	ctx := t.Context()
	db := store.TestDB(t)
	ds := &store.EvalDataset{Name: "agent-files", CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
	if err := store.NewEvalDatasetRepo(db).Create(ctx, ds); err != nil {
		t.Fatal(err)
	}
	example := &store.EvalExample{DatasetID: ds.ID, SequenceNumber: 1, Prompt: "write the report"}
	if err := store.NewEvalExampleRepo(db).Create(ctx, example); err != nil {
		t.Fatal(err)
	}
	exp := &store.EvalExperiment{Name: "agent-files", TargetAgent: "agent", Models: "[]", RunsPerExample: 1, DatasetID: &ds.ID, CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
	if err := store.NewEvalExperimentRepo(db).Create(ctx, exp, nil); err != nil {
		t.Fatal(err)
	}
	coordinatorStart := time.Now().Add(-time.Minute).UnixMilli()
	run := &store.EvalRun{ExperimentID: exp.ID, Status: StatusRunning, ProgressTotal: 3, Model: "m", StartedBy: trialPrincipal, CoordinatorStartedAt: &coordinatorStart}
	if err := store.NewEvalRunRepo(db).Create(ctx, run); err != nil {
		t.Fatal(err)
	}
	scoped := &artifact.ScopedService{Inner: memory.New(), Scope: artifact.ScopeNamespace, Namespace: "ns"}
	files := NewFileDeletes(nil, scoped, nil)
	svc := NewExecutionService(ExecutionServiceParams{
		Namespace:   "ns",
		Runs:        store.NewEvalRunRepo(db),
		Results:     store.NewEvalRunResultRepo(db),
		Scores:      store.NewEvalRunScoreRepo(db),
		Experiments: store.NewEvalExperimentRepo(db),
		Examples:    store.NewEvalExampleRepo(db),
		Artifacts:   scoped,
		FileDeletes: files,
		Outbox:      store.NewOutboxRepo(db),
	})
	return &agentTrialFilesFixture{db: db, scoped: scoped, files: files, svc: svc, exp: exp, example: example, run: run, runID: run.ID}
}

func (f *agentTrialFilesFixture) saveAgentFile(t *testing.T, sessionID, filename string) {
	t.Helper()
	if _, err := f.scoped.Inner.Save(t.Context(), f.scoped.Resolve("agent", trialPrincipal, sessionID, filename), []byte("# report\n"), "text/markdown"); err != nil {
		t.Fatalf("save %s: %v", filename, err)
	}
}

func (f *agentTrialFilesFixture) agentFiles(t *testing.T, sessionID string) []string {
	t.Helper()
	loc := f.scoped.Resolve("agent", trialPrincipal, sessionID, "")
	keys, err := f.scoped.Inner.ListKeys(t.Context(), artifact.KeyScope{AppName: loc.AppName, UserID: loc.UserID, SessionID: loc.SessionID})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func (f *agentTrialFilesFixture) pendingTrial(taskID string) *pendingTask {
	return &pendingTask{
		taskID: taskID, exampleID: f.example.ID, example: f.example, startedAt: time.Now(),
		agentName: "agent", principal: trialPrincipal,
		messages: []map[string]any{{"payload": makeStatusMessage(map[string]any{
			"type": "artifact_saved", "filename": "report.md", "version": float64(0), "mime_type": "text/markdown",
		})}},
	}
}

func (f *agentTrialFilesFixture) fileDeleteEvents(t *testing.T) []store.OutboxEvent {
	t.Helper()
	events, err := dbutil.QueryRows[store.OutboxEvent](t.Context(), f.db,
		`SELECT id, event_type, aggregate_id, payload, next_attempt_at FROM outbox_events WHERE event_type = ? AND published = 0`, eventEvalFilesDelete)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

func (f *agentTrialFilesFixture) sentTrial(t *testing.T, taskID string) *pendingTask {
	t.Helper()
	task := f.pendingTrial(taskID)
	task.filesEventID = f.svc.parkTrialFilesDelete(t.Context(), f.runID, f.run, task)
	if task.filesEventID == "" {
		t.Fatal("sending the trial recorded no file delete")
	}
	return task
}

func TestASavedTrialDeletesTheAgentsFilesAndKeepsItsSnapshot(t *testing.T) {
	f := newAgentTrialFilesFixture(t)
	taskID, otherTask := idgen.New(), idgen.New()
	f.saveAgentFile(t, taskID, "report.md")
	f.saveAgentFile(t, taskID, "scratch.txt")
	f.saveAgentFile(t, otherTask, "report.md")
	answer := "see report.md"

	f.svc.evaluateAndSave(t.Context(), evaluateAndSaveArgs{
		RunID: f.runID, Experiment: f.exp, Task: f.pendingTrial(taskID),
		ResponseText: &answer, State: &runState{pending: map[string]*pendingTask{}},
	})
	if left := f.agentFiles(t, taskID); len(left) != 2 {
		t.Fatalf("agent files before the outbox ran = %v, want both still there", left)
	}

	runDueFileDeletes(t, f.db, f.files)

	if left := f.agentFiles(t, taskID); len(left) != 0 {
		t.Errorf("agent files left in the trial session = %v, want none", left)
	}
	if left := f.agentFiles(t, otherTask); len(left) != 1 {
		t.Errorf("files of another session = %v, want them kept", left)
	}
	snapshot, _, err := f.scoped.Inner.Load(t.Context(), f.scoped.Resolve("", EvalRunnerUserID, evalRunSnapshotSessionID(f.runID), "report.md"), nil)
	if err != nil || string(snapshot) != "# report\n" {
		t.Errorf("snapshot = %q, %v; want the copy the result points at", snapshot, err)
	}
}

func TestAnAbandonedTrialDeletesTheAgentsFilesOnlyAfterTheSettleDelay(t *testing.T) {
	f := newAgentTrialFilesFixture(t)
	taskID := idgen.New()
	f.saveAgentFile(t, taskID, "report.md")
	before := time.Now().Truncate(time.Millisecond)

	f.svc.abandonTrial(t.Context(), f.runID, f.exp, &runState{}, taskID, f.pendingTrial(taskID), silentTrialAttribution(f.exp))

	events, err := dbutil.QueryRows[store.OutboxEvent](t.Context(), f.db,
		`SELECT id, event_type, aggregate_id, payload, next_attempt_at FROM outbox_events WHERE event_type = ?`, eventEvalFilesDelete)
	if err != nil || len(events) != 1 {
		t.Fatalf("file delete events = %v, %v; want one", events, err)
	}
	if due := time.UnixMilli(events[0].NextAttemptAt); due.Before(before.Add(abandonedTrialSettleDelay)) {
		t.Errorf("delete due at %s, want no earlier than %s: the agent may still write until the cancel lands", due, before.Add(abandonedTrialSettleDelay))
	}
	runDueFileDeletes(t, f.db, f.files)
	if left := f.agentFiles(t, taskID); len(left) != 1 {
		t.Fatalf("agent files before the delay = %v, want them kept", left)
	}

	if err := f.files.PublishOutboxEvent(context.WithoutCancel(t.Context()), events[0]); err != nil {
		t.Fatal(err)
	}
	if left := f.agentFiles(t, taskID); len(left) != 0 {
		t.Errorf("agent files after the delayed delete = %v, want none", left)
	}
}

func TestAnAgentSessionDeleteKeepsTheUsersOwnFiles(t *testing.T) {
	t.Parallel()
	scoped := &artifact.ScopedService{Inner: memory.New(), Scope: artifact.ScopeNamespace, Namespace: "ns"}
	ctx := t.Context()
	for _, name := range []string{"report.md", "user:profile.md"} {
		if _, err := scoped.Inner.Save(ctx, scoped.Resolve("agent", trialPrincipal, "task-1", name), []byte("x"), "text/plain"); err != nil {
			t.Fatal(err)
		}
	}
	deleter := fileDeleter{artifacts: scoped}

	if err := deleter.delete(ctx, fileDeletes{AgentSessions: []store.EvalAgentSession{{AgentName: "agent", UserID: trialPrincipal, SessionID: "task-1"}}}); err != nil {
		t.Fatal(err)
	}

	keys, err := scoped.Inner.ListKeys(ctx, artifact.KeyScope{AppName: "ns", UserID: trialPrincipal, SessionID: "task-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0] != "user:profile.md" {
		t.Errorf("keys left = %v, want only the user-scoped file", keys)
	}
}

func TestATrialLeftBehindByAStoppedPlatformDeletesItsFilesAfterTheRunDeadline(t *testing.T) {
	f := newAgentTrialFilesFixture(t)
	taskID := idgen.New()
	f.saveAgentFile(t, taskID, "report.md")

	f.sentTrial(t, taskID)

	events := f.fileDeleteEvents(t)
	if len(events) != 1 {
		t.Fatalf("file delete events after sending = %d, want one", len(events))
	}
	deadline := time.UnixMilli(*f.run.CoordinatorStartedAt).Add(time.Duration(f.run.ProgressTotal) * f.svc.cfg.ExampleBudget)
	if due := time.UnixMilli(events[0].NextAttemptAt); !due.Equal(deadline.Add(f.svc.cfg.WatchdogInterval + f.svc.cfg.DBOpTimeout + 10*time.Minute)) {
		t.Errorf("delete due at %s, want the run deadline %s plus the margin: the trial can still be saved until then", due, deadline)
	}
	runDueFileDeletes(t, f.db, f.files)
	if left := f.agentFiles(t, taskID); len(left) != 1 {
		t.Fatalf("agent files before the deadline = %v, want them kept", left)
	}

	if err := f.files.PublishOutboxEvent(context.WithoutCancel(t.Context()), events[0]); err != nil {
		t.Fatal(err)
	}
	if left := f.agentFiles(t, taskID); len(left) != 0 {
		t.Errorf("agent files after the deadline = %v, want none", left)
	}
}

func TestSavingASentTrialMovesItsOwnDeleteForward(t *testing.T) {
	f := newAgentTrialFilesFixture(t)
	taskID := idgen.New()
	f.saveAgentFile(t, taskID, "report.md")
	task := f.sentTrial(t, taskID)
	answer := "see report.md"

	f.svc.evaluateAndSave(t.Context(), evaluateAndSaveArgs{
		RunID: f.runID, Experiment: f.exp, Task: task,
		ResponseText: &answer, State: &runState{pending: map[string]*pendingTask{}},
	})

	events := f.fileDeleteEvents(t)
	if len(events) != 1 || events[0].ID != task.filesEventID {
		t.Fatalf("file delete events = %v, want only the one recorded when the trial was sent", events)
	}
	runDueFileDeletes(t, f.db, f.files)
	if left := f.agentFiles(t, taskID); len(left) != 0 {
		t.Errorf("agent files after the save = %v, want none", left)
	}
}

func TestAbandoningASentTrialKeepsItsDeleteUntilAfterTheRunDeadline(t *testing.T) {
	f := newAgentTrialFilesFixture(t)
	taskID := idgen.New()
	task := f.sentTrial(t, taskID)
	parked := f.fileDeleteEvents(t)

	f.svc.abandonTrial(t.Context(), f.runID, f.exp, &runState{}, taskID, task, silentTrialAttribution(f.exp))

	events := f.fileDeleteEvents(t)
	if len(events) != 1 || events[0].ID != task.filesEventID {
		t.Fatalf("file delete events = %v, want only the one recorded when the trial was sent", events)
	}
	if events[0].NextAttemptAt != parked[0].NextAttemptAt {
		t.Errorf("delete due at %s after the abandon, want it still after the run deadline at %s: an agent whose cancel is lost keeps writing",
			time.UnixMilli(events[0].NextAttemptAt), time.UnixMilli(parked[0].NextAttemptAt))
	}
}

func TestATrialTheAgentReceivedHasItsDeleteRecorded(t *testing.T) {
	db := store.TestDB(t)
	ctx := t.Context()
	ds := &store.EvalDataset{Name: "parked", CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
	if err := store.NewEvalDatasetRepo(db).Create(ctx, ds); err != nil {
		t.Fatal(err)
	}
	if err := store.NewEvalExampleRepo(db).Create(ctx, &store.EvalExample{DatasetID: ds.ID, SequenceNumber: 1, Prompt: "write the report"}); err != nil {
		t.Fatal(err)
	}
	htype := "valid_json"
	ev := &store.EvalEvaluator{Name: "exact", Type: "heuristic", HeuristicType: &htype, CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
	if err := store.NewEvalEvaluatorRepo(db).Create(ctx, ev); err != nil {
		t.Fatal(err)
	}
	exp := &store.EvalExperiment{Name: "parked", TargetAgent: "agent", Models: "[]", RunsPerExample: 1, MaxWorkers: 1, DatasetID: &ds.ID, CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
	if err := store.NewEvalExperimentRepo(db).Create(ctx, exp, []string{ev.ID}); err != nil {
		t.Fatal(err)
	}
	br := broker.NewDevBroker()
	if err := br.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = br.Disconnect(context.Background()) })
	queue, err := br.CreateDirectSubscription()
	if err != nil {
		t.Fatal(err)
	}
	if err = br.Subscribe(queue, a2a.AgentRequestTopic("ns", "agent")); err != nil {
		t.Fatal(err)
	}
	scoped := &artifact.ScopedService{Inner: memory.New(), Scope: artifact.ScopeNamespace, Namespace: "ns"}
	runs := store.NewEvalRunRepo(db)
	exec := NewExecutionService(ExecutionServiceParams{
		Namespace: "ns", Broker: br, BrokerCli: NewBrokerClient(br, "ns", nil, nil),
		Storage: NewStorageService(nil, "ns"), Artifacts: scoped,
		Runs: runs, Results: store.NewEvalRunResultRepo(db), Scores: store.NewEvalRunScoreRepo(db),
		Experiments: store.NewEvalExperimentRepo(db), Examples: store.NewEvalExampleRepo(db),
		FileDeletes: NewFileDeletes(nil, scoped, nil), Outbox: store.NewOutboxRepo(db),
		Config: ExecutionConfig{ExampleBudget: time.Minute, WatchdogInterval: time.Hour, DBOpTimeout: 30 * time.Second, ScoringConcurrency: 1},
	})
	if err = exec.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(exec.Stop)
	runSvc := NewRunService(RunServiceParams{
		Runs: runs, Results: store.NewEvalRunResultRepo(db), Experiments: store.NewEvalExperimentRepo(db),
		Examples: store.NewEvalExampleRepo(db), Evaluators: store.NewEvalEvaluatorRepo(db),
		Trigger: NewTriggerPublisher(br, "ns"), Storage: NewStorageService(nil, "ns"),
	})
	if _, err = runSvc.TriggerRuns(ctx, exp.ID, trialPrincipal, "parked", "manual"); err != nil {
		t.Fatal(err)
	}

	receiveCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	msg, err := br.Receive(receiveCtx, queue)
	if err != nil || msg == nil {
		t.Fatalf("the agent received no trial: %v", err)
	}
	var req struct {
		Params struct {
			Message struct {
				TaskID string `json:"taskId"`
			} `json:"message"`
		} `json:"params"`
	}
	if err = json.Unmarshal(msg.Payload, &req); err != nil || req.Params.Message.TaskID == "" {
		t.Fatalf("trial request = %s, %v; want a task id", msg.Payload, err)
	}

	events, err := dbutil.QueryRows[store.OutboxEvent](ctx, db,
		`SELECT id, event_type, aggregate_id, payload, next_attempt_at FROM outbox_events WHERE event_type = ? AND published = 0`, eventEvalFilesDelete)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(events[0].Payload, req.Params.Message.TaskID) {
		t.Fatalf("file delete events when the agent got the trial = %v, want one for its session", events)
	}
	if due := time.UnixMilli(events[0].NextAttemptAt); !due.After(time.Now().Add(exec.cfg.WatchdogInterval + exec.cfg.DBOpTimeout + 10*time.Minute)) {
		t.Errorf("delete due at %s, want it held until after the run deadline", due)
	}
}

func TestTheOutboxDeletesTheFilesOfATrialLeftByAStoppedPlatformOnceItsDeleteFallsDue(t *testing.T) {
	db := store.TestDB(t)
	if db.Dialect() == "postgres" {
		t.Skip("runs under fake time, and the Postgres pool's own goroutines reset timers from outside the synctest bubble; the SQLite run covers it")
	}
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		ds := &store.EvalDataset{Name: "left", CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
		if err := store.NewEvalDatasetRepo(db).Create(ctx, ds); err != nil {
			t.Fatal(err)
		}
		if err := store.NewEvalExampleRepo(db).Create(ctx, &store.EvalExample{DatasetID: ds.ID, SequenceNumber: 1, Prompt: "write the report"}); err != nil {
			t.Fatal(err)
		}
		htype := "valid_json"
		ev := &store.EvalEvaluator{Name: "json", Type: "heuristic", HeuristicType: &htype, CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
		if err := store.NewEvalEvaluatorRepo(db).Create(ctx, ev); err != nil {
			t.Fatal(err)
		}
		exp := &store.EvalExperiment{Name: "left", TargetAgent: "agent", Models: "[]", RunsPerExample: 1, MaxWorkers: 1, DatasetID: &ds.ID, CreatedBy: trialPrincipal, UpdatedBy: trialPrincipal}
		if err := store.NewEvalExperimentRepo(db).Create(ctx, exp, []string{ev.ID}); err != nil {
			t.Fatal(err)
		}
		br := broker.NewDevBroker()
		if err := br.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = br.Disconnect(context.Background()) }()
		agentQueue, err := br.CreateDirectSubscription()
		if err != nil {
			t.Fatal(err)
		}
		if err = br.Subscribe(agentQueue, a2a.AgentRequestTopic("ns", "agent")); err != nil {
			t.Fatal(err)
		}
		scoped := &artifact.ScopedService{Inner: memory.New(), Scope: artifact.ScopeNamespace, Namespace: "ns"}
		files := NewFileDeletes(nil, scoped, nil)
		runs := store.NewEvalRunRepo(db)
		cfg := ExecutionConfig{ExampleBudget: time.Minute, WatchdogInterval: time.Minute, DBOpTimeout: 30 * time.Second, ScoringConcurrency: 1}
		exec := NewExecutionService(ExecutionServiceParams{
			Namespace: "ns", Broker: br, BrokerCli: NewBrokerClient(br, "ns", nil, nil),
			Storage: NewStorageService(nil, "ns"), Artifacts: scoped,
			Runs: runs, Results: store.NewEvalRunResultRepo(db), Scores: store.NewEvalRunScoreRepo(db),
			Experiments: store.NewEvalExperimentRepo(db), Examples: store.NewEvalExampleRepo(db),
			FileDeletes: files, Outbox: store.NewOutboxRepo(db), Config: cfg,
		})
		if err = exec.Start(ctx); err != nil {
			t.Fatal(err)
		}
		runSvc := NewRunService(RunServiceParams{
			Runs: runs, Results: store.NewEvalRunResultRepo(db), Experiments: store.NewEvalExperimentRepo(db),
			Examples: store.NewEvalExampleRepo(db), Evaluators: store.NewEvalEvaluatorRepo(db),
			Trigger: NewTriggerPublisher(br, "ns"), Storage: NewStorageService(nil, "ns"),
		})
		if _, err = runSvc.TriggerRuns(ctx, exp.ID, trialPrincipal, "left", "manual"); err != nil {
			t.Fatal(err)
		}
		receiveCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		msg, err := br.Receive(receiveCtx, agentQueue)
		if err != nil || msg == nil {
			t.Fatalf("the agent received no trial: %v", err)
		}
		var req struct {
			Params struct {
				Message struct {
					TaskID string `json:"taskId"`
				} `json:"message"`
			} `json:"params"`
		}
		if err = json.Unmarshal(msg.Payload, &req); err != nil {
			t.Fatal(err)
		}
		trialFile := scoped.Resolve("agent", rbac.EvalSystemUserSub, req.Params.Message.TaskID, "report.md")
		if _, err = scoped.Inner.Save(ctx, trialFile, []byte("# report\n"), "text/markdown"); err != nil {
			t.Fatal(err)
		}
		agentFiles := func() int {
			keys, listErr := scoped.Inner.ListKeys(ctx, artifact.KeyScope{AppName: trialFile.AppName, UserID: trialFile.UserID, SessionID: trialFile.SessionID})
			if listErr != nil {
				t.Fatal(listErr)
			}
			return len(keys)
		}

		exec.Stop()
		poller := platpkg.NewOutboxPoller(store.NewOutboxRepo(db), files, platpkg.DefaultOutboxPollerConfig(), slog.New(slog.DiscardHandler))
		if err = poller.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = poller.Stop(context.Background()) }()
		run, err := runs.ListByExperiment(ctx, exp.ID)
		if err != nil || len(run) != 1 || run[0].CoordinatorStartedAt == nil {
			t.Fatalf("runs of the experiment = %v, %v; want one with a coordinator start", run, err)
		}
		due := time.UnixMilli(*run[0].CoordinatorStartedAt).Add(cfg.ExampleBudget + cfg.WatchdogInterval + cfg.DBOpTimeout + 10*time.Minute)

		time.Sleep(time.Until(due.Add(-time.Minute)))
		synctest.Wait()
		if left := agentFiles(); left != 1 {
			t.Fatalf("trial files a minute before the delete is due = %d, want 1: the trial could still be saved", left)
		}

		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if left := agentFiles(); left != 0 {
			t.Errorf("trial files after the delete fell due = %d, want 0", left)
		}
	})
}
