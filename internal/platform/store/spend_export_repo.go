// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

type SpendBucket string

const (
	SpendBucketUncachedInput SpendBucket = "input"
	SpendBucketOutput        SpendBucket = "output"
	SpendBucketCacheRead     SpendBucket = "cacheRead"
	SpendBucketCacheWrite    SpendBucket = "cacheWrite"
)

var spendExportBuckets = []struct {
	bucket SpendBucket
	tokens string
	cost   string
}{
	{SpendBucketUncachedInput, "uncached_input_tokens", "uncached_input_cost"},
	{SpendBucketOutput, "output_tokens", "output_cost"},
	{SpendBucketCacheRead, "cache_read_tokens", "cache_read_cost"},
	{SpendBucketCacheWrite, "cache_write_tokens", "cache_write_cost"},
}

type SpendExportRow struct {
	UserID          *string     `db:"user_id"`
	UserSub         *string     `db:"user_sub"`
	UserKnown       bool        `db:"user_known"`
	AgentID         *string     `db:"agent_id"`
	AgentName       *string     `db:"agent_name"`
	AgentLabel      *string     `db:"agent_label"`
	WorkflowID      *string     `db:"workflow_id"`
	WorkflowName    *string     `db:"workflow_name"`
	WorkflowLabel   *string     `db:"workflow_label"`
	RootKind        *string     `db:"root_kind"`
	RootID          *string     `db:"root_id"`
	RootName        *string     `db:"root_name"`
	RootLabel       *string     `db:"root_label"`
	EntrypointID    *string     `db:"entrypoint_id"`
	EntrypointName  *string     `db:"entrypoint_name"`
	EntrypointLabel *string     `db:"entrypoint_label"`
	ModelConfigID   *string     `db:"model_config_id"`
	ModelName       *string     `db:"model_name"`
	ModelLabel      *string     `db:"model_label"`
	ServedModel     string      `db:"served_model"`
	Host            string      `db:"host"`
	Bucket          SpendBucket `db:"bucket"`
	Rate            int64       `db:"rate"`
	Calls           int64       `db:"calls"`
	Tokens          int64       `db:"tokens"`
	Cost            int64       `db:"cost"`
}

type SpendExportExcluded struct {
	UnpricedCalls int64 `db:"unpriced_calls"`
	NoHostCalls   int64 `db:"no_host_calls"`
	NoHostCost    int64 `db:"no_host_cost"`
}

type SpendExportDay struct {
	Rows     []SpendExportRow
	Excluded SpendExportExcluded
}

type SpendExportRepo struct {
	db *DB
}

func NewSpendExportRepo(db *DB) *SpendExportRepo {
	return &SpendExportRepo{db: db}
}

func (r *SpendExportRepo) Day(ctx context.Context, day int64, timeout time.Duration) (SpendExportDay, error) {
	if day%SpendRollupDayMillis != 0 {
		return SpendExportDay{}, fmt.Errorf("SpendExportRepo.Day: %d is not a UTC midnight", day)
	}
	end := day + SpendRollupDayMillis
	var out SpendExportDay
	err := r.db.WithBoundedReadSnapshot(ctx, timeout, func(tx *dbutil.Tx) error {
		rows, err := dbutil.QueryRows[SpendExportRow](ctx, tx, spendExportRowsSQL, day, end)
		if err != nil {
			return fmt.Errorf("rows: %w", err)
		}
		excluded, err := dbutil.QueryRow[SpendExportExcluded](ctx, tx, spendExportExcludedSQL, day, end)
		if err != nil {
			return fmt.Errorf("excluded: %w", err)
		}
		out = SpendExportDay{Rows: nonNilExportRows(rows), Excluded: *excluded}
		return nil
	})
	if err != nil {
		return SpendExportDay{}, fmt.Errorf("SpendExportRepo.Day: %w", err)
	}
	for i := range out.Rows {
		if row := &out.Rows[i]; row.Cost != row.Rate*row.Tokens {
			return SpendExportDay{}, fmt.Errorf("SpendExportRepo.Day: %s %s calls at rate %d cost %d for %d tokens, not rate × tokens",
				row.ServedModel, row.Bucket, row.Rate, row.Cost, row.Tokens)
		}
	}
	return out, nil
}

func nonNilExportRows(rows []SpendExportRow) []SpendExportRow {
	if rows == nil {
		return []SpendExportRow{}
	}
	return rows
}

var spendExportGroupKeys = []string{
	"user_id", "user_sub", "agent_id", "agent_name", "workflow_id", "workflow_name",
	"root_kind", "root_id", "root_name", "entrypoint_id", "entrypoint_name",
	"model_config_id", "model_name",
}

var spendExportUUIDKeys = map[string]bool{
	"user_id": true, "agent_id": true, "workflow_id": true, "root_id": true,
	"entrypoint_id": true, "model_config_id": true,
}

const spendExportHost = "NULLIF(d.resolved_model_provider, '')"

const spendExportServedModel = "COALESCE(NULLIF(d.resolved_model_name, ''), l.model_name, '')"

const spendExportPriced = "l.total_cost IS NOT NULL AND " + spendExportHost + " IS NOT NULL"

func spendExportBucketCase(column func(tokens, cost string) string) string {
	var b strings.Builder
	b.WriteString("CASE b.k")
	for i, bk := range spendExportBuckets {
		fmt.Fprintf(&b, " WHEN %d THEN %s", i, column(bk.tokens, bk.cost))
	}
	b.WriteString(" END")
	return b.String()
}

