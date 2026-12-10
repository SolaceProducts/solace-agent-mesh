// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package store

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
)

const (
	aslOwner   = "alice@example.com"
	aslInvitee = "bob@example.com"
	aslApp     = "test-ns"
)

func newArtifactShareLink(userID, sessionID, filename string) *ArtifactShareLink {
	name, email := "Alice", userID
	return &ArtifactShareLink{
		ShareID: idgen.New(), ResourceID: idgen.New(), UserID: userID, OwnerName: &name, OwnerEmail: &email,
		AppName: aslApp, SessionID: sessionID, Filename: filename,
	}
}

func createArtifactShareLink(t *testing.T, repo *ArtifactShareLinkRepo, l *ArtifactShareLink) *ArtifactShareLink {
	t.Helper()
	if err := repo.Create(context.Background(), l); err != nil {
		t.Fatalf("create link %s: %v", l.Filename, err)
	}
	return l
}

func grantArtifactShare(t *testing.T, grants *ResourceAccessShareRepo, l *ArtifactShareLink, emails ...string) {
	t.Helper()
	inputs := make([]ShareInput, 0, len(emails))
	for _, e := range emails {
		inputs = append(inputs, ShareInput{UserEmail: e, AccessLevel: "resource_viewer"})
	}
	if _, _, err := grants.BatchShare(context.Background(), l.ResourceID, ResourceTypeArtifactShare, inputs, l.UserID); err != nil {
		t.Fatalf("grant %v on %s: %v", emails, l.Filename, err)
	}
}

func TestArtifactShareLinkRepo_CreateGetAndLiveLookup(t *testing.T) {
	db := newTestDB(t)
	repo := NewArtifactShareLinkRepo(db)
	ctx := context.Background()
	session := idgen.New()
	title, mime, domains, version := "Quarterly", "text/html", "example.com,corp.example.com", 3
	link := newArtifactShareLink(aslOwner, session, "report.html")
	link.Title, link.MIMEType, link.AllowedDomains, link.ArtifactVersion = &title, &mime, &domains, &version
	link.GeneralAccess = GeneralAccessOrganization
	createArtifactShareLink(t, repo, link)

	got, err := repo.GetByID(ctx, link.ShareID)
	if err != nil || got == nil {
		t.Fatalf("GetByID = %v, %v", got, err)
	}
	if got.ResourceID != link.ResourceID || got.UserID != aslOwner || got.SessionID != session || got.Filename != "report.html" ||
		got.GeneralAccess != GeneralAccessOrganization || got.CreatedTime == 0 || got.UpdatedTime != got.CreatedTime || got.DeletedAt != nil {
		t.Errorf("GetByID = %+v, want the stored link", got)
	}
	if got.Title == nil || *got.Title != title || got.MIMEType == nil || *got.MIMEType != mime || got.ArtifactVersion == nil || *got.ArtifactVersion != version {
		t.Errorf("optional columns = title %v mime %v version %v", got.Title, got.MIMEType, got.ArtifactVersion)
	}
	if list := got.AllowedDomainsList(); len(list) != 2 || list[0] != "example.com" || list[1] != "corp.example.com" {
		t.Errorf("AllowedDomainsList = %v", list)
	}

	live, err := repo.GetLiveForArtifact(ctx, aslOwner, aslApp, session, "report.html")
	if err != nil || live == nil || live.ShareID != link.ShareID {
		t.Fatalf("GetLiveForArtifact = %+v, %v, want the link", live, err)
	}

	missing, err := repo.GetByID(ctx, idgen.New())
	if err != nil || missing != nil {
		t.Errorf("GetByID of an unknown id = %v, %v, want nil, nil", missing, err)
	}
	tests := []struct {
		name                         string
		user, app, session, filename string
	}{
		{name: "other user", user: "bob@example.com", app: aslApp, session: session, filename: "report.html"},
		{name: "other app", user: aslOwner, app: "elsewhere", session: session, filename: "report.html"},
		{name: "other session", user: aslOwner, app: aslApp, session: idgen.New(), filename: "report.html"},
		{name: "other file", user: aslOwner, app: aslApp, session: session, filename: "other.html"},
	}
	for _, tt := range tests {
		got, err := repo.GetLiveForArtifact(ctx, tt.user, tt.app, tt.session, tt.filename)
		if err != nil || got != nil {
			t.Errorf("GetLiveForArtifact(%s) = %v, %v, want nil, nil", tt.name, got, err)
		}
	}
}

