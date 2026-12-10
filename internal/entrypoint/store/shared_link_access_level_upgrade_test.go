// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const lastReleasedSchemaVersion = 77

func TestUpgradeKeepsEveryInviteeAccessLevelAndSnapshot(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if err := db.MigrateDownTo(ctx, lastReleasedSchemaVersion); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", lastReleasedSchemaVersion, err)
	}
	links := NewSharedLinkRepo(db)
	users := NewSharedLinkUserRepo(db)
	link := &SharedLink{ShareID: idgen.New(), SessionID: idgen.New(), UserID: "owner"}
	if _, err := db.ExecContext(ctx,
		`INSERT INTO shared_links (share_id, session_id, user_id, is_public, require_authentication, created_time, updated_time)
		 VALUES (?, ?, ?, 1, 1, 1000, 1000)`, link.ShareID, link.SessionID, link.UserID); err != nil {
		t.Fatalf("insert pre-upgrade shared link: %v", err)
	}
	invitees := map[string]string{"viewer@example.com": "resource_viewer", "editor@example.com": "resource_editor"}
	for email, level := range invitees {
		inviteAsPreviousReleaseAt(t, db, link.ShareID, email, level, 1000)
	}

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	for email, level := range invitees {
		got, err := users.GetByShareAndEmail(ctx, link.ShareID, email)
		if err != nil || got == nil || got.AccessLevel != level || got.AddedAt != 1000 {
			t.Errorf("GetByShareAndEmail(%s) after upgrade = %+v, %v; want access level %s added at 1000", email, got, err, level)
		}
	}
	upgraded, err := links.GetByID(ctx, link.ShareID)
	if err != nil || upgraded == nil || upgraded.GeneralAccessOrDefault() != GeneralAccessInvited {
		t.Errorf("links.GetByID(%s) after upgrade = %+v, %v; want general access %s", link.ShareID, upgraded, err, GeneralAccessInvited)
	}
}