func spendExportBucketTable() string {
	selects := make([]string, len(spendExportBuckets))
	for i, bk := range spendExportBuckets {
		selects[i] = fmt.Sprintf("SELECT %d AS k, '%s' AS bucket", i, bk.bucket)
	}
	return "(" + strings.Join(selects, " UNION ALL ") + ")"
}

var spendExportRowsSQL = func() string {
	tokens := spendExportBucketCase(func(tokens, _ string) string { return "l." + tokens })
	rate := spendExportBucketCase(func(tokens, cost string) string { return "l." + cost + " / l." + tokens })
	cost := spendExportBucketCase(func(_, cost string) string { return "l." + cost })

	selects := make([]string, 0, len(spendExportGroupKeys)+16)
	groups := make([]string, 0, len(spendExportGroupKeys)+6)
	for _, key := range spendExportGroupKeys {
		if spendExportUUIDKeys[key] {
			selects = append(selects, "CAST(l."+key+" AS TEXT) AS "+key)
		} else {
			selects = append(selects, "l."+key)
		}
		groups = append(groups, "l."+key)
	}
	selects = append(selects,
		"MAX(CAST(u.id AS TEXT)) IS NOT NULL AS user_known",
		"COALESCE(MAX(d.resolved_agent_name), l.agent_name) AS agent_label",
		"COALESCE(MAX(d.resolved_workflow_name), l.workflow_name) AS workflow_label",
		"COALESCE(MAX(d.resolved_root_name), l.root_name) AS root_label",
		"COALESCE(MAX(d.resolved_entrypoint_name), l.entrypoint_name) AS entrypoint_label",
		"COALESCE(MAX(CASE WHEN d.model_key NOT LIKE '"+uuidPattern+"' THEN d.model_key END), MAX(NULLIF(d.resolved_model_name, '')), l.model_name) AS model_label",
		spendExportServedModel+" AS served_model",
		spendExportHost+" AS host",
		"b.bucket",
		"CAST("+rate+" AS BIGINT) AS rate",
		"COUNT(*) AS calls",
		"CAST(SUM("+tokens+") AS BIGINT) AS tokens",
		"CAST(SUM("+cost+") AS BIGINT) AS cost",
	)
	groups = append(groups, spendExportServedModel, spendExportHost, "b.k", "b.bucket", rate)
	return `SELECT ` + strings.Join(selects, ",\n\t") + `
	FROM token_spend_ledger l
	LEFT JOIN token_spend_ledger_details d ON d.id = l.id
	LEFT JOIN users u ON u.id = l.user_id
	CROSS JOIN ` + spendExportBucketTable() + ` b
	WHERE l.completed_time >= ? AND l.completed_time < ? AND ` + spendExportPriced + ` AND ` + tokens + ` > 0
	GROUP BY ` + strings.Join(groups, ", ") + `
	ORDER BY ` + strings.Join(groups, ", ")
}()

var spendExportExcludedSQL = `SELECT
	CAST(COALESCE(SUM(CASE WHEN l.total_cost IS NULL THEN 1 ELSE 0 END), 0) AS BIGINT) AS unpriced_calls,
	CAST(COALESCE(SUM(CASE WHEN l.total_cost IS NOT NULL AND ` + spendExportHost + ` IS NULL THEN 1 ELSE 0 END), 0) AS BIGINT) AS no_host_calls,
	CAST(COALESCE(SUM(CASE WHEN ` + spendExportHost + ` IS NULL THEN l.total_cost ELSE 0 END), 0) AS BIGINT) AS no_host_cost
	FROM token_spend_ledger l
	LEFT JOIN token_spend_ledger_details d ON d.id = l.id
	WHERE l.completed_time >= ? AND l.completed_time < ?`

type SpendExportEstimate struct {
	Excluded       SpendExportExcluded
	ReconciledTime *int64
}

func (r *SpendExportRepo) Estimate(ctx context.Context, fromDay, toDay int64, timeout time.Duration) (SpendExportEstimate, error) {
	var out SpendExportEstimate
	err := r.db.WithBoundedReadSnapshot(ctx, timeout, func(tx *dbutil.Tx) error {
		excluded, err := dbutil.QueryRow[SpendExportExcluded](ctx, tx, spendExportEstimateSQL, fromDay, toDay)
		if err != nil {
			return fmt.Errorf("excluded: %w", err)
		}
		state, err := readRollupState(ctx, tx)
		if err != nil {
			return fmt.Errorf("rollup state: %w", err)
		}
		out.Excluded, out.ReconciledTime = *excluded, state.ReconciledTime
		return nil
	})
	if err != nil {
		return SpendExportEstimate{}, fmt.Errorf("SpendExportRepo.Estimate: %w", err)
	}
	return out, nil
}

const spendExportRollupNoHost = "NULLIF(m.resolved_model_provider, '') IS NULL"

var spendExportEstimateSQL = `SELECT
	CAST(COALESCE(SUM(m.unpriced_calls), 0) AS BIGINT) AS unpriced_calls,
	CAST(COALESCE(SUM(CASE WHEN ` + spendExportRollupNoHost + ` THEN m.calls - m.unpriced_calls ELSE 0 END), 0) AS BIGINT) AS no_host_calls,
	CAST(COALESCE(SUM(CASE WHEN ` + spendExportRollupNoHost + ` THEN m.total_cost ELSE 0 END), 0) AS BIGINT) AS no_host_cost
	FROM token_spend_daily_models m
	WHERE m.day >= ? AND m.day < ?`
