// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	rollbackTestOwner       = "owner"
	rollbackTestLater       = "later@example.com"
	rollbackTestCurrent     = "current@example.com"
	rollbackTestEditorLevel = "resource_editor"
)

func effectiveGeneralAccessOf(t *testing.T, links *SharedLinkRepo, shareID string) string {
	t.Helper()
	link, err := links.GetByID(context.Background(), shareID)
	if err != nil || link == nil {
		t.Fatalf("GetByID(%s) = %v, %v", shareID, link, err)
	}
	return link.GeneralAccess
}

func createOrganizationLink(t *testing.T, links *SharedLinkRepo) *SharedLink {
	t.Helper()
	link := &SharedLink{ShareID: idgen.New(), SessionID: idgen.New(), UserID: rollbackTestOwner, GeneralAccess: GeneralAccessOrganization}
	if err := links.Create(context.Background(), link); err != nil {
		t.Fatalf("links.Create: %v", err)
	}
	return link
}

func addCurrentReleaseInvitee(t *testing.T, users *SharedLinkUserRepo, shareID, email string) {
	t.Helper()
	if _, err := users.Add(context.Background(), &SharedLinkUser{ShareID: shareID, UserEmail: email, AccessLevel: accessLevelViewer, AddedByUserID: rollbackTestOwner}); err != nil {
		t.Fatalf("users.Add(%s): %v", email, err)
	}
}

func inviteAfterTheLinkWasSet(t *testing.T, db *DB, link *SharedLink, email string) {
	t.Helper()
	inviteAsPreviousReleaseAt(t, db, link.ShareID, email, accessLevelViewer, link.CreatedTime+1)
}

func waitForMillisecondPast(t *testing.T, ms int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().UnixMilli() <= ms {
		if time.Now().After(deadline) {
			t.Fatalf("clock did not pass %d", ms)
		}
	}
}

func TestGeneralAccess_AnEditThatLeavesGeneralAccessAloneDoesNotStoreIt(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	links := NewSharedLinkRepo(db)
	shareID := idgen.New()
	insertAsPreviousRelease(t, db, shareID)
	link, err := links.GetByID(ctx, shareID)
	if err != nil || link == nil {
		t.Fatalf("GetByID(%s) = %v, %v", shareID, link, err)
	}
	title := "Renamed"
	link.Title = &title

	if err := links.Update(ctx, link, nil); err != nil {
		t.Fatalf("Update: %v", err)
	}

	if got := storedGeneralAccessOf(t, db, shareID); got != nil {
		t.Fatalf("stored general_access after an edit that left it alone = %q, want NULL", *got)
	}
	inviteAsPreviousRelease(t, db, shareID)
	if got := effectiveGeneralAccessOf(t, links, shareID); got != GeneralAccessInvited {
		t.Fatalf("general access after the previous release invites someone = %q, want %q", got, GeneralAccessInvited)
	}
}

const (
	currentReleaseAdds           = "adds someone"
	currentReleaseRemoves        = "removes the later invitee"
	currentReleaseChangesRole    = "changes the later invitee's role"
	currentReleaseRefreshes      = "refreshes the later invitee's snapshot"
	currentReleaseChoosesOrgOnce = "chooses the organization again"
)

func writeAsCurrentRelease(t *testing.T, links *SharedLinkRepo, users *SharedLinkUserRepo, link *SharedLink, write string) {
	t.Helper()
	ctx := context.Background()
	waitForMillisecondPast(t, link.CreatedTime+1)
	var err error
	switch write {
	case currentReleaseAdds:
		addCurrentReleaseInvitee(t, users, link.ShareID, rollbackTestCurrent)
	case currentReleaseRemoves:
		_, err = users.BatchRemove(ctx, link.ShareID, []string{rollbackTestLater})
	case currentReleaseChangesRole:
		_, err = users.UpdateAccessLevel(ctx, link.ShareID, rollbackTestLater, rollbackTestEditorLevel)
	case currentReleaseRefreshes:
		_, err = users.UpdateSnapshotTime(ctx, link.ShareID, rollbackTestLater, time.Now().UnixMilli())
	case currentReleaseChoosesOrgOnce:
		organization := GeneralAccessOrganization
		err = links.Update(ctx, link, &organization)
	}
	if err != nil {
		t.Fatalf("this release %s: %v", write, err)
	}
}

