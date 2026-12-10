// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const generalAccessBackfillVersion = 79

func insertAsPreviousRelease(t *testing.T, db *DB, shareID string) {
	t.Helper()
	_, err := db.ExecContext(context.Background(),
		`INSERT INTO shared_links (share_id, session_id, user_id, is_public, require_authentication, created_time, updated_time)
		 VALUES (?, ?, 'owner', 0, 1, 1, 1)`, shareID, idgen.New())
	if err != nil {
		t.Fatalf("insert %s as the previous release does: %v", shareID, err)
	}
}

func inviteAsPreviousRelease(t *testing.T, db *DB, shareID string) {
	t.Helper()
	inviteAsPreviousReleaseAt(t, db, shareID, "invitee@example.com", "resource_viewer", time.Now().UnixMilli())
}

func inviteAsPreviousReleaseAt(t *testing.T, db *DB, shareID, email, accessLevel string, addedAt int64) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(),
		`INSERT INTO shared_link_users (id, share_id, user_email, access_level, added_at, added_by_user_id)
		 VALUES (?, ?, ?, ?, ?, 'owner')`, idgen.New(), shareID, email, accessLevel, addedAt); err != nil {
		t.Fatalf("invite %s to %s as the previous release does: %v", email, shareID, err)
	}
}

func storedGeneralAccessOf(t *testing.T, db *DB, shareID string) *string {
	t.Helper()
	v, err := dbutil.QueryVal[*string](context.Background(), db, `SELECT general_access FROM shared_links WHERE share_id = ?`, shareID)
	if err != nil {
		t.Fatalf("read general_access of %s: %v", shareID, err)
	}
	return v
}

func TestGeneralAccessBackfill_PinsInviteOnlyLinksAndLeavesLinkOnlyLinksToThePreviousReleaseRule(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	if err := db.MigrateDownTo(ctx, generalAccessBackfillVersion-2); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", generalAccessBackfillVersion-2, err)
	}
	withInvitee, linkOnly, linkOnlyInvitedLater := idgen.New(), idgen.New(), idgen.New()
	for _, id := range []string{withInvitee, linkOnly, linkOnlyInvitedLater} {
		insertAsPreviousRelease(t, db, id)
	}
	inviteAsPreviousRelease(t, db, withInvitee)

	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	inviteAsPreviousRelease(t, db, linkOnlyInvitedLater)

	if got := storedGeneralAccessOf(t, db, withInvitee); got == nil || *got != GeneralAccessInvited {
		t.Errorf("stored general_access of a share with an invitee = %v, want %q", got, GeneralAccessInvited)
	}
	if got := storedGeneralAccessOf(t, db, linkOnly); got != nil {
		t.Errorf("stored general_access of a link-only share = %q, want NULL", *got)
	}
	repo := NewSharedLinkRepo(db)
	for id, want := range map[string]string{linkOnly: GeneralAccessOrganization, linkOnlyInvitedLater: GeneralAccessInvited} {
		got, err := repo.GetByID(ctx, id)
		if err != nil || got == nil || got.GeneralAccess != want {
			t.Errorf("GetByID(%s) = %+v, %v; want general access %q", id, got, err, want)
		}
	}
}

func TestGeneralAccess_AShareThePreviousReleaseWritesAfterTheUpgradeKeepsItsAccess(t *testing.T) {
	tests := []struct {
		name       string
		hasInvitee bool
		want       string
	}{
		{name: "a share with an invitee stays invite-only", hasInvitee: true, want: GeneralAccessInvited},
		{name: "a link-only share stays open to the organization", hasInvitee: false, want: GeneralAccessOrganization},
	}
	db := newTestDB(t)
	repo := NewSharedLinkRepo(db)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shareID := idgen.New()
			insertAsPreviousRelease(t, db, shareID)
			if tt.hasInvitee {
				inviteAsPreviousRelease(t, db, shareID)
			}

			got, err := repo.GetByID(context.Background(), shareID)
			if err != nil || got == nil {
				t.Fatalf("GetByID(%s) = %v, %v", shareID, got, err)
			}
			if got.GeneralAccess != tt.want {
				t.Errorf("GetByID(%s).GeneralAccess = %q, want %q", shareID, got.GeneralAccess, tt.want)
			}
		})
	}
}

func TestGeneralAccessColumn_MigrationRoundTrips(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	columnReadable := func() bool {
		_, err := dbutil.QueryVal[int64](ctx, db, `SELECT COUNT(general_access) FROM shared_links`)
		return err == nil
	}

	if err := db.MigrateDownTo(ctx, generalAccessBackfillVersion-2); err != nil {
		t.Fatalf("MigrateDownTo(%d): %v", generalAccessBackfillVersion-2, err)
	}
	if columnReadable() {
		t.Fatalf("general_access is still readable after the down migration")
	}
	if err := db.Migrate(ctx); err != nil {
		t.Fatalf("Migrate back up: %v", err)
	}
	if !columnReadable() {
		t.Fatalf("general_access is missing after the second up")
	}
}
