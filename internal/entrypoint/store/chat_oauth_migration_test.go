// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
)

const chatOAuthMigrationVersion = 73

var chatOAuthTables = []string{"chat_oauth_code", "chat_oauth_refresh"}

func chatOAuthTableReadable(db *DB, table string) bool {
	_, err := dbutil.QueryVal[int64](context.Background(), db, `SELECT COUNT(*) FROM `+table)
	return err == nil
}

func TestChatOAuthRecords_MigrationRoundTrips(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()

	for _, table := range chatOAuthTables {
		if !chatOAuthTableReadable(db, table) {
			t.Fatalf("%s is missing after the up migration", table)
		}
	}
	if err := db.MigrateDownTo(ctx, chatOAuthMigrationVersion-1); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", chatOAuthMigrationVersion-1, err)
	}
	for _, table := range chatOAuthTables {
		if chatOAuthTableReadable(db, table) {
			t.Errorf("%s is still readable after the down migration", table)
		}
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate back up: %v", err)
	}
	for _, table := range chatOAuthTables {
		if !chatOAuthTableReadable(db, table) {
			t.Errorf("%s is missing after the second up", table)
		}
	}
}