func TestGeneralAccess_AnInviteeThePreviousReleaseAddsMakesAnOrganizationLinkInviteOnly(t *testing.T) {
	tests := []struct {
		name          string
		previousAdds  bool
		currentWrite  string
		want          string
		wantSettledTo string
	}{
		{name: "an organization link with no later invitee stays open", want: GeneralAccessOrganization, wantSettledTo: GeneralAccessOrganization},
		{name: "this release inviting someone keeps it open", currentWrite: currentReleaseAdds, want: GeneralAccessOrganization, wantSettledTo: GeneralAccessOrganization},
		{name: "the previous release inviting someone makes it invite-only", previousAdds: true, want: GeneralAccessInvited, wantSettledTo: GeneralAccessOrganization},
		{name: "a later invite by this release keeps it invite-only", previousAdds: true, currentWrite: currentReleaseAdds, want: GeneralAccessInvited, wantSettledTo: GeneralAccessInvited},
		{name: "removing the previous release's invitee keeps it invite-only", previousAdds: true, currentWrite: currentReleaseRemoves, want: GeneralAccessInvited, wantSettledTo: GeneralAccessInvited},
		{name: "changing the previous release's invitee's role keeps it invite-only", previousAdds: true, currentWrite: currentReleaseChangesRole, want: GeneralAccessInvited, wantSettledTo: GeneralAccessInvited},
		{name: "refreshing the previous release's invitee's snapshot keeps it invite-only", previousAdds: true, currentWrite: currentReleaseRefreshes, want: GeneralAccessInvited, wantSettledTo: GeneralAccessInvited},
		{name: "the owner choosing the organization again opens it", previousAdds: true, currentWrite: currentReleaseChoosesOrgOnce, want: GeneralAccessOrganization, wantSettledTo: GeneralAccessOrganization},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			links, users := NewSharedLinkRepo(db), NewSharedLinkUserRepo(db)
			link := createOrganizationLink(t, links)
			if tc.previousAdds {
				inviteAfterTheLinkWasSet(t, db, link, rollbackTestLater)
			}
			if tc.currentWrite != "" {
				writeAsCurrentRelease(t, links, users, link, tc.currentWrite)
			}

			if got := effectiveGeneralAccessOf(t, links, link.ShareID); got != tc.want {
				t.Errorf("general access = %q, want %q", got, tc.want)
			}
			if got := storedGeneralAccessOf(t, db, link.ShareID); got == nil || *got != tc.wantSettledTo {
				t.Errorf("stored general_access = %v, want %q", got, tc.wantSettledTo)
			}
		})
	}
}

func TestGeneralAccess_ThisReleaseChangingAnInviteeKeepsAnOrganizationLinkOpen(t *testing.T) {
	for _, write := range []string{currentReleaseRemoves, currentReleaseChangesRole, currentReleaseRefreshes} {
		t.Run(write, func(t *testing.T) {
			db := newTestDB(t)
			links, users := NewSharedLinkRepo(db), NewSharedLinkUserRepo(db)
			link := createOrganizationLink(t, links)
			if _, err := users.Add(context.Background(), &SharedLinkUser{ShareID: link.ShareID, UserEmail: rollbackTestLater, AccessLevel: accessLevelViewer, AddedByUserID: rollbackTestOwner}); err != nil {
				t.Fatalf("users.Add(%s): %v", rollbackTestLater, err)
			}

			writeAsCurrentRelease(t, links, users, link, write)

			if got := effectiveGeneralAccessOf(t, links, link.ShareID); got != GeneralAccessOrganization {
				t.Errorf("general access after this release %s = %q, want %q", write, got, GeneralAccessOrganization)
			}
		})
	}
}

const (
	previousReleaseUpdatesSnapshot    = "updates the invitee's snapshot"
	previousReleaseRefreshesOwn       = "lets the invitee refresh their own snapshot"
	previousReleaseChangesAccessLevel = "changes the invitee's role"
)

func writeAsPreviousRelease(t *testing.T, db *DB, shareID, email, write string) {
	t.Helper()
	later := time.Now().UnixMilli() + 60_000
	var err error
	switch write {
	case previousReleaseUpdatesSnapshot:
		_, err = db.ExecContext(context.Background(), `UPDATE shared_link_users SET added_at = ?, viewed_at = NULL WHERE share_id = ? AND user_email = ?`, later, shareID, email)
	case previousReleaseRefreshesOwn:
		_, err = db.ExecContext(context.Background(), `UPDATE shared_link_users SET added_at = ?, viewed_at = ? WHERE share_id = ? AND user_email = ?`, later, later, shareID, email)
	case previousReleaseChangesAccessLevel:
		_, err = db.ExecContext(context.Background(),
			`UPDATE shared_link_users
			    SET access_level = ?, added_at = ?, original_access_level = ?, original_added_at = ?, viewed_at = NULL
			  WHERE share_id = ? AND user_email = ?`,
			rollbackTestEditorLevel, later, accessLevelViewer, 1, shareID, email)
	}
	if err != nil {
		t.Fatalf("previous release %s for %s: %v", write, email, err)
	}
}

