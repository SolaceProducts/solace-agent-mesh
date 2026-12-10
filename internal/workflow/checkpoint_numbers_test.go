// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package workflow

import (
	"encoding/json"
	"log/slog"
	"math"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
	wfstore "github.com/SolaceProducts/solace-agent-mesh/internal/workflow/store"
)

const pastFloatPrecision = int64(1<<53 + 1)

func withOpenStore(t *testing.T, w *WorkflowInstance) {
	t.Helper()
	db, err := wfstore.Open("sqlite:///"+filepath.Join(t.TempDir(), "wf.db"), slog.Default())
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	w.pausedMu.Lock()
	w.pausedDB, w.pausedRepo = db, wfstore.NewPausedRepo(db)
	w.pausedMu.Unlock()
}

func mapRunOverRows(t *testing.T, rows any, storeOpen bool) *decisionRun {
	t.Helper()
	run := newDecisionRun(t, mapOverToolRowsWorkflow, &fakeJev{}, false)
	run.tools["rows"].returnResult = tool.OK("rows", tool.WithData(map[string]any{"result_preview": rows}))
	echo := &recordingTool{fakeTool: &fakeTool{name: "echo_tool"}}
	ts := tool.NewSet()
	for _, ft := range []tool.Tool{run.tools["rows"], echo} {
		if err := ts.Register(ft); err != nil {
			t.Fatalf("register: %v", err)
		}
	}
	run.e.instance.tools = ts
	if storeOpen {
		withOpenStore(t, run.e.instance)
	}
	run.execute(t)
	return run
}

func roundTripState(t *testing.T, state *WorkflowExecutionState, dag *DependencyGraph) *WorkflowExecutionState {
	t.Helper()
	snapshot, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	restored, err := decodeStateSnapshot(string(snapshot))
	if err != nil {
		t.Fatalf("decode state: %v", err)
	}
	restoreMetadataTypes(restored.Metadata, dag)
	return restored
}

func TestCheckpointRestore_MapItemsComeBackDeepEqualToTheLiveRun(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		rows any
	}{
		{name: "struct rows with an id past float precision", rows: []idRow{{ID: pastFloatPrecision}, {ID: 2}}},
		{name: "uint64 past int64", rows: []bigUintRow{{U: math.MaxUint64}}},
		{name: "int64 list", rows: []int64{1, pastFloatPrecision, math.MinInt64}},
		{name: "int list", rows: []int{1, 2}},
		{name: "map rows with fractions", rows: []map[string]any{{"text": "late parcel", "score": 1.5, "n": int64(3)}}},
		{name: "rows as decoded from JSON", rows: []any{map[string]any{"text": "wrong size", "n": float64(3), "big": float64(1e18)}}},
		{name: "struct rows", rows: []row{{Text: "late parcel"}}},
		{name: "nested ids", rows: []idsRow{{IDs: []int64{1, pastFloatPrecision}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			run := mapRunOverRows(t, tc.rows, true)

			run.e.mu.Lock()
			defer run.e.mu.Unlock()
			if failed := run.e.state.ErrorState; failed != nil {
				t.Fatalf("workflow failed: %+v", failed)
			}
			live, ok := run.e.state.Metadata["each_items"].([]any)
			if !ok || len(live) == 0 {
				t.Fatalf("live map items = %#v, want the rows", run.e.state.Metadata["each_items"])
			}
			restored := roundTripState(t, run.e.state, run.e.dag)
			if got := restored.Metadata["each_items"]; !reflect.DeepEqual(got, any(live)) {
				t.Errorf("restored map items = %#v, want the live run's %#v", got, live)
			}
		})
	}
}

func TestCheckpointRestore_KeepsIntegersPastFloatPrecisionInNodeOutputs(t *testing.T) {
	t.Parallel()
	state := NewExecutionState("numbers", "0190a1b2-0000-7000-8000-00000000a001")
	state.NodeOutputs["rows"] = map[string]any{"output": map[string]any{
		"id":    pastFloatPrecision,
		"max":   uint64(math.MaxUint64),
		"ids":   []any{int64(1), pastFloatPrecision},
		"score": 1.5,
		"count": float64(3),
		"big":   float64(1e18),
	}}
	restored := roundTripState(t, state, nil)
	out, _ := restored.NodeOutputs["rows"]["output"].(map[string]any)
	want := map[string]any{
		"id":    pastFloatPrecision,
		"max":   uint64(math.MaxUint64),
		"ids":   []any{float64(1), pastFloatPrecision},
		"score": 1.5,
		"count": float64(3),
		"big":   float64(1e18),
	}
	if !reflect.DeepEqual(out, want) {
		t.Errorf("restored output = %#v, want %#v", out, want)
	}
}

