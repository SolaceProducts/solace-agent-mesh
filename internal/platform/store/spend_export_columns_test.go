// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

var spendExportReads = map[string][]string{
	"token_spend_ledger": {"id", "completed_time", "total_cost"},
	"token_spend_ledger_details": {
		"id", "model_key", "resolved_model_name", "resolved_model_provider",
		"resolved_agent_name", "resolved_workflow_name", "resolved_root_name", "resolved_entrypoint_name",
	},
}

var spendExportSkips = map[string]map[string]string{
	"token_spend_ledger": {
		"root_node_id":         "a workflow node splits a root's spend; FOCUS rows split by the resource, not inside it",
		"channel":              "how a call arrived, not who or what it is charged to",
		"trigger_kind":         "how a call arrived, not who or what it is charged to",
		"trigger_id":           "how a call arrived, not who or what it is charged to",
		"surface":              "which runtime path made the call; every surface's spend is in the dashboard total, so in the file",
		"task_id":              "per-task; the file's grain is a day",
		"trace_id":             "per-task; the file's grain is a day",
		"avoided_input_tokens": "Smart Context savings estimate spend avoided, not spend made",
		"avoided_input_cost":   "Smart Context savings estimate spend avoided, not spend made",
	},
	"token_spend_ledger_details": {
		"sent_model_name":       "the provider-qualified name sent; the served model comes from resolved_model_name",
		"tool_name":             "per-call detail below the file's grain",
		"workflow_node_id":      "per-call detail below the file's grain",
		"parent_task_id":        "per-call detail below the file's grain",
		"session_id":            "per-call detail below the file's grain",
		"attempt_count":         "retries are already in the tokens and cost the call was filed with",
		"cache_writes_reported": "a data-quality flag on cache_write_tokens, not a charge",
		"input_image_tokens":    "already inside the input tokens and priced there at the text rates",
		"input_audio_tokens":    "already inside the input tokens and priced there at the text rates",
		"output_image_tokens":   "already inside the output tokens and priced there at the text rates",
		"output_audio_tokens":   "already inside the output tokens and priced there at the text rates",
	},
}

func spendExportReadColumns(table string) []string {
	cols := slices.Clone(spendExportReads[table])
	if table == "token_spend_ledger" {
		cols = append(cols, spendExportGroupKeys...)
		for _, b := range spendExportBuckets {
			cols = append(cols, b.tokens, b.cost)
		}
	}
	return cols
}

func tableColumns(t *testing.T, db *DB, table string) []string {
	t.Helper()
	query := `SELECT name FROM pragma_table_xinfo(?)`
	if db.Dialect() == "postgres" {
		query = `SELECT column_name FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = ?`
	}
	cols, err := dbutil.QueryVals[string](t.Context(), db, query, table)
	if err != nil {
		t.Fatalf("columns of %s: %v", table, err)
	}
	if len(cols) == 0 {
		t.Fatalf("table %s has no columns", table)
	}
	return cols
}

func TestSpendExportAccountsForEveryLedgerColumn(t *testing.T) {
	db := TestDB(t)
	for table := range spendExportReads {
		actual := tableColumns(t, db, table)
		reads := spendExportReadColumns(table)
		for _, col := range reads {
			if !slices.Contains(actual, col) {
				t.Errorf("%s.%s is read by the export but is not in the table: renamed or dropped?", table, col)
			}
			if _, skipped := spendExportSkips[table][col]; skipped {
				t.Errorf("%s.%s is both read and skipped by the export", table, col)
			}
		}
		for _, col := range actual {
			if slices.Contains(reads, col) {
				continue
			}
			if _, skipped := spendExportSkips[table][col]; skipped {
				continue
			}
			if strings.Contains(col, "cost") || strings.Contains(col, "tokens") {
				t.Errorf("%s.%s is a new cost or token column the export neither reads nor skips: the file would no longer add up to the dashboard", table, col)
				continue
			}
			t.Errorf("%s.%s is a new column: read it in the export or add it to spendExportSkips with the reason", table, col)
		}
	}
}