func TestGeneralAccess_ThePreviousReleaseChangingAnExistingInviteeKeepsAnOrganizationLinkOpen(t *testing.T) {
	for _, write := range []string{previousReleaseUpdatesSnapshot, previousReleaseRefreshesOwn, previousReleaseChangesAccessLevel} {
		t.Run(write, func(t *testing.T) {
			db := newTestDB(t)
			links, users := NewSharedLinkRepo(db), NewSharedLinkUserRepo(db)
			link := createOrganizationLink(t, links)
			addCurrentReleaseInvitee(t, users, link.ShareID, rollbackTestLater)

			writeAsPreviousRelease(t, db, link.ShareID, rollbackTestLater, write)

			if got := effectiveGeneralAccessOf(t, links, link.ShareID); got != GeneralAccessOrganization {
				t.Errorf("general access after the previous release %s = %q, want %q", write, got, GeneralAccessOrganization)
			}
			addCurrentReleaseInvitee(t, users, link.ShareID, rollbackTestCurrent)
			if got := storedGeneralAccessOf(t, db, link.ShareID); got == nil || *got != GeneralAccessOrganization {
				t.Errorf("stored general_access after a later write = %v, want %q", got, GeneralAccessOrganization)
			}
		})
	}
}

func TestGeneralAccess_AfterTheOwnerReopensALinkThePreviousReleaseRefreshingItsOwnInviteeKeepsItOpen(t *testing.T) {
	db := newTestDB(t)
	links, users := NewSharedLinkRepo(db), NewSharedLinkUserRepo(db)
	link := createOrganizationLink(t, links)
	inviteAfterTheLinkWasSet(t, db, link, rollbackTestLater)
	writeAsCurrentRelease(t, links, users, link, currentReleaseChoosesOrgOnce)

	writeAsPreviousRelease(t, db, link.ShareID, rollbackTestLater, previousReleaseRefreshesOwn)

	if got := effectiveGeneralAccessOf(t, links, link.ShareID); got != GeneralAccessOrganization {
		t.Errorf("general access = %q, want %q", got, GeneralAccessOrganization)
	}
}

func TestGeneralAccess_AnEditThatLeavesGeneralAccessAloneKeepsThePreviousReleasesInviteOnly(t *testing.T) {
	db := newTestDB(t)
	links := NewSharedLinkRepo(db)
	link := createOrganizationLink(t, links)
	inviteAfterTheLinkWasSet(t, db, link, rollbackTestLater)
	waitForMillisecondPast(t, link.CreatedTime+1)

	renamed := "Renamed"
	link.Title = &renamed
	if err := links.Update(context.Background(), link, nil); err != nil {
		t.Fatalf("links.Update: %v", err)
	}

	if got := storedGeneralAccessOf(t, db, link.ShareID); got == nil || *got != GeneralAccessInvited {
		t.Errorf("stored general_access = %v, want %q", got, GeneralAccessInvited)
	}
	if got := effectiveGeneralAccessOf(t, links, link.ShareID); got != GeneralAccessInvited {
		t.Errorf("general access = %q, want %q", got, GeneralAccessInvited)
	}
}

func runRecordedAtBackfill(t *testing.T, db *DB) {
	t.Helper()
	migrations := sqliteMigrationFS
	dir := "migrations/sqlite"
	if db.Dialect() == "postgres" {
		migrations, dir = postgresMigrationFS, "migrations/postgres"
	}
	raw, err := migrations.ReadFile(dir + "/00082_shared_link_users_recorded_at.sql")
	if err != nil {
		t.Fatalf("read migration 00082: %v", err)
	}
	up := strings.SplitN(strings.SplitN(string(raw), "-- +goose Down", 2)[0], "\n", 3)[2]
	for _, stmt := range strings.Split(up, ";") {
		if strings.TrimSpace(stmt) == "" {
			continue
		}
		if _, err := db.ExecContext(context.Background(), stmt); err != nil {
			t.Fatalf("migration 00082 statement %q: %v", stmt, err)
		}
	}
}

func TestGeneralAccess_TheUpgradeKeepsWhatThePreviousReleaseShowedForEachLink(t *testing.T) {
	cases := []struct {
		name    string
		addedAt func(link *SharedLink) int64
		want    string
	}{
		{"an invitee added after the owner opened the link to the organization", func(link *SharedLink) int64 { return link.CreatedTime + 1 }, GeneralAccessInvited},
		{"an invitee added before the owner opened the link to the organization", func(*SharedLink) int64 { return 1 }, GeneralAccessOrganization},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			links := NewSharedLinkRepo(db)
			link := createOrganizationLink(t, links)
			inviteAsPreviousReleaseAt(t, db, link.ShareID, rollbackTestLater, accessLevelViewer, tc.addedAt(link))
			if _, err := db.ExecContext(context.Background(), `UPDATE shared_link_users SET recorded_at = NULL WHERE share_id = ?`, link.ShareID); err != nil {
				t.Fatalf("clear recorded_at: %v", err)
			}

			runRecordedAtBackfill(t, db)
			writeAsPreviousRelease(t, db, link.ShareID, rollbackTestLater, previousReleaseUpdatesSnapshot)

			got, err := links.GetByID(context.Background(), link.ShareID)
			if err != nil || got == nil {
				t.Fatalf("GetByID(%s) = %v, %v", link.ShareID, got, err)
			}
			if got.GeneralAccess != tc.want {
				t.Errorf("GetByID(%s).GeneralAccess after the upgrade = %q, want %q", link.ShareID, got.GeneralAccess, tc.want)
			}
		})
	}
}
