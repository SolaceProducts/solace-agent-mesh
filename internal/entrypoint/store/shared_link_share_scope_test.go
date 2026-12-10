// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"testing"

	"github.com/google/go-cmp/cmp"
)

const (
	scopeTestOwner           = "scope-owner"
	scopeTestSession         = "00000000-0000-0000-0000-00000000a001"
	scopeTestUnsharedSession = "00000000-0000-0000-0000-00000000a002"
	scopeTestShare           = "scope-share"
)

func seedScopeLink(t *testing.T, db *DB, owner, generalAccess string, invitees []string) {
	t.Helper()
	ctx := context.Background()
	if err := NewSharedLinkRepo(db).Create(ctx, &SharedLink{
		ShareID:       scopeTestShare,
		SessionID:     scopeTestSession,
		UserID:        owner,
		GeneralAccess: generalAccess,
	}); err != nil {
		t.Fatalf("Create(%s): %v", scopeTestShare, err)
	}
	for _, email := range invitees {
		if _, err := NewSharedLinkUserRepo(db).Add(ctx, &SharedLinkUser{
			ShareID:       scopeTestShare,
			UserEmail:     email,
			AccessLevel:   "resource_viewer",
			AddedAt:       1000,
			AddedByUserID: owner,
		}); err != nil {
			t.Fatalf("Add(%s, %s): %v", scopeTestShare, email, err)
		}
	}
}

func TestSharedLinkRepo_ShareScopesForSessions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name          string
		owner         string
		generalAccess string
		invitees      []string
		wantScope     string
	}{
		{name: "invite-only link with nobody invited is private", owner: scopeTestOwner, generalAccess: "invited", wantScope: "private"},
		{name: "invite-only link with an invitee is invited", owner: scopeTestOwner, generalAccess: "invited", invitees: []string{"viewer@example.com"}, wantScope: "invited"},
		{name: "organization link with nobody invited is organization", owner: scopeTestOwner, generalAccess: "organization", wantScope: "organization"},
		{name: "organization wins over invitees", owner: scopeTestOwner, generalAccess: "organization", invitees: []string{"viewer@example.com"}, wantScope: "organization"},
		{name: "pre-upgrade link with nobody invited is organization", owner: scopeTestOwner, generalAccess: "", wantScope: "organization"},
		{name: "pre-upgrade link with an invitee is invited", owner: scopeTestOwner, generalAccess: "", invitees: []string{"viewer@example.com"}, wantScope: "invited"},
		{name: "link owned by someone else reports that owner", owner: "other-owner", generalAccess: "organization", wantScope: "organization"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newTestDB(t)
			seedScopeLink(t, db, tt.owner, tt.generalAccess, tt.invitees)

			got, err := NewSharedLinkRepo(db).ShareScopesForSessions(context.Background(), []string{scopeTestSession, scopeTestUnsharedSession})
			if err != nil {
				t.Fatalf("ShareScopesForSessions: %v", err)
			}
			want := []*SessionShareScope{{SessionID: scopeTestSession, OwnerUserID: tt.owner, ShareScope: tt.wantScope}}
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("ShareScopesForSessions(%s) mismatch (-want +got):\n%s", scopeTestSession, diff)
			}
		})
	}
}

func TestSharedLinkRepo_ShareScopesForSessionsSkipsStoppedShares(t *testing.T) {
	db := newTestDB(t)
	seedScopeLink(t, db, scopeTestOwner, "organization", nil)
	linkRepo := NewSharedLinkRepo(db)
	if err := linkRepo.SoftDelete(context.Background(), scopeTestShare); err != nil {
		t.Fatalf("SoftDelete(%s): %v", scopeTestShare, err)
	}

	got, err := linkRepo.ShareScopesForSessions(context.Background(), []string{scopeTestSession})
	if err != nil {
		t.Fatalf("ShareScopesForSessions: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("ShareScopesForSessions(%s) after stop sharing = %+v, want no rows", scopeTestSession, got)
	}
}

func TestSharedLinkRepo_ShareScopesForSessionsWithNoSessionIDsReturnsNothing(t *testing.T) {
	db := newTestDB(t)

	got, err := NewSharedLinkRepo(db).ShareScopesForSessions(context.Background(), nil)
	if err != nil {
		t.Fatalf("ShareScopesForSessions(nil): %v", err)
	}
	if len(got) != 0 {
		t.Errorf("ShareScopesForSessions(nil) = %+v, want no rows", got)
	}
}

func TestSharedLinkRepo_ShareScopesForSessionsCountsAnInviteeThePreviousReleaseAddedAfterOrganizationWasSet(t *testing.T) {
	db := newTestDB(t)
	seedScopeLink(t, db, scopeTestOwner, GeneralAccessOrganization, nil)
	link, err := NewSharedLinkRepo(db).GetByID(context.Background(), scopeTestShare)
	if err != nil || link == nil {
		t.Fatalf("GetByID(%s) = %v, %v", scopeTestShare, link, err)
	}
	inviteAfterTheLinkWasSet(t, db, link, "viewer@example.com")

	got, err := NewSharedLinkRepo(db).ShareScopesForSessions(context.Background(), []string{scopeTestSession})
	if err != nil {
		t.Fatalf("ShareScopesForSessions: %v", err)
	}
	want := []*SessionShareScope{{SessionID: scopeTestSession, OwnerUserID: scopeTestOwner, ShareScope: ShareScopeInvited}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ShareScopesForSessions(%s) mismatch (-want +got):\n%s", scopeTestSession, diff)
	}
}