func TestArtifactShareLinkRepo_CreateDefaultsAnInvalidGeneralAccessToInvited(t *testing.T) {
	db := newTestDB(t)
	repo := NewArtifactShareLinkRepo(db)
	link := newArtifactShareLink(aslOwner, idgen.New(), "report.html")
	link.GeneralAccess = ""
	createArtifactShareLink(t, repo, link)

	got, err := repo.GetByID(context.Background(), link.ShareID)
	if err != nil || got == nil || got.GeneralAccess != GeneralAccessInvited {
		t.Errorf("stored link = %+v, %v, want invited access", got, err)
	}
}

func TestArtifactShareLinkRepo_SharedWithUser(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name     string
		prepare  func(t *testing.T, repo *ArtifactShareLinkRepo, grants *ResourceAccessShareRepo, l *ArtifactShareLink)
		asEmail  string
		asOwner  string
		wantRows int
	}{
		{
			name:     "an invitee with a live grant",
			prepare:  func(*testing.T, *ArtifactShareLinkRepo, *ResourceAccessShareRepo, *ArtifactShareLink) {},
			asEmail:  aslInvitee,
			asOwner:  aslInvitee,
			wantRows: 1,
		},
		{
			name:     "the invitee email in other case",
			prepare:  func(*testing.T, *ArtifactShareLinkRepo, *ResourceAccessShareRepo, *ArtifactShareLink) {},
			asEmail:  "BOB@Example.com",
			asOwner:  "BOB@Example.com",
			wantRows: 1,
		},
		{
			name: "a soft-deleted link",
			prepare: func(t *testing.T, repo *ArtifactShareLinkRepo, grants *ResourceAccessShareRepo, l *ArtifactShareLink) {
				if ok, err := repo.SoftDeleteWithGrants(ctx, l, grants); err != nil || !ok {
					t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
				}
			},
			asEmail: aslInvitee, asOwner: aslInvitee, wantRows: 0,
		},
		{
			name: "a soft-deleted link whose grant row survives",
			prepare: func(t *testing.T, repo *ArtifactShareLinkRepo, _ *ResourceAccessShareRepo, l *ArtifactShareLink) {
				if _, err := repo.db.ExecContext(ctx, `UPDATE artifact_share_links SET deleted_at = ? WHERE share_id = ?`, int64(1), l.ShareID); err != nil {
					t.Fatalf("soft delete: %v", err)
				}
			},
			asEmail: aslInvitee, asOwner: aslInvitee, wantRows: 0,
		},
		{
			name: "a link whose grant was removed",
			prepare: func(t *testing.T, _ *ArtifactShareLinkRepo, grants *ResourceAccessShareRepo, l *ArtifactShareLink) {
				if _, removed, err := grants.BatchUnshare(ctx, l.ResourceID, ResourceTypeArtifactShare, []string{aslInvitee}); err != nil || len(removed) != 1 {
					t.Fatalf("BatchUnshare = %v, %v", removed, err)
				}
			},
			asEmail: aslInvitee, asOwner: aslInvitee, wantRows: 0,
		},
		{
			name: "the owner's own link, even with a grant to the owner",
			prepare: func(t *testing.T, _ *ArtifactShareLinkRepo, grants *ResourceAccessShareRepo, l *ArtifactShareLink) {
				grantArtifactShare(t, grants, l, aslOwner)
			},
			asEmail:  aslOwner,
			asOwner:  aslOwner,
			wantRows: 0,
		},
		{
			name:     "a person who was never invited",
			prepare:  func(*testing.T, *ArtifactShareLinkRepo, *ResourceAccessShareRepo, *ArtifactShareLink) {},
			asEmail:  "carol@example.com",
			asOwner:  "carol@example.com",
			wantRows: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newTestDB(t)
			repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
			link := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "report.html"))
			grantArtifactShare(t, grants, link, aslInvitee)
			tt.prepare(t, repo, grants, link)

			rows, err := repo.ListSharedWithUser(ctx, tt.asEmail, tt.asOwner, 10, 0)
			if err != nil {
				t.Fatalf("ListSharedWithUser: %v", err)
			}
			count, err := repo.CountSharedWithUser(ctx, tt.asEmail, tt.asOwner)
			if err != nil {
				t.Fatalf("CountSharedWithUser: %v", err)
			}
			if len(rows) != tt.wantRows || count != tt.wantRows {
				t.Fatalf("rows = %d, count = %d, want %d", len(rows), count, tt.wantRows)
			}
			if tt.wantRows == 1 {
				r := rows[0]
				if r.ShareID != link.ShareID || r.Filename != "report.html" || r.OwnerUserID != aslOwner || r.SharedAt == 0 ||
					r.OwnerEmail == nil || *r.OwnerEmail != aslOwner || r.OwnerName == nil || *r.OwnerName != "Alice" {
					t.Errorf("row = %+v, want the invited link with its owner", r)
				}
			}
		})
	}
}

