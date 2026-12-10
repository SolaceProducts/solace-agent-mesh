// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

func BenchmarkCheckpointWrite(b *testing.B) {
	for _, tc := range []struct {
		nodes, outputBytes int
	}{
		{4, 1 << 10},
		{20, 1 << 10},
		{20, 16 << 10},
	} {
		b.Run(fmt.Sprintf("nodes=%d/output=%dKiB", tc.nodes, tc.outputBytes>>10), func(b *testing.B) {
			db, err := wfstore.Open("sqlite:///"+filepath.Join(b.TempDir(), "bench.db"), slog.Default())
			if err != nil {
				b.Fatalf("open: %v", err)
			}
			b.Cleanup(func() { _ = db.Close() })
			if err := db.Migrate(context.Background()); err != nil {
				b.Fatalf("migrate: %v", err)
			}
			w := &WorkflowInstance{checkpointRepo: wfstore.NewRunRepo(db), logger: slog.Default()}
			state := NewExecutionState("bench", "0190a1b2-0000-7000-8000-0000000be4c0")
			output := strings.Repeat("x", tc.outputBytes)
			for i := range tc.nodes {
				id := fmt.Sprintf("n%d", i)
				state.NodeOutputs[id] = map[string]any{"output": map[string]any{"text": output}}
				state.CompletedNodes[id] = "sub-" + id
			}
			execCtx := NewExecutionContext(context.Background(), "bench-task", "ctx", nil, a2a.UserProperties{UserID: "alice"}, false)
			defer execCtx.Cancel()
			e := &DAGExecutor{cfg: &WorkflowConfig{Name: "bench"}, state: state, execCtx: execCtx, instance: w, logger: slog.Default()}

			b.ResetTimer()
			for i := range b.N {
				state.NodeOutputs["workflow"]["step"] = i
				e.writeCheckpointLocked()
			}
			b.StopTimer()
			b.ReportMetric(float64(len(e.checkpoint.last)), "snapshot-bytes")
			if e.checkpoint.last == nil {
				b.Fatal("checkpoint writes did not land")
			}
		})
	}
}

const checkpointBenchPostgresEnv = "SAM_CHECKPOINT_BENCH_POSTGRES_URL"

func BenchmarkCheckpointMapRun(b *testing.B) {
	stores := []struct{ name, url string }{{name: "sqlite"}, {name: "postgres", url: os.Getenv(checkpointBenchPostgresEnv)}}
	for _, store := range stores {
		for _, branches := range []int{100, 300} {
			b.Run(fmt.Sprintf("%s/branches=%d", store.name, branches), func(b *testing.B) {
				url := store.url
				switch {
				case store.name == "sqlite":
					url = "sqlite:///" + filepath.Join(b.TempDir(), "bench.db")
				case url == "":
					b.Skipf("set %s to run against Postgres", checkpointBenchPostgresEnv)
				}
				benchmarkMapRun(b, url, branches)
			})
		}
	}
}

func mapRunWorkflow(branches int) *WorkflowConfig {
	items := make([]any, branches)
	for i := range items {
		items[i] = fmt.Sprintf("item-%d", i)
	}
	return &WorkflowConfig{
		Name:      "fanout-bench",
		Namespace: "test-ns",
		Nodes: []*NodeConfig{
			{ID: "fanout", Type: "map", ItemsExpression: items, TemplateNode: "item"},
			{ID: "item", Type: "agent", AgentName: "itemWorker", Timeout: time.Hour},
		},
	}
}

type mapRunCost struct {
	bytesWritten int64
	writes       int64
	advances     int64
	advanceTime  time.Duration
	finalHold    time.Duration
}

func benchmarkMapRun(b *testing.B, url string, branches int) {
	cfg := mapRunWorkflow(branches)
	cfg.HILDatabaseURL = url
	w := NewWorkflowInstance(cfg)
	w.logger = slog.New(slog.DiscardHandler)
	if err := w.Init(b.Context(), nil, &stubServices{brk: &capturingBroker{}, features: checkpointFlag(), logger: w.logger}); err != nil {
		b.Fatalf("Init: %v", err)
	}
	if err := w.Start(b.Context()); err != nil {
		b.Fatalf("Start: %v", err)
	}
	b.Cleanup(func() { _ = w.Stop(context.Background()) })
	if w.checkpointStore() == nil {
		b.Fatal("checkpoint store did not open")
	}
	output := map[string]any{"text": strings.Repeat("x", 512)}

	var total mapRunCost
	b.ResetTimer()
	for range b.N {
		total.add(runMapToCompletion(b, w, idgen.New(), output))
	}
	b.StopTimer()
	runs := float64(b.N)
	b.ReportMetric(float64(total.bytesWritten)/runs, "bytes-written/run")
	b.ReportMetric(float64(total.writes)/runs, "writes/run")
	b.ReportMetric(float64(total.advanceTime.Microseconds())/float64(total.advances), "µs/advance")
	b.ReportMetric(float64(total.finalHold.Microseconds())/runs, "µs-final-hold/run")
}

func (c *mapRunCost) add(o mapRunCost) {
	c.bytesWritten += o.bytesWritten
	c.writes += o.writes
	c.advances += o.advances
	c.advanceTime += o.advanceTime
	c.finalHold += o.finalHold
}

func (c *mapRunCost) noteWrite(e *DAGExecutor, before []byte) []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	last := e.checkpoint.last
	if len(last) > 0 && !bytes.Equal(last, before) {
		c.bytesWritten += int64(len(last))
		c.writes++
	}
	return last
}

func runMapToCompletion(b *testing.B, w *WorkflowInstance, taskID string, output map[string]any) mapRunCost {
	b.Helper()
	var cost mapRunCost
	req, bmsg := authzTaskMessage(taskID, a2a.UserProperties{UserID: "alice", ReplyTo: checkpointReplyTo})
	msg := broker.NewDeliveredMessage("m-"+taskID, "", bmsg.Payload, func() {}, func() {})
	msg.UserProperties = bmsg.UserProperties
	w.handleTaskRequest(b.Context(), *req, msg)
	exec := executionFor(w, taskID)
	if exec == nil {
		b.Fatal("the run did not start")
	}
	e := exec.Executor
	last := cost.noteWrite(e, nil)
	e.mu.Lock()
	branches := slices.Clone(e.state.ActiveBranches["fanout"])
	e.mu.Unlock()
	for n, branch := range branches {
		started := time.Now()
		_ = e.Advance(b.Context(), &EventNodeComplete{
			NodeID: "fanout", SubTaskID: branch.SubTaskID, Output: output, MapNodeID: "fanout", ItemIndex: branch.Index,
		})
		took := time.Since(started)
		if n == len(branches)-1 {
			cost.finalHold = took
			continue
		}
		cost.advances++
		cost.advanceTime += took
		last = cost.noteWrite(e, last)
	}
	e.mu.Lock()
	finalized := e.state.Finalized
	e.mu.Unlock()
	if !finalized {
		b.Fatal("the run did not finish")
	}
	return cost
}
