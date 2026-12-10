// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"fmt"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type stepReplyRow struct {
	Payload string `db:"payload"`
}

func (r *RunRepo) RecordStepReply(ctx context.Context, workflowName, subTaskID string, payload []byte) error {
	_, err := r.db.ExecContext(ctx,
		`INSERT INTO workflow_step_reply (sub_task_id, workflow_name, payload, received_at)
		 VALUES (?, ?, ?, ?)
		 ON CONFLICT (workflow_name, sub_task_id) DO NOTHING`,
		subTaskID, workflowName, string(payload), nowMillis())
	if err != nil {
		return fmt.Errorf("record workflow step reply: %w", err)
	}
	return nil
}

func (r *RunRepo) StepReply(ctx context.Context, workflowName, subTaskID string) ([]byte, bool, error) {
	row, err := dbutil.QueryRow[stepReplyRow](ctx, r.db,
		`SELECT payload FROM workflow_step_reply WHERE workflow_name = ? AND sub_task_id = ?`, workflowName, subTaskID)
	if err != nil {
		return nil, false, fmt.Errorf("get workflow step reply: %w", err)
	}
	if row == nil {
		return nil, false, nil
	}
	return []byte(row.Payload), true, nil
}

func (r *RunRepo) DeleteStepRepliesOlderThan(ctx context.Context, cutoff int64, limit int) (int64, error) {
	res, err := r.db.ExecContext(ctx,
		`DELETE FROM workflow_step_reply WHERE (workflow_name, sub_task_id) IN (
			SELECT workflow_name, sub_task_id FROM workflow_step_reply WHERE received_at < ? LIMIT ?)`,
		cutoff, limit)
	if err != nil {
		return 0, fmt.Errorf("delete old workflow step replies: %w", err)
	}
	return rowsDeleted(res)
}