func TestArtifactShareLinkRepo_SharedWithUserPagesAndIgnoresOtherResourceTypes(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	for _, name := range []string{"a.html", "b.html", "c.html"} {
		grantArtifactShare(t, grants, createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), name)), aslInvitee)
	}
	ungranted := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "d.html"))
	if _, _, err := grants.BatchShare(ctx, ungranted.ResourceID, "project", []ShareInput{{UserEmail: aslInvitee, AccessLevel: "resource_viewer"}}, aslOwner); err != nil {
		t.Fatalf("grant on another resource type: %v", err)
	}

	count, err := repo.CountSharedWithUser(ctx, aslInvitee, aslInvitee)
	if err != nil || count != 3 {
		t.Fatalf("count = %d, %v, want 3", count, err)
	}
	first, err := repo.ListSharedWithUser(ctx, aslInvitee, aslInvitee, 2, 0)
	if err != nil || len(first) != 2 {
		t.Fatalf("first page = %d, %v, want 2", len(first), err)
	}
	second, err := repo.ListSharedWithUser(ctx, aslInvitee, aslInvitee, 2, 2)
	if err != nil || len(second) != 1 {
		t.Fatalf("second page = %d, %v, want 1", len(second), err)
	}
	seen := map[string]bool{}
	for _, r := range append(first, second...) {
		seen[r.ShareID] = true
	}
	if len(seen) != 3 {
		t.Errorf("pages overlap: %v", seen)
	}
}

func TestArtifactShareLinkRepo_ListAndCountByUserHonourFiltersAndSkipDeleted(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	session := idgen.New()
	report := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "report.html"))
	createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "notes.html"))
	createArtifactShareLink(t, repo, newArtifactShareLink(aslInvitee, idgen.New(), "bobs.html"))
	gone := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "gone.html"))
	if ok, err := repo.SoftDeleteWithGrants(ctx, gone, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}

	tests := []struct {
		name   string
		user   string
		filter ArtifactShareLinkFilter
		want   int
	}{
		{name: "all live links of the owner", user: aslOwner, want: 2},
		{name: "another user's links", user: aslInvitee, want: 1},
		{name: "session filter", user: aslOwner, filter: ArtifactShareLinkFilter{SessionID: session}, want: 2},
		{name: "filename filter", user: aslOwner, filter: ArtifactShareLinkFilter{Filename: "report.html"}, want: 1},
		{name: "session and filename", user: aslOwner, filter: ArtifactShareLinkFilter{SessionID: report.SessionID, Filename: "notes.html"}, want: 1},
		{name: "deleted file", user: aslOwner, filter: ArtifactShareLinkFilter{Filename: "gone.html"}, want: 0},
		{name: "another user's file", user: aslOwner, filter: ArtifactShareLinkFilter{Filename: "bobs.html"}, want: 0},
	}
	for _, tt := range tests {
		links, err := repo.ListByUser(ctx, tt.user, tt.filter, 10, 0)
		if err != nil {
			t.Fatalf("%s: ListByUser: %v", tt.name, err)
		}
		count, err := repo.CountByUser(ctx, tt.user, tt.filter)
		if err != nil {
			t.Fatalf("%s: CountByUser: %v", tt.name, err)
		}
		if len(links) != tt.want || count != tt.want {
			t.Errorf("%s: list = %d, count = %d, want %d", tt.name, len(links), count, tt.want)
		}
	}
}

