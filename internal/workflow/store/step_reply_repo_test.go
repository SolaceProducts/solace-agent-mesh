// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"fmt"
	"testing"
	"time"
)

func TestStepReply_TheFirstRecordedCopyIsKept(t *testing.T) {
	runs := NewRunRepo(openTestDB(t))
	ctx := t.Context()

	if err := runs.RecordStepReply(ctx, "wf", "sub-1", []byte(`{"first":true}`)); err != nil {
		t.Fatalf("record first copy: %v", err)
	}
	if err := runs.RecordStepReply(ctx, "wf", "sub-1", []byte(`{"second":true}`)); err != nil {
		t.Fatalf("record second copy: %v", err)
	}

	payload, found, err := runs.StepReply(ctx, "wf", "sub-1")
	if err != nil || !found || string(payload) != `{"first":true}` {
		t.Fatalf("StepReply = %q, found %v, err %v; want the first copy", payload, found, err)
	}
	if _, found, err := runs.StepReply(ctx, "wf", "sub-unknown"); err != nil || found {
		t.Fatalf("StepReply of an unrecorded sub-task: found %v, err %v; want not found", found, err)
	}
}

func TestStepReply_DeleteOlderThanRemovesOnlyRepliesReceivedBeforeTheCutoff(t *testing.T) {
	runs := NewRunRepo(openTestDB(t))
	ctx := t.Context()
	if err := runs.RecordStepReply(ctx, "wf", "sub-old", []byte(`{}`)); err != nil {
		t.Fatalf("record: %v", err)
	}

	kept, err := runs.DeleteStepRepliesOlderThan(ctx, time.Now().Add(-time.Hour).UnixMilli(), 10)
	if err != nil || kept != 0 {
		t.Fatalf("delete with a cutoff before the reply: deleted %d, err %v; want 0", kept, err)
	}
	deleted, err := runs.DeleteStepRepliesOlderThan(ctx, time.Now().Add(time.Hour).UnixMilli(), 10)
	if err != nil || deleted != 1 {
		t.Fatalf("delete with a cutoff after the reply: deleted %d, err %v; want 1", deleted, err)
	}
	if _, found, _ := runs.StepReply(ctx, "wf", "sub-old"); found {
		t.Fatal("the deleted reply is still stored")
	}
}

func TestStepReply_FailsOnAClosedDatabase(t *testing.T) {
	db := openTestDB(t)
	runs := NewRunRepo(db)
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := runs.RecordStepReply(t.Context(), "wf", "sub-1", []byte(`{}`)); err == nil {
		t.Error("RecordStepReply on a closed database returned no error")
	}
	if _, _, err := runs.StepReply(t.Context(), "wf", "sub-1"); err == nil {
		t.Error("StepReply on a closed database returned no error")
	}
	if _, err := runs.DeleteStepRepliesOlderThan(t.Context(), 0, 1); err == nil {
		t.Error("DeleteStepRepliesOlderThan on a closed database returned no error")
	}
}

func TestStepReply_DeleteOlderThanRemovesAtMostItsLimitPerCall(t *testing.T) {
	runs := NewRunRepo(openTestDB(t))
	ctx := t.Context()
	for i := range 5 {
		if err := runs.RecordStepReply(ctx, "wf", fmt.Sprintf("sub-%d", i), []byte(`{}`)); err != nil {
			t.Fatalf("record: %v", err)
		}
	}
	cutoff := time.Now().Add(time.Hour).UnixMilli()

	var batches []int64
	for range 4 {
		deleted, err := runs.DeleteStepRepliesOlderThan(ctx, cutoff, 2)
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
		batches = append(batches, deleted)
	}
	if fmt.Sprint(batches) != "[2 2 1 0]" {
		t.Fatalf("rows deleted per call with limit 2 = %v, want [2 2 1 0]", batches)
	}
}

func TestStepReply_IsScopedToTheWorkflowThatRecordedIt(t *testing.T) {
	runs := NewRunRepo(openTestDB(t))
	ctx := t.Context()

	if err := runs.RecordStepReply(ctx, "wf-alice", "sub-1", []byte(`{"from":"alice"}`)); err != nil {
		t.Fatalf("record alice copy: %v", err)
	}
	if err := runs.RecordStepReply(ctx, "wf-bob", "sub-1", []byte(`{"from":"bob"}`)); err != nil {
		t.Fatalf("record bob copy: %v", err)
	}

	for workflow, want := range map[string]string{"wf-alice": `{"from":"alice"}`, "wf-bob": `{"from":"bob"}`} {
		payload, found, err := runs.StepReply(ctx, workflow, "sub-1")
		if err != nil || !found || string(payload) != want {
			t.Errorf("StepReply(%s) = %q, found %v, err %v; want %s", workflow, payload, found, err, want)
		}
	}
	if _, found, err := runs.StepReply(ctx, "wf-carol", "sub-1"); err != nil || found {
		t.Errorf("StepReply of a workflow that recorded nothing: found %v, err %v; want not found", found, err)
	}

	deleted, err := runs.DeleteStepRepliesOlderThan(ctx, time.Now().Add(time.Hour).UnixMilli(), 10)
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteStepRepliesOlderThan = %d, %v; want both workflows rows deleted", deleted, err)
	}
}

func TestStepReply_PurgeRemovesOnlyTheOldRowWhenTwoWorkflowsShareASubTaskID(t *testing.T) {
	db := openTestDB(t)
	runs := NewRunRepo(db)
	ctx := t.Context()

	if _, err := db.ExecContext(ctx,
		`INSERT INTO workflow_step_reply (sub_task_id, workflow_name, payload, received_at) VALUES (?, ?, ?, ?)`,
		"sub-1", "wf-alice", "{}", time.Now().Add(-2*time.Hour).UnixMilli()); err != nil {
		t.Fatalf("insert old row: %v", err)
	}
	if err := runs.RecordStepReply(ctx, "wf-bob", "sub-1", []byte(`{}`)); err != nil {
		t.Fatalf("record fresh row: %v", err)
	}

	deleted, err := runs.DeleteStepRepliesOlderThan(ctx, time.Now().Add(-time.Hour).UnixMilli(), 10)
	if err != nil || deleted != 1 {
		t.Fatalf("DeleteStepRepliesOlderThan = %d, %v; want only the old row deleted", deleted, err)
	}
	if _, found, err := runs.StepReply(ctx, "wf-bob", "sub-1"); err != nil || !found {
		t.Errorf("fresh row of wf-bob: found %v, err %v; want it kept", found, err)
	}
	if _, found, err := runs.StepReply(ctx, "wf-alice", "sub-1"); err != nil || found {
		t.Errorf("old row of wf-alice: found %v, err %v; want it deleted", found, err)
	}
}
