// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/dbutil"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	markerTestOwner    = "owner"
	markerTestInvitee  = "invitee@example.com"
	markerTestOutsider = "outsider@example.com"
)

func previousReleaseAllows(t *testing.T, db *DB, link *SharedLink, email string) bool {
	t.Helper()
	invitees, err := dbutil.QueryVals[string](context.Background(), db,
		`SELECT user_email FROM shared_link_users WHERE share_id = ?`, link.ShareID)
	if err != nil {
		t.Fatalf("read invitee rows of %s as the previous release does: %v", link.ShareID, err)
	}
	if len(invitees) > 0 {
		for _, invitee := range invitees {
			if strings.EqualFold(invitee, email) {
				return true
			}
		}
		return false
	}
	return link.AllowedDomains == nil || *link.AllowedDomains == ""
}

func markerRows(t *testing.T, db *DB, shareID string) int {
	t.Helper()
	n, err := dbutil.QueryVal[int](context.Background(), db,
		`SELECT COUNT(*) FROM shared_link_users WHERE share_id = ? AND user_email = ?`, shareID, inviteOnlyMarkerEmail)
	if err != nil {
		t.Fatalf("count the invite-only placeholder of %s: %v", shareID, err)
	}
	return n
}

func createMarkerTestLink(t *testing.T, links *SharedLinkRepo, generalAccess string) *SharedLink {
	t.Helper()
	link := &SharedLink{ShareID: idgen.New(), SessionID: idgen.New(), UserID: markerTestOwner, GeneralAccess: generalAccess}
	if err := links.Create(context.Background(), link); err != nil {
		t.Fatalf("links.Create(%q): %v", generalAccess, err)
	}
	return link
}

func addMarkerTestInvitee(t *testing.T, users *SharedLinkUserRepo, shareID string) {
	t.Helper()
	if _, err := users.Add(context.Background(), &SharedLinkUser{ShareID: shareID, UserEmail: markerTestInvitee, AccessLevel: accessLevelViewer, AddedByUserID: markerTestOwner}); err != nil {
		t.Fatalf("users.Add(%s, %s): %v", shareID, markerTestInvitee, err)
	}
}

func setMarkerTestAccess(t *testing.T, links *SharedLinkRepo, link *SharedLink, generalAccess string) {
	t.Helper()
	link.GeneralAccess = generalAccess
	if err := links.Update(context.Background(), link, &generalAccess); err != nil {
		t.Fatalf("links.Update(%s, %s): %v", link.ShareID, generalAccess, err)
	}
}

type markerTestStep string

const (
	stepNone              markerTestStep = ""
	stepSetAccess         markerTestStep = "set general access"
	stepPinThenRemoveLast markerTestStep = "pin, then remove the last invitee"
	stepPin               markerTestStep = "pin"
	stepSetIfUnset        markerTestStep = "set general access if unset"
)

func applyMarkerTestStep(t *testing.T, links *SharedLinkRepo, users *SharedLinkUserRepo, link *SharedLink, step markerTestStep, access string) {
	t.Helper()
	ctx := context.Background()
	switch step {
	case stepNone:
	case stepSetAccess:
		setMarkerTestAccess(t, links, link, access)
	case stepPinThenRemoveLast:
		if err := links.PinGeneralAccess(ctx, link.ShareID); err != nil {
			t.Fatalf("PinGeneralAccess(%s): %v", link.ShareID, err)
		}
		if _, err := users.BatchRemove(ctx, link.ShareID, []string{markerTestInvitee}); err != nil {
			t.Fatalf("BatchRemove(%s): %v", link.ShareID, err)
		}
	case stepPin:
		if err := links.PinGeneralAccess(ctx, link.ShareID); err != nil {
			t.Fatalf("PinGeneralAccess(%s): %v", link.ShareID, err)
		}
	case stepSetIfUnset:
		if err := links.SetGeneralAccessIfUnset(ctx, link.ShareID, access); err != nil {
			t.Fatalf("SetGeneralAccessIfUnset(%s): %v", link.ShareID, err)
		}
	default:
		t.Fatalf("unknown step %q", step)
	}
}

func TestInviteOnlyMarker_ThePreviousReleaseRefusesWhoeverThisReleaseRefuses(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	links := NewSharedLinkRepo(db)
	users := NewSharedLinkUserRepo(db)

	cases := []struct {
		name       string
		created    string
		invite     bool
		step       markerTestStep
		stepAccess string
		wantAccess string
		wantMarker int
	}{
		{"a private link with nobody invited", GeneralAccessInvited, false, stepNone, "", GeneralAccessInvited, 1},
		{"a link open to the organization", GeneralAccessOrganization, false, stepNone, "", GeneralAccessOrganization, 0},
		{"a private link opened to the organization", GeneralAccessInvited, false, stepSetAccess, GeneralAccessOrganization, GeneralAccessOrganization, 0},
		{"an organization link narrowed to people invited", GeneralAccessOrganization, false, stepSetAccess, GeneralAccessInvited, GeneralAccessInvited, 1},
		{"a link from before the upgrade whose last invitee is removed", "", true, stepPinThenRemoveLast, "", GeneralAccessInvited, 1},
		{"a link from before the upgrade with nobody invited, pinned", "", false, stepPin, "", GeneralAccessOrganization, 0},
		{"a link from before the upgrade made private when people are added", "", false, stepSetIfUnset, GeneralAccessInvited, GeneralAccessInvited, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			built := createMarkerTestLink(t, links, tc.created)
			if tc.invite {
				addMarkerTestInvitee(t, users, built.ShareID)
			}
			applyMarkerTestStep(t, links, users, built, tc.step, tc.stepAccess)

			link, err := links.GetByID(ctx, built.ShareID)
			if err != nil || link == nil {
				t.Fatalf("links.GetByID(%s) = %v, %v", built.ShareID, link, err)
			}
			if link.GeneralAccess != tc.wantAccess {
				t.Fatalf("general access of %s = %q, want %q", link.ShareID, link.GeneralAccess, tc.wantAccess)
			}
			if got := markerRows(t, db, link.ShareID); got != tc.wantMarker {
				t.Fatalf("invite-only placeholders on %s = %d, want %d", link.ShareID, got, tc.wantMarker)
			}
			thisReleaseAllows := link.GeneralAccess == GeneralAccessOrganization
			if got := previousReleaseAllows(t, db, link, markerTestOutsider); got != thisReleaseAllows {
				t.Fatalf("previous release lets %s open %s = %v, this release = %v", markerTestOutsider, link.ShareID, got, thisReleaseAllows)
			}
		})
	}
}