func TestArtifactShareLinkRepo_UpdateTouchesOnlyTheFieldsInThePatch(t *testing.T) {
	ctx := context.Background()
	newLink := func(t *testing.T, repo *ArtifactShareLinkRepo) *ArtifactShareLink {
		title, domains, version := "original", "example.com", 2
		l := newArtifactShareLink(aslOwner, idgen.New(), "report.html")
		l.Title, l.AllowedDomains, l.ArtifactVersion = &title, &domains, &version
		l.GeneralAccess = GeneralAccessOrganization
		return createArtifactShareLink(t, repo, l)
	}
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }

	tests := []struct {
		name        string
		patch       ArtifactShareLinkPatch
		wantTitle   *string
		wantDomains *string
		wantAccess  string
		wantVersion *int
	}{
		{name: "empty patch", wantTitle: str("original"), wantDomains: str("example.com"), wantAccess: GeneralAccessOrganization, wantVersion: num(2)},
		{name: "title only", patch: ArtifactShareLinkPatch{SetTitle: true, Title: str("renamed")}, wantTitle: str("renamed"), wantDomains: str("example.com"), wantAccess: GeneralAccessOrganization, wantVersion: num(2)},
		{name: "title cleared", patch: ArtifactShareLinkPatch{SetTitle: true}, wantDomains: str("example.com"), wantAccess: GeneralAccessOrganization, wantVersion: num(2)},
		{name: "general access only", patch: ArtifactShareLinkPatch{GeneralAccess: str(GeneralAccessInvited)}, wantTitle: str("original"), wantDomains: str("example.com"), wantAccess: GeneralAccessInvited, wantVersion: num(2)},
		{name: "domains only", patch: ArtifactShareLinkPatch{SetAllowedDomains: true, AllowedDomains: str("other.com")}, wantTitle: str("original"), wantDomains: str("other.com"), wantAccess: GeneralAccessOrganization, wantVersion: num(2)},
		{name: "domains cleared", patch: ArtifactShareLinkPatch{SetAllowedDomains: true}, wantTitle: str("original"), wantAccess: GeneralAccessOrganization, wantVersion: num(2)},
		{name: "pin moved", patch: ArtifactShareLinkPatch{SetArtifactVersion: true, ArtifactVersion: num(5)}, wantTitle: str("original"), wantDomains: str("example.com"), wantAccess: GeneralAccessOrganization, wantVersion: num(5)},
		{name: "pin cleared", patch: ArtifactShareLinkPatch{SetArtifactVersion: true}, wantTitle: str("original"), wantDomains: str("example.com"), wantAccess: GeneralAccessOrganization},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := newTestDB(t)
			repo := NewArtifactShareLinkRepo(db)
			link := newLink(t, repo)

			updated, err := repo.Update(ctx, link.ShareID, tt.patch)
			if err != nil || !updated {
				t.Fatalf("Update = %v, %v", updated, err)
			}

			got, err := repo.GetByID(ctx, link.ShareID)
			if err != nil || got == nil {
				t.Fatalf("GetByID = %v, %v", got, err)
			}
			if !equalStrPtr(got.Title, tt.wantTitle) || !equalStrPtr(got.AllowedDomains, tt.wantDomains) || got.GeneralAccess != tt.wantAccess || !equalIntPtr(got.ArtifactVersion, tt.wantVersion) {
				t.Errorf("after patch: title %v domains %v access %q version %v; want title %v domains %v access %q version %v",
					deref(got.Title), deref(got.AllowedDomains), got.GeneralAccess, got.ArtifactVersion,
					deref(tt.wantTitle), deref(tt.wantDomains), tt.wantAccess, tt.wantVersion)
			}
			if got.Filename != "report.html" || got.UserID != aslOwner || got.ResourceID != link.ResourceID {
				t.Errorf("identity columns changed: %+v", got)
			}
		})
	}
}

