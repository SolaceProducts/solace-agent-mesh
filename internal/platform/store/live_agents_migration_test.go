// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

var liveAgentTables = []string{
	"live_agents", "live_agent_owners", "live_agent_schedules", "live_agent_ask_first_rules", "live_agent_subscriptions",
	"live_agent_guardrail_policies", "live_agent_guardrail_pauses", "live_agent_setups", "live_agent_follow_ups",
	"live_agent_run_feedback", "live_agent_success_checks", "live_agent_run_judgments", "live_agent_peer_agents",
	"live_agent_schedule_proposals", "live_agent_peer_workflows",
}

func seedLiveAgentPrincipal(t *testing.T, db *DB, liveAgentID string) (userID, roleID string) {
	t.Helper()
	userID, roleID = idgen.New(), idgen.New()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (id, issuer, sub, provisioned_via, created_by, updated_by, created_time, updated_time) VALUES (?, 'sam:system', ?, 'system', 't', 't', 1, 1)`, []any{userID, "system:live-agent-" + liveAgentID}},
		{`INSERT INTO rbac_roles (id, name, created_by, updated_by, created_time, updated_time) VALUES (?, ?, 't', 't', 1, 1)`, []any{roleID, "system:live-agent-" + liveAgentID}},
	} {
		if _, err := db.ExecContext(t.Context(), stmt.sql, stmt.args...); err != nil {
			t.Fatalf("seed %q: %v", stmt.sql, err)
		}
	}
	return userID, roleID
}

func tryInsertLiveAgentOn(t *testing.T, db *DB, agentID, handle, status string, pausedReason any) error {
	t.Helper()
	liveAgentID := idgen.New()
	userID, roleID := seedLiveAgentPrincipal(t, db, liveAgentID)
	_, err := db.ExecContext(t.Context(), `INSERT INTO live_agents (id, name, handle, goal, agent_id, status, paused_reason, principal_user_id, principal_role_id, created_by, updated_by, created_time, updated_time)
		VALUES (?, ?, ?, 'Watch.', ?, ?, ?, ?, ?, 't', 't', 1, 1)`, liveAgentID, handle, handle, agentID, status, pausedReason, userID, roleID)
	return err
}

func createLiveAgentTestAgent(t *testing.T, db *DB, name string) string {
	t.Helper()
	agent := &Agent{Name: name, CreatedBy: "t", UpdatedBy: "t"}
	if err := NewAgentRepo(db).Create(t.Context(), agent, nil, nil, nil, nil, nil); err != nil {
		t.Fatalf("create the agent: %v", err)
	}
	return agent.ID
}

func readableLiveAgentTables(t *testing.T, db *DB) []string {
	t.Helper()
	var readable []string
	for _, table := range liveAgentTables {
		if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(new(int)); err == nil {
			readable = append(readable, table)
		}
	}
	return readable
}

func TestLiveAgentsMigration_CreatesEveryTableAndDropsThemAll(t *testing.T) {
	t.Parallel()
	forEachPlatformDialectAt(t, "live_agents", func(t *testing.T, db *DB, version int64) {
		ctx := t.Context()
		if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), version); err != nil {
			t.Fatalf("migrate up to %d: %v", version, err)
		}
		if got := readableLiveAgentTables(t, db); len(got) != len(liveAgentTables) {
			t.Fatalf("after up, readable tables = %v, want all of %v", got, liveAgentTables)
		}

		if err := dbutil.MigrateDownTo(ctx, db.migrateConfig(), version-1); err != nil {
			t.Fatalf("migrate down to %d: %v", version-1, err)
		}
		if got := readableLiveAgentTables(t, db); len(got) != 0 {
			t.Fatalf("after down, readable tables = %v, want none", got)
		}

		if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), version); err != nil {
			t.Fatalf("re-apply after rollback: %v", err)
		}
		if got := readableLiveAgentTables(t, db); len(got) != len(liveAgentTables) {
			t.Errorf("after re-apply, readable tables = %v, want all of %v", got, liveAgentTables)
		}
	})
}

func TestLiveAgentsMigration_ColumnsTakeTheirDefaultsWhenOmitted(t *testing.T) {
	t.Parallel()
	forEachPlatformDialectAt(t, "live_agents", func(t *testing.T, db *DB, version int64) {
		ctx := t.Context()
		if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), version); err != nil {
			t.Fatalf("migrate up to %d: %v", version, err)
		}
		agentID := createLiveAgentTestAgent(t, db, "alice-watcher")
		liveAgentID := idgen.New()
		userID, roleID := seedLiveAgentPrincipal(t, db, liveAgentID)
		if _, err := db.ExecContext(ctx, `INSERT INTO live_agents (id, name, handle, goal, agent_id, status, principal_user_id, principal_role_id, created_by, updated_by, created_time, updated_time)
			VALUES (?, 'alice', 'alice', 'Watch.', ?, 'draft', ?, ?, 't', 't', 1, 1)`, liveAgentID, agentID, userID, roleID); err != nil {
			t.Fatalf("insert without the defaulted columns: %v", err)
		}

		var askFirst, ownAgent bool
		var pausedReason, budgetID, icon, color *string
		if err := db.QueryRowContext(ctx, `SELECT ask_before_saving_notes, own_agent, paused_reason, budget_id, icon, color FROM live_agents WHERE id = ?`, liveAgentID).
			Scan(&askFirst, &ownAgent, &pausedReason, &budgetID, &icon, &color); err != nil {
			t.Fatalf("read the defaults: %v", err)
		}
		if !askFirst || ownAgent {
			t.Errorf("defaults ask_before_saving_notes = %v, own_agent = %v; want true and false", askFirst, ownAgent)
		}
		if pausedReason != nil || budgetID != nil || icon != nil || color != nil {
			t.Errorf("nullable columns paused_reason, budget_id, icon, color = %v, %v, %v, %v; want all NULL", pausedReason, budgetID, icon, color)
		}
	})
}

func TestLiveAgentsMigration_ConstraintsRejectAnInvalidLiveAgent(t *testing.T) {
	t.Parallel()
	forEachPlatformDialectAt(t, "live_agents", func(t *testing.T, db *DB, version int64) {
		ctx := t.Context()
		if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), version); err != nil {
			t.Fatalf("migrate up to %d: %v", version, err)
		}
		agentID := createLiveAgentTestAgent(t, db, "alice-watcher")

		for _, tc := range []struct {
			name         string
			status       string
			pausedReason any
			constraint   string
		}{
			{name: "an unknown status", status: "bogus", constraint: "ck_live_agents_status"},
			{name: "paused without a reason", status: "paused", constraint: "ck_live_agents_paused_reason"},
			{name: "paused with an unknown reason", status: "paused", pausedReason: "bored", constraint: "ck_live_agents_paused_reason"},
			{name: "active with a reason", status: "active", pausedReason: "owner", constraint: "ck_live_agents_paused_reason"},
		} {
			err := tryInsertLiveAgentOn(t, db, agentID, "rejected-"+idgen.New(), tc.status, tc.pausedReason)
			if err == nil {
				t.Errorf("%s: insert accepted, want it rejected by %s", tc.name, tc.constraint)
				continue
			}
			if !strings.Contains(err.Error(), tc.constraint) {
				t.Errorf("%s: err = %v, want it to name %s", tc.name, err, tc.constraint)
			}
		}

		for _, reason := range []string{"owner", "needs_reconnect", "budget", "guardrail", "no_owner", "owner_access"} {
			if err := tryInsertLiveAgentOn(t, db, createLiveAgentTestAgent(t, db, "alice-"+reason), "paused-"+reason, "paused", reason); err != nil {
				t.Errorf("paused for %q: %v", reason, err)
			}
		}
	})
}

func TestLiveAgentsMigration_HandleIsUniqueIgnoringCase(t *testing.T) {
	t.Parallel()
	forEachPlatformDialectAt(t, "live_agents", func(t *testing.T, db *DB, version int64) {
		ctx := t.Context()
		if err := dbutil.MigrateUpTo(ctx, db.migrateConfig(), version); err != nil {
			t.Fatalf("migrate up to %d: %v", version, err)
		}
		first := createLiveAgentTestAgent(t, db, "alice-first")
		second := createLiveAgentTestAgent(t, db, "alice-second")

		if err := tryInsertLiveAgentOn(t, db, first, "Watcher", "draft", nil); err != nil {
			t.Fatalf("first live agent: %v", err)
		}
		err := tryInsertLiveAgentOn(t, db, second, "watcher", "draft", nil)
		if err == nil {
			t.Fatal("a handle differing only in case was accepted, want it rejected")
		}
		if !strings.Contains(err.Error(), "ux_live_agents_handle") {
			t.Errorf("err = %v, want it to name ux_live_agents_handle", err)
		}
		if err := tryInsertLiveAgentOn(t, db, second, "bob-watcher", "draft", nil); err != nil {
			t.Errorf("a different handle was rejected: %v", err)
		}
	})
}