func TestInviteOnlyMarker_PeopleInvitedToAPrivateLinkKeepAccessInThePreviousRelease(t *testing.T) {
	db := newTestDB(t)
	links := NewSharedLinkRepo(db)
	link := createMarkerTestLink(t, links, GeneralAccessInvited)
	addMarkerTestInvitee(t, NewSharedLinkUserRepo(db), link.ShareID)

	if !previousReleaseAllows(t, db, link, markerTestInvitee) {
		t.Fatalf("previous release refuses invitee %s on private link %s", markerTestInvitee, link.ShareID)
	}
}

func TestInviteOnlyMarker_NoInviteeReadReturnsIt(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	links := NewSharedLinkRepo(db)
	users := NewSharedLinkUserRepo(db)
	withInvitee := createMarkerTestLink(t, links, GeneralAccessInvited)
	addMarkerTestInvitee(t, users, withInvitee.ShareID)
	alone := createMarkerTestLink(t, links, GeneralAccessInvited)

	listed, err := users.ListByShareID(ctx, withInvitee.ShareID)
	if err != nil || len(listed) != 1 || listed[0].UserEmail != markerTestInvitee {
		t.Fatalf("ListByShareID(%s) = %+v, %v; want only %s", withInvitee.ShareID, listed, err, markerTestInvitee)
	}
	if listed, err := users.ListByShareID(ctx, alone.ShareID); err != nil || len(listed) != 0 {
		t.Fatalf("ListByShareID(%s) with nobody invited = %+v, %v; want none", alone.ShareID, listed, err)
	}
	if any, err := users.HasAny(ctx, alone.ShareID); err != nil || any {
		t.Fatalf("HasAny(%s) with nobody invited = %v, %v; want false", alone.ShareID, any, err)
	}
	if has, err := users.HasAccess(ctx, alone.ShareID, inviteOnlyMarkerEmail); err != nil || has {
		t.Fatalf("HasAccess(%s, placeholder) = %v, %v; want false", alone.ShareID, has, err)
	}
	if got, err := users.GetByShareAndEmail(ctx, alone.ShareID, inviteOnlyMarkerEmail); err != nil || got != nil {
		t.Fatalf("GetByShareAndEmail(%s, placeholder) = %+v, %v; want nil", alone.ShareID, got, err)
	}
	if ok, err := users.MarkViewed(ctx, alone.ShareID, inviteOnlyMarkerEmail, 1); err != nil || ok {
		t.Fatalf("MarkViewed(%s, placeholder) = %v, %v; want false", alone.ShareID, ok, err)
	}
	if ok, err := users.UpdateSnapshotTime(ctx, alone.ShareID, inviteOnlyMarkerEmail, 1); err != nil || ok {
		t.Fatalf("UpdateSnapshotTime(%s, placeholder) = %v, %v; want false", alone.ShareID, ok, err)
	}
	if rows, err := links.ListSharedWithUser(ctx, inviteOnlyMarkerEmail, 10, 0); err != nil || len(rows) != 0 {
		t.Fatalf("ListSharedWithUser(placeholder) = %+v, %v; want none", rows, err)
	}
	if n, err := links.CountSharedWithUser(ctx, inviteOnlyMarkerEmail); err != nil || n != 0 {
		t.Fatalf("CountSharedWithUser(placeholder) = %d, %v; want 0", n, err)
	}
}

func TestInviteOnlyMarker_CannotBeAddedOrRemovedAsAPerson(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	users := NewSharedLinkUserRepo(db)
	link := createMarkerTestLink(t, NewSharedLinkRepo(db), GeneralAccessInvited)

	if n, err := users.BatchRemove(ctx, link.ShareID, []string{inviteOnlyMarkerEmail}); err != nil || n != 0 {
		t.Fatalf("BatchRemove(%s, placeholder) = %d, %v; want 0", link.ShareID, n, err)
	}
	if got := markerRows(t, db, link.ShareID); got != 1 {
		t.Fatalf("invite-only placeholders on %s after removing it as a person = %d, want 1", link.ShareID, got)
	}
	_, err := users.Add(ctx, &SharedLinkUser{ShareID: link.ShareID, UserEmail: " Invite-Only@Placeholder.invalid ", AccessLevel: accessLevelViewer, AddedByUserID: markerTestOwner})
	if !errors.Is(err, ErrReservedInviteeEmail) {
		t.Fatalf("Add(%s, placeholder) error = %v, want ErrReservedInviteeEmail", link.ShareID, err)
	}
}