func TestArtifactShareLinkRepo_UpdateOfAMissingOrDeletedLinkChangesNothing(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	title := "x"
	if ok, err := repo.Update(ctx, idgen.New(), ArtifactShareLinkPatch{SetTitle: true, Title: &title}); err != nil || ok {
		t.Errorf("Update of an unknown link = %v, %v, want false, nil", ok, err)
	}
	link := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "report.html"))
	if ok, err := repo.SoftDeleteWithGrants(ctx, link, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}
	if ok, err := repo.Update(ctx, link.ShareID, ArtifactShareLinkPatch{SetTitle: true, Title: &title}); err != nil || ok {
		t.Errorf("Update of a deleted link = %v, %v, want false, nil", ok, err)
	}
	if got, err := repo.GetByID(ctx, link.ShareID); err != nil || got != nil {
		t.Errorf("GetByID of a deleted link = %v, %v, want nil, nil", got, err)
	}
	if ok, err := repo.SoftDeleteWithGrants(ctx, link, grants); err != nil || ok {
		t.Errorf("second SoftDeleteWithGrants = %v, %v, want false, nil", ok, err)
	}
}

func TestArtifactShareLinkRepo_SoftDeleteRemovesTheLinksGrantsOnly(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	doomed := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "doomed.html"))
	kept := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "kept.html"))
	grantArtifactShare(t, grants, doomed, aslInvitee)
	grantArtifactShare(t, grants, kept, aslInvitee)

	if ok, err := repo.SoftDeleteWithGrants(ctx, doomed, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}

	if got, err := grants.GetCollaborators(ctx, doomed.ResourceID, ResourceTypeArtifactShare); err != nil || len(got) != 0 {
		t.Errorf("grants of the deleted link = %v, %v, want none", got, err)
	}
	if got, err := grants.GetCollaborators(ctx, kept.ResourceID, ResourceTypeArtifactShare); err != nil || len(got) != 1 {
		t.Errorf("grants of the other link = %v, %v, want one", got, err)
	}
	if got, err := repo.GetByID(ctx, kept.ShareID); err != nil || got == nil {
		t.Errorf("the other link = %v, %v, want it live", got, err)
	}
}

func TestArtifactShareLinkRepo_OnlyOneLiveLinkPerUserSessionAndFile(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	session := idgen.New()
	first := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "report.html"))

	tests := []struct {
		name    string
		link    *ArtifactShareLink
		wantErr bool
	}{
		{name: "same user, session and file", link: newArtifactShareLink(aslOwner, session, "report.html"), wantErr: true},
		{name: "another file", link: newArtifactShareLink(aslOwner, session, "other.html")},
		{name: "another session", link: newArtifactShareLink(aslOwner, idgen.New(), "report.html")},
		{name: "another user", link: newArtifactShareLink(aslInvitee, session, "report.html")},
		{name: "another app", link: func() *ArtifactShareLink {
			l := newArtifactShareLink(aslOwner, session, "report.html")
			l.AppName = "elsewhere"
			return l
		}()},
	}
	for _, tt := range tests {
		err := repo.Create(ctx, tt.link)
		if tt.wantErr && err == nil {
			t.Errorf("%s: second live link was accepted, want the unique index to refuse it", tt.name)
		}
		if !tt.wantErr && err != nil {
			t.Errorf("%s: create = %v, want it accepted", tt.name, err)
		}
	}

	live, err := repo.GetLiveForArtifact(ctx, aslOwner, aslApp, session, "report.html")
	if err != nil || live == nil || live.ShareID != first.ShareID {
		t.Fatalf("live link = %+v, %v, want the first", live, err)
	}
	if ok, err := repo.SoftDeleteWithGrants(ctx, first, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}
	if got, err := repo.GetLiveForArtifact(ctx, aslOwner, aslApp, session, "report.html"); err != nil || got != nil {
		t.Errorf("live link after delete = %v, %v, want none", got, err)
	}
	replacement := newArtifactShareLink(aslOwner, session, "report.html")
	if err := repo.Create(ctx, replacement); err != nil {
		t.Fatalf("create after the first was deleted: %v", err)
	}
	if got, err := repo.GetLiveForArtifact(ctx, aslOwner, aslApp, session, "report.html"); err != nil || got == nil || got.ShareID != replacement.ShareID {
		t.Errorf("live link = %v, %v, want the replacement", got, err)
	}
}

func equalStrPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalIntPtr(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func TestArtifactShareLinkRepo_CreateIfAbsentKeepsTheLiveLink(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	session := idgen.New()

	first := newArtifactShareLink(aslOwner, session, "report.html")
	if inserted, err := repo.CreateIfAbsent(ctx, first); err != nil || !inserted {
		t.Fatalf("first CreateIfAbsent = %v, %v; want inserted", inserted, err)
	}
	second := newArtifactShareLink(aslOwner, session, "report.html")
	if inserted, err := repo.CreateIfAbsent(ctx, second); err != nil || inserted {
		t.Fatalf("second CreateIfAbsent = %v, %v; want not inserted and no error", inserted, err)
	}
	live, err := repo.GetLiveForArtifact(ctx, aslOwner, first.AppName, session, "report.html")
	if err != nil || live == nil || live.ShareID != first.ShareID {
		t.Fatalf("live link = %+v, %v; want %s", live, err, first.ShareID)
	}
	if got, err := repo.GetByID(ctx, second.ShareID); err != nil || got != nil {
		t.Errorf("skipped link stored = %+v, %v", got, err)
	}

	if ok, err := repo.SoftDeleteWithGrants(ctx, first, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}
	third := newArtifactShareLink(aslOwner, session, "report.html")
	if inserted, err := repo.CreateIfAbsent(ctx, third); err != nil || !inserted {
		t.Fatalf("CreateIfAbsent after delete = %v, %v; want inserted", inserted, err)
	}
}

func TestArtifactShareLinkRepo_ListLiveMatchesOneUsersLiveLinks(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db)
	session, other := idgen.New(), idgen.New()
	report := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "report.html"))
	notes := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "user:notes.md"))
	elsewhere := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, other, "report.html"))
	bobs := createArtifactShareLink(t, repo, newArtifactShareLink(aslInvitee, session, "report.html"))
	otherApp := newArtifactShareLink(aslOwner, session, "chart.html")
	otherApp.AppName = "other-app"
	createArtifactShareLink(t, repo, otherApp)
	gone := createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, session, "gone.html"))
	if ok, err := repo.SoftDeleteWithGrants(ctx, gone, grants); err != nil || !ok {
		t.Fatalf("SoftDeleteWithGrants = %v, %v", ok, err)
	}

	tests := []struct {
		name  string
		user  string
		match LiveShareMatch
		want  []*ArtifactShareLink
	}{
		{name: "one file in one chat", user: aslOwner, match: LiveShareMatch{AppName: aslApp, SessionID: session, Filename: "report.html"}, want: []*ArtifactShareLink{report}},
		{name: "one name in every chat", user: aslOwner, match: LiveShareMatch{AppName: aslApp, Filename: "report.html"}, want: []*ArtifactShareLink{report, elsewhere}},
		{name: "a whole chat", user: aslOwner, match: LiveShareMatch{SessionID: session}, want: []*ArtifactShareLink{report, notes, otherApp}},
		{name: "a chat without user files", user: aslOwner, match: LiveShareMatch{SessionID: session, ExcludeUserScoped: true}, want: []*ArtifactShareLink{report, otherApp}},
		{name: "another app", user: aslOwner, match: LiveShareMatch{AppName: "other-app", SessionID: session}, want: []*ArtifactShareLink{otherApp}},
		{name: "another user", user: aslInvitee, match: LiveShareMatch{Filename: "report.html"}, want: []*ArtifactShareLink{bobs}},
		{name: "a deleted link", user: aslOwner, match: LiveShareMatch{Filename: "gone.html"}},
	}
	for _, tt := range tests {
		links, err := repo.ListLive(ctx, tt.user, tt.match)
		if err != nil {
			t.Fatalf("%s: ListLive: %v", tt.name, err)
		}
		if got, want := sortedShareIDs(links), sortedShareIDs(tt.want); !slices.Equal(got, want) {
			t.Errorf("%s: ListLive = %v, want %v", tt.name, got, want)
		}
	}

	refused := []struct {
		name  string
		user  string
		match LiveShareMatch
	}{
		{name: "no chat or file", user: aslOwner, match: LiveShareMatch{AppName: aslApp, ExcludeUserScoped: true}},
		{name: "no user", match: LiveShareMatch{SessionID: session}},
	}
	for _, tt := range refused {
		if links, err := repo.ListLive(ctx, tt.user, tt.match); !errors.Is(err, ErrEmptyLiveShareMatch) {
			t.Errorf("%s: ListLive = %d links, %v; want ErrEmptyLiveShareMatch", tt.name, len(links), err)
		}
	}
}