func TestHILRebuild_KeepsMapItemsPastFloatPrecision(t *testing.T) {
	t.Parallel()
	w, _ := newHILWorkflow(t)
	state := NewExecutionState(w.cfg.Name, "0190a1b2-0000-7000-8000-00000000a002")
	items, err := asStoredItems([]any{map[string]any{"id": pastFloatPrecision}})
	if err != nil {
		t.Fatalf("normalise items: %v", err)
	}
	state.Metadata["each_items"] = items
	snapshot, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	exec, err := w.rebuildExecution(string(snapshot), `{"task_id":"t-1"}`, nil)
	if err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	defer exec.Context.Cancel()
	want := []any{map[string]any{"id": pastFloatPrecision}}
	if got := exec.State.Metadata["each_items"]; !reflect.DeepEqual(got, any(want)) {
		t.Errorf("rebuilt map items = %#v, want %#v", got, want)
	}
}

func TestPausedRouting_KeepsToolArgumentsPastFloatPrecision(t *testing.T) {
	t.Parallel()
	raw, err := json.Marshal(persistedRouting{NodeID: "n1", PendingArgs: map[string]any{"account": pastFloatPrecision}})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	routing, err := routingOf(wfstore.PausedWorkflow{Routing: string(raw)})
	if err != nil {
		t.Fatalf("decode routing: %v", err)
	}
	if got := routing.PendingArgs["account"]; got != any(pastFloatPrecision) {
		t.Errorf("pending tool argument = %#v, want %d", got, pastFloatPrecision)
	}
}

func TestStoredNumber_OutOfRangeIsAnError(t *testing.T) {
	t.Parallel()
	if _, err := decodeStateSnapshot(`{"metadata":{"x":1e400}}`); err == nil {
		t.Error("a snapshot with a number out of float range decoded, want an error")
	}
}

func TestMapItems_KeepTheirGoTypesWhenNoStoreHoldsTheRun(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		storeOpen bool
		want      any
	}{
		{name: "no store", storeOpen: false, want: int64(3)},
		{name: "store open", storeOpen: true, want: float64(3)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := mapRunOverRows(t, []int64{3}, tc.storeOpen)
			run.e.mu.Lock()
			defer run.e.mu.Unlock()
			live, _ := run.e.state.Metadata["each_items"].([]any)
			if len(live) != 1 || live[0] != tc.want {
				t.Errorf("live map items = %#v, want [%#v]", live, tc.want)
			}
		})
	}
}

func TestStoredNumbers_PrintTheDigitsTheLiveValueHad(t *testing.T) {
	t.Parallel()
	values := []any{
		int64(1 << 60), uint64(1 << 63), int64(math.MinInt64), pastFloatPrecision,
		uint64(math.MaxUint64), float64(1e18), float64(3), 1.5, int64(0),
	}
	for _, v := range values {
		before, err := json.Marshal([]any{v})
		if err != nil {
			t.Fatalf("marshal %#v: %v", v, err)
		}
		items, err := asStoredItems([]any{v})
		if err != nil {
			t.Fatalf("normalise %#v: %v", v, err)
		}
		if after, _ := json.Marshal(items); string(after) != string(before) {
			t.Errorf("map item %#v prints %s after normalising, want %s", v, after, before)
		}
		if got := stringifyTemplateValue(items[0]); got != stringifyTemplateValue(v) {
			t.Errorf("map item %#v renders %q after normalising, want %q", v, got, stringifyTemplateValue(v))
		}

		routing, err := json.Marshal(persistedRouting{NodeID: "n1", PendingArgs: map[string]any{"value": v}})
		if err != nil {
			t.Fatalf("marshal routing: %v", err)
		}
		restored, err := routingOf(wfstore.PausedWorkflow{Routing: string(routing)})
		if err != nil {
			t.Fatalf("decode routing: %v", err)
		}
		if after, _ := json.Marshal([]any{restored.PendingArgs["value"]}); string(after) != string(before) {
			t.Errorf("pending tool argument %#v prints %s after a restore, want %s", v, after, before)
		}
	}
}

func TestStoredJSON_WithDataAfterTheValueIsRejected(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{} x`, `{}{"metadata":{}}`, `{} 5`} {
		if _, err := decodeStateSnapshot(raw); err == nil {
			t.Errorf("snapshot %q decoded, want an error for the data after the value", raw)
		}
		if _, err := routingOf(wfstore.PausedWorkflow{Routing: raw}); err == nil {
			t.Errorf("routing %q decoded, want an error for the data after the value", raw)
		}
	}
	if _, err := decodeStateSnapshot("{}\n "); err != nil {
		t.Errorf("snapshot with trailing whitespace = %v, want it decoded", err)
	}
}