func sortedShareIDs(links []*ArtifactShareLink) []string {
	ids := make([]string, 0, len(links))
	for _, l := range links {
		ids = append(ids, l.ShareID)
	}
	slices.Sort(ids)
	return ids
}

func TestArtifactShareLinkRepo_ListsHideLinksOfDeletedChatsOnly(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo, grants, sessions := NewArtifactShareLinkRepo(db), NewResourceAccessShareRepo(db), NewSessionRepo(db)
	live, deleted := idgen.New(), idgen.New()
	for _, id := range []string{live, deleted} {
		if err := sessions.Create(ctx, &Session{ID: id, UserID: aslOwner}); err != nil {
			t.Fatalf("create session: %v", err)
		}
	}
	if _, err := sessions.SoftDelete(ctx, deleted, aslOwner); err != nil {
		t.Fatalf("soft-delete session: %v", err)
	}
	for _, l := range []*ArtifactShareLink{
		createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, live, "live.html")),
		createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, idgen.New(), "no-row.html")),
		createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, deleted, "user:notes.md")),
		createArtifactShareLink(t, repo, newArtifactShareLink(aslOwner, deleted, "gone.html")),
	} {
		grantArtifactShare(t, grants, l, aslInvitee)
	}
	want := []string{"live.html", "no-row.html", "user:notes.md"}

	owned, err := repo.ListByUser(ctx, aslOwner, ArtifactShareLinkFilter{}, 10, 0)
	if err != nil {
		t.Fatalf("ListByUser: %v", err)
	}
	ownedCount, err := repo.CountByUser(ctx, aslOwner, ArtifactShareLinkFilter{})
	if err != nil {
		t.Fatalf("CountByUser: %v", err)
	}
	ownedNames := make([]string, 0, len(owned))
	for _, l := range owned {
		ownedNames = append(ownedNames, l.Filename)
	}
	slices.Sort(ownedNames)
	if !slices.Equal(ownedNames, want) || ownedCount != len(want) {
		t.Errorf("owner list = %v, count = %d, want %v", ownedNames, ownedCount, want)
	}

	shared, err := repo.ListSharedWithUser(ctx, aslInvitee, aslInvitee, 10, 0)
	if err != nil {
		t.Fatalf("ListSharedWithUser: %v", err)
	}
	sharedCount, err := repo.CountSharedWithUser(ctx, aslInvitee, aslInvitee)
	if err != nil {
		t.Fatalf("CountSharedWithUser: %v", err)
	}
	sharedNames := make([]string, 0, len(shared))
	for _, r := range shared {
		sharedNames = append(sharedNames, r.Filename)
	}
	slices.Sort(sharedNames)
	if !slices.Equal(sharedNames, want) || sharedCount != len(want) {
		t.Errorf("shared with me = %v, count = %d, want %v", sharedNames, sharedCount, want)
	}
}
