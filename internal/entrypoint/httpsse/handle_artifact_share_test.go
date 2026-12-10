// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"

	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	coreauth "github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const (
	shareAlice = "alice@example.com"
	shareBob   = "bob@example.com"
	shareEve   = "eve@other.com"
)

type artifactShareFixture struct {
	t       *testing.T
	adapter *HTTPSSEAdapter
	mux     *http.ServeMux
	artSvc  *artifact.ScopedService
	db      *store.DB
	core    *entrypoint.GatewayCore
	shareH  *artifactShareHandler
}

func setupArtifactShareTest(t *testing.T, enabled bool) *artifactShareFixture {
	t.Helper()
	return setupArtifactShareTestWith(t, enabled)
}

func setupArtifactShareTestWith(t *testing.T, enabled bool, opts ...runtime.Option) *artifactShareFixture {
	t.Helper()
	adapter, core, _, _, _ := setupTestAdapterWithDB(t)
	artSvc := newTestArtSvc()
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyArtifactSharing, Name: "artifact sharing", Default: enabled})
	rtOpts := append([]runtime.Option{runtime.WithLogger(slog.Default()), runtime.WithArtifacts(artSvc), runtime.WithFeatureRegistry(reg)}, opts...)
	core.SetServices(runtime.NewRuntime(broker.NewDevBroker(), nil, rtOpts...).Services())
	mux := http.NewServeMux()
	shareH := adapter.registerArtifactShareRoutes(mux, core, core.Store())
	return &artifactShareFixture{t: t, adapter: adapter, mux: mux, artSvc: artSvc, db: core.Store(), core: core, shareH: shareH}
}

func (f *artifactShareFixture) save(sessionID, filename, body, mime string) {
	f.t.Helper()
	f.saveAs(shareAlice, sessionID, filename, body, mime)
}

func (f *artifactShareFixture) saveAs(userID, sessionID, filename, body, mime string) {
	f.t.Helper()
	if _, err := artifact.SaveWithMetadata(f.t.Context(), f.artSvc, "", userID, sessionID, filename, []byte(body), mime, artifact.MetadataOpts{}, slog.Default()); err != nil {
		f.t.Fatalf("save %s: %v", filename, err)
	}
}

func (f *artifactShareFixture) do(method, target, body, caller string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if caller != "" {
		req = withIdentity(req, caller)
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

func (f *artifactShareFixture) share(extra string) (ArtifactShareResponse, string) {
	f.t.Helper()
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>v0</h1>", "text/html")
	rec := f.do("POST", "/api/v1/artifactShares", `{"sessionId":"`+sessionID+`","filename":"report.html"`+extra+`}`, shareAlice)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create share: %d %s", rec.Code, rec.Body)
	}
	return decodeArtifactShare(f.t, rec), sessionID
}

func decodeArtifactShare(t *testing.T, rec *httptest.ResponseRecorder) ArtifactShareResponse {
	t.Helper()
	var resp ArtifactShareResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode share: %v (%s)", err, rec.Body)
	}
	return resp
}

func TestArtifactShare_RoutesAbsentWhenFlagOff(t *testing.T) {
	f := setupArtifactShareTest(t, false)

	if rec := f.do("POST", "/api/v1/artifactShares", `{}`, shareAlice); rec.Code != http.StatusNotFound {
		t.Errorf("create with the flag off = %d, want 404 (no route)", rec.Code)
	}
}

const orgWide = `,"generalAccess":"organization"`

func TestArtifactShare_AnOrganizationLinkLetsAnySignedInUserViewButOnlyTheOwnerSeesTheChat(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)

	if !share.FollowLatest || share.SessionID != sessionID || !share.IsOwner || !strings.Contains(share.ShareURL, "#/artifactShare/"+share.ID) {
		t.Fatalf("owner view = %+v", share)
	}
	rec := f.do("GET", "/api/v1/artifactShares/"+share.ID, "", shareEve)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer get = %d %s", rec.Code, rec.Body)
	}
	if viewer := decodeArtifactShare(t, rec); viewer.IsOwner || viewer.SessionID != "" || viewer.Owner.Email != shareAlice {
		t.Errorf("viewer view = %+v, want no session and alice as owner", viewer)
	}
}

func TestArtifactShare_NamedPeopleRestrictTheLinkAndEveryRefusalIsTheSame404(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	if rec := f.do("POST", "/api/v1/artifactShares/"+share.ID+"/users", `{"shares":[{"userEmail":"Bob@Example.com","accessLevel":"resource_viewer"}]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("add bob = %d %s", rec.Code, rec.Body)
	}

	if rec := f.do("GET", "/api/v1/artifactShares/"+share.ID, "", shareBob); rec.Code != http.StatusOK {
		t.Errorf("named viewer = %d, want 200", rec.Code)
	}
	denied := f.do("GET", "/api/v1/artifactShares/"+share.ID, "", shareEve)
	missing := f.do("GET", "/api/v1/artifactShares/"+generateShareID(), "", shareEve)
	if denied.Code != http.StatusNotFound || errorMessage(t, denied) != errorMessage(t, missing) {
		t.Errorf("refused = %d %s, missing = %d %s; want the same 404", denied.Code, denied.Body, missing.Code, missing.Body)
	}
}

func TestArtifactShare_AllowedDomainsLimitAnOrganizationLink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide + `,"allowedDomains":["example.com"]`)

	if rec := f.do("GET", "/api/v1/artifactShares/"+share.ID+"/content", "", shareBob); rec.Code != http.StatusOK {
		t.Errorf("same-domain viewer = %d, want 200", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/artifactShares/"+share.ID+"/content", "", shareEve); rec.Code != http.StatusNotFound {
		t.Errorf("other-domain viewer = %d, want 404", rec.Code)
	}
}

func TestArtifactShare_InviteesAndDomainsMatchWithoutRegardToCase(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	invited, _ := f.share("")
	if rec := f.do("POST", artifactSharesURL+"/"+invited.ID+"/users", `{"shares":[{"userEmail":"BOB@Example.COM"}]}`, shareAlice); rec.Code/100 != 2 {
		t.Fatalf("invite = %d %s", rec.Code, rec.Body)
	}
	domain, _ := f.share(orgWide + `,"allowedDomains":["EXAMPLE.com"]`)

	for _, id := range []string{invited.ID, domain.ID} {
		for _, caller := range []string{shareBob, "Bob@EXAMPLE.com"} {
			if rec := f.content(id, caller); rec.Code != http.StatusOK {
				t.Errorf("%s reading %s = %d, want 200", caller, id, rec.Code)
			}
		}
	}
}

func TestArtifactShare_OnlyTheOwnerChangesOrRemovesALink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")

	for _, tc := range []struct{ method, path, body string }{
		{"PATCH", "", `{"title":"mine now"}`},
		{"DELETE", "", ""},
		{"GET", "/users", ""},
		{"POST", "/users", `{"shares":[{"userEmail":"eve@other.com"}]}`},
		{"DELETE", "/users", `{"userEmails":["bob@example.com"]}`},
	} {
		if rec := f.do(tc.method, "/api/v1/artifactShares/"+share.ID+tc.path, tc.body, shareBob); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s by a viewer = %d, want 404", tc.method, tc.path, rec.Code)
		}
	}

	if rec := f.do("DELETE", "/api/v1/artifactShares/"+share.ID, "", shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("owner delete = %d", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/artifactShares/"+share.ID, "", shareBob); rec.Code != http.StatusNotFound {
		t.Errorf("viewer after delete = %d, want 404", rec.Code)
	}
}

func TestArtifactShare_CannotShareAnotherUsersArtifact(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>alice</h1>", "text/html")

	rec := f.do("POST", "/api/v1/artifactShares", `{"sessionId":"`+sessionID+`","filename":"report.html"}`, shareEve)

	if rec.Code != http.StatusNotFound {
		t.Errorf("sharing alice's artifact as eve = %d, want 404", rec.Code)
	}
}

func TestArtifactShare_UnfollowPinsTheLinkToTheCurrentVersion(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	f.save(sessionID, "report.html", "<h1>v1</h1>", "text/html")

	rec := f.do("PATCH", "/api/v1/artifactShares/"+share.ID, `{"followLatest":false}`, shareAlice)
	pinned := decodeArtifactShare(t, rec)
	f.save(sessionID, "report.html", "<h1>v2</h1>", "text/html")

	if pinned.FollowLatest || pinned.Version == nil || *pinned.Version != 1 {
		t.Fatalf("pinned = %+v, want version 1", pinned)
	}
	if body := f.do("GET", "/api/v1/artifactShares/"+share.ID+"/content", "", shareBob).Body.String(); body != "<h1>v1</h1>" {
		t.Errorf("pinned content = %q, want v1", body)
	}
}

func TestArtifactShare_NamedPeopleAreStoredUnderAUUIDSoPostgresAcceptsThem(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	if rec := f.do("POST", "/api/v1/artifactShares/"+share.ID+"/users", `{"shares":[{"userEmail":"bob@example.com","accessLevel":"resource_viewer"}]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("add bob = %d %s", rec.Code, rec.Body)
	}

	ids, err := store.NewResourceAccessShareRepo(f.db).GetSharedResourceIDs(t.Context(), shareBob, store.ResourceTypeArtifactShare)
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || uuid.Validate(ids[0]) != nil {
		t.Errorf("grant resource ids = %q, want one UUID, which a Postgres UUID column stores", ids)
	}
}

func (f *artifactShareFixture) sharedWithMe(caller string) []ArtifactSharedWithMeItem {
	f.t.Helper()
	rec := f.do("GET", "/api/v1/artifactShares/sharedWithMe", "", caller)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("shared with me as %s = %d %s", caller, rec.Code, rec.Body)
	}
	var resp PaginatedResponse[ArtifactSharedWithMeItem]
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.t.Fatalf("decode shared with me: %v (%s)", err, rec.Body)
	}
	return resp.Data
}

func TestArtifactShare_SharedWithMeListsOnlyLinksTheCallerWasInvitedTo(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	invited, _ := f.share("")
	if rec := f.do("POST", "/api/v1/artifactShares/"+invited.ID+"/users", `{"shares":[{"userEmail":"Bob@Example.com"}]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("add bob = %d %s", rec.Code, rec.Body)
	}
	f.share("")
	f.share(`,"allowedDomains":["example.com"]`)

	items := f.sharedWithMe(shareBob)

	if len(items) != 1 || items[0].ID != invited.ID || items[0].Filename != "report.html" || items[0].Owner.Email != shareAlice || items[0].SharedAt == "" || !strings.HasSuffix(items[0].ShareURL, "#/artifactShare/"+invited.ID) {
		t.Fatalf("bob's shared-with-me = %+v, want only the link he was invited to", items)
	}
	if got := f.sharedWithMe(shareEve); len(got) != 0 {
		t.Errorf("uninvited eve sees %+v, want nothing", got)
	}
}

func TestArtifactShare_SharedWithMeSkipsTheOwnersOwnLinksAndRemovedLinks(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	own, _ := f.share("")
	f.do("POST", "/api/v1/artifactShares/"+own.ID+"/users", `{"shares":[{"userEmail":"alice@example.com"},{"userEmail":"bob@example.com"}]}`, shareAlice)

	if got := f.sharedWithMe(shareAlice); len(got) != 0 {
		t.Errorf("owner sees her own link as shared with her: %+v", got)
	}
	if got := f.sharedWithMe(shareBob); len(got) != 1 {
		t.Fatalf("bob sees %+v, want 1", got)
	}
	if rec := f.do("DELETE", "/api/v1/artifactShares/"+own.ID, "", shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if got := f.sharedWithMe(shareBob); len(got) != 0 {
		t.Errorf("bob still sees a removed link: %+v", got)
	}
}

func TestArtifactShare_SharedWithMePagesAndNeedsASignedInCaller(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	for range 3 {
		share, _ := f.share("")
		f.do("POST", "/api/v1/artifactShares/"+share.ID+"/users", `{"shares":[{"userEmail":"bob@example.com"}]}`, shareAlice)
	}

	rec := f.do("GET", "/api/v1/artifactShares/sharedWithMe?pageSize=2", "", shareBob)
	var resp PaginatedResponse[ArtifactSharedWithMeItem]
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Data) != 2 || resp.Meta.Pagination.Count != 3 {
		t.Errorf("page = %d items of %d, want 2 of 3", len(resp.Data), resp.Meta.Pagination.Count)
	}
	if rec := f.do("GET", "/api/v1/artifactShares/sharedWithMe?pageSize=abc", "", shareBob); rec.Code != http.StatusBadRequest {
		t.Errorf("bad pageSize = %d, want 400", rec.Code)
	}
	if got := f.sharedWithMe(""); len(got) != 0 {
		t.Errorf("anonymous caller sees %+v, want nothing", got)
	}
}

func (f *artifactShareFixture) addUser(shareID, email string) {
	f.t.Helper()
	body := `{"shares":[{"userEmail":"` + email + `","accessLevel":"resource_viewer"}]}`
	if rec := f.do("POST", "/api/v1/artifactShares/"+shareID+"/users", body, shareAlice); rec.Code != http.StatusNoContent {
		f.t.Fatalf("add %s = %d %s", email, rec.Code, rec.Body)
	}
}

func (f *artifactShareFixture) status(shareID, caller string) int {
	f.t.Helper()
	return f.do("GET", "/api/v1/artifactShares/"+shareID, "", caller).Code
}

func (f *artifactShareFixture) events(key string) <-chan UserNotification {
	f.t.Helper()
	ch, remove := f.adapter.sseManager.AddUserNotificationQueue(key)
	f.t.Cleanup(remove)
	return ch
}

func nextArtifactEvent(t *testing.T, events <-chan UserNotification) artifactSharedEvent {
	t.Helper()
	select {
	case evt := <-events:
		if evt.Event != shareEventArtifactShared {
			t.Fatalf("event = %q, want %q", evt.Event, shareEventArtifactShared)
		}
		var payload artifactSharedEvent
		if err := json.Unmarshal([]byte(evt.Data), &payload); err != nil {
			t.Fatalf("unmarshal event data %q: %v", evt.Data, err)
		}
		return payload
	case <-time.After(5 * time.Second):
		t.Fatal("no artifact_shared event")
		return artifactSharedEvent{}
	}
}

func assertNoArtifactEvent(t *testing.T, events <-chan UserNotification) {
	t.Helper()
	select {
	case evt := <-events:
		t.Errorf("unexpected event %+v", evt)
	case <-time.After(150 * time.Millisecond):
	}
}

func drainArtifactEvents(events <-chan UserNotification) []artifactSharedEvent {
	var got []artifactSharedEvent
	for {
		select {
		case evt := <-events:
			var payload artifactSharedEvent
			_ = json.Unmarshal([]byte(evt.Data), &payload)
			got = append(got, payload)
		case <-time.After(150 * time.Millisecond):
			return got
		}
	}
}

func TestArtifactShare_ANewLinkIsInviteOnlyAndReportsItsGeneralAccess(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")

	if share.GeneralAccess != store.GeneralAccessInvited || share.RevocationID != artifactShareRevocationID(share.ID) || len(share.RevocationID) != 64 {
		t.Errorf("created share = %+v, want invited access and its revocation id", share)
	}
	if got := f.status(share.ID, shareEve); got != http.StatusNotFound {
		t.Errorf("signed-in non-invitee on an invite-only link = %d, want 404", got)
	}
	read := f.do("GET", "/api/v1/artifactShares/"+share.ID, "", shareAlice)
	if read.Code != http.StatusOK || decodeArtifactShare(t, read).RevocationID != share.RevocationID {
		t.Errorf("owner read = %d %s, want 200 with the same revocation id", read.Code, read.Body)
	}
}

func TestArtifactShare_AnInviteeOpensAnInviteOnlyLink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	f.addUser(share.ID, "Bob@Example.com")

	if got := f.status(share.ID, shareBob); got != http.StatusOK {
		t.Errorf("invitee = %d, want 200", got)
	}
	if got := f.status(share.ID, shareEve); got != http.StatusNotFound {
		t.Errorf("non-invitee = %d, want 404", got)
	}
}

func TestArtifactShare_InvitingSomeoneKeepsAnOrganizationLinkOpenToEveryone(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)
	if share.GeneralAccess != store.GeneralAccessOrganization {
		t.Fatalf("generalAccess = %q, want organization", share.GeneralAccess)
	}
	f.addUser(share.ID, shareBob)

	for _, caller := range []string{shareBob, shareEve} {
		if got := f.status(share.ID, caller); got != http.StatusOK {
			t.Errorf("%s on an organization link after an invite = %d, want 200", caller, got)
		}
	}
}

func TestArtifactShare_GeneralAccessChangesBothWaysAndRejectsOtherValues(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	url := "/api/v1/artifactShares/" + share.ID

	opened := decodeArtifactShare(t, f.do("PATCH", url, `{"generalAccess":"organization"}`, shareAlice))
	if opened.GeneralAccess != store.GeneralAccessOrganization || f.status(share.ID, shareEve) != http.StatusOK {
		t.Errorf("after opening: %+v, eve = %d", opened, f.status(share.ID, shareEve))
	}
	closed := decodeArtifactShare(t, f.do("PATCH", url, `{"generalAccess":"invited"}`, shareAlice))
	if closed.GeneralAccess != store.GeneralAccessInvited || f.status(share.ID, shareEve) != http.StatusNotFound {
		t.Errorf("after closing: %+v, eve = %d", closed, f.status(share.ID, shareEve))
	}
	if rec := f.do("PATCH", url, `{"generalAccess":"everyone"}`, shareAlice); rec.Code != http.StatusBadRequest {
		t.Errorf("patch with an invalid generalAccess = %d, want 400", rec.Code)
	}
	if got := decodeArtifactShare(t, f.do("PATCH", url, `{"title":"x"}`, shareAlice)).GeneralAccess; got != store.GeneralAccessInvited {
		t.Errorf("generalAccess after an unrelated patch = %q, want invited", got)
	}
}

func TestArtifactShare_CreateRejectsAnInvalidGeneralAccess(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>v0</h1>", "text/html")

	rec := f.do("POST", "/api/v1/artifactShares", `{"sessionId":"`+sessionID+`","filename":"report.html","generalAccess":"public"}`, shareAlice)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "generalAccess") {
		t.Errorf("create with an invalid generalAccess = %d %s, want 400 naming generalAccess", rec.Code, rec.Body)
	}
}

func TestArtifactShare_RemovingAnInviteeTellsOnlyThatPersonTheLinkIsRevoked(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	f.addUser(share.ID, shareBob)
	f.addUser(share.ID, shareEve)
	bobEvents, eveEvents, ownerEvents := f.events(shareBob), f.events(shareEve), f.events(shareAlice)

	if rec := f.do("DELETE", "/api/v1/artifactShares/"+share.ID+"/users", `{"userEmails":["BOB@example.com","`+shareAlice+`"]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body)
	}

	want := artifactSharedEvent{ShareID: share.ID, RevocationID: share.RevocationID, Reason: shareReasonRevoked}
	if got := nextArtifactEvent(t, bobEvents); got != want {
		t.Errorf("bob's event = %+v, want %+v", got, want)
	}
	assertNoArtifactEvent(t, eveEvents)
	assertNoArtifactEvent(t, ownerEvents)
}

func TestArtifactShare_NarrowingToInvitedBroadcastsTheRevocationToEveryone(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)
	all := f.events(shareRevocationsKey)

	f.do("PATCH", "/api/v1/artifactShares/"+share.ID, `{"title":"renamed"}`, shareAlice)
	assertNoArtifactEvent(t, all)
	f.do("PATCH", "/api/v1/artifactShares/"+share.ID, `{"generalAccess":"invited"}`, shareAlice)

	if got, want := nextArtifactEvent(t, all), (artifactSharedEvent{RevocationID: share.RevocationID, Reason: shareReasonRevoked}); got != want {
		t.Errorf("broadcast = %+v, want %+v", got, want)
	}
}

func TestArtifactShare_OnlyChangesThatNarrowAnOrganizationLinkBroadcast(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	all := f.events(shareRevocationsKey)

	f.do("PATCH", "/api/v1/artifactShares/"+share.ID, `{"generalAccess":"organization"}`, shareAlice)
	if got := drainArtifactEvents(all); len(got) != 0 {
		t.Errorf("opening the link broadcast %+v, want nothing", got)
	}
	f.do("PATCH", "/api/v1/artifactShares/"+share.ID, `{"allowedDomains":["example.com"]}`, shareAlice)
	other, _ := f.share("")
	f.do("PATCH", "/api/v1/artifactShares/"+other.ID, `{"generalAccess":"invited","allowedDomains":["example.com"]}`, shareAlice)

	got := drainArtifactEvents(all)
	if want := []artifactSharedEvent{{RevocationID: share.RevocationID, Reason: shareReasonRevoked}}; !slices.Equal(got, want) {
		t.Errorf("broadcasts = %+v, want only the domain change on the organization-wide link: %+v", got, want)
	}
}

func TestArtifactShare_DeletingALinkTellsItsInviteesAndBroadcastsWhenOrganizationWide(t *testing.T) {
	tests := []struct {
		name          string
		extra         string
		wantBroadcast bool
	}{
		{name: "invite-only", extra: ""},
		{name: "organization-wide", extra: orgWide, wantBroadcast: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, _ := f.share(tt.extra)
			f.addUser(share.ID, shareBob)
			bobEvents, all := f.events(shareBob), f.events(shareRevocationsKey)

			if rec := f.do("DELETE", "/api/v1/artifactShares/"+share.ID, "", shareAlice); rec.Code != http.StatusNoContent {
				t.Fatalf("delete = %d", rec.Code)
			}

			want := artifactSharedEvent{ShareID: share.ID, RevocationID: share.RevocationID, Reason: shareReasonRevoked}
			if got := nextArtifactEvent(t, bobEvents); got != want {
				t.Errorf("invitee event = %+v, want %+v", got, want)
			}
			if tt.wantBroadcast {
				if got := nextArtifactEvent(t, all); got.RevocationID != share.RevocationID || got.Reason != shareReasonRevoked || got.ShareID != "" {
					t.Errorf("broadcast = %+v, want only the revocation id and reason", got)
				}
			} else {
				assertNoArtifactEvent(t, all)
			}
		})
	}
}

const (
	artifactSharesURL = "/api/v1/artifactShares"
	secretOwnerUser   = "TOPSECRET"
)

func (f *artifactShareFixture) doAs(method, target, body, userID, email string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	subject := auth.NewTestSubject(auth.SubjectFields{UserID: userID, Email: email, Authenticated: true})
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req.WithContext(auth.ContextWithSubject(req.Context(), subject)))
	return rec
}

func (f *artifactShareFixture) shareFile(caller, filename, body, extra string) (ArtifactShareResponse, string) {
	f.t.Helper()
	sessionID := idgen.New()
	f.saveAs(caller, sessionID, filename, body, "text/html")
	rec := f.do("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"`+filename+`"`+extra+`}`, caller)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create share of %s by %s: %d %s", filename, caller, rec.Code, rec.Body)
	}
	return decodeArtifactShare(f.t, rec), sessionID
}

func (f *artifactShareFixture) ownList(caller, query string) []ArtifactShareResponse {
	f.t.Helper()
	return f.ownListPage(caller, query).Data
}

func (f *artifactShareFixture) ownListPage(caller, query string) PaginatedResponse[ArtifactShareResponse] {
	f.t.Helper()
	rec := f.do("GET", artifactSharesURL+query, "", caller)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("list as %s = %d %s", caller, rec.Code, rec.Body)
	}
	var resp PaginatedResponse[ArtifactShareResponse]
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		f.t.Fatalf("decode list: %v (%s)", err, rec.Body)
	}
	return resp
}

func (f *artifactShareFixture) get(shareID, caller string) ArtifactShareResponse {
	f.t.Helper()
	rec := f.do("GET", artifactSharesURL+"/"+shareID, "", caller)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("get %s as %s = %d %s", shareID, caller, rec.Code, rec.Body)
	}
	return decodeArtifactShare(f.t, rec)
}

func (f *artifactShareFixture) patch(shareID, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do("PATCH", artifactSharesURL+"/"+shareID, body, shareAlice)
}

func (f *artifactShareFixture) content(shareID, caller string) *httptest.ResponseRecorder {
	f.t.Helper()
	return f.do("GET", artifactSharesURL+"/"+shareID+"/content", "", caller)
}

func shareIDs(shares []ArtifactShareResponse) []string {
	ids := make([]string, 0, len(shares))
	for _, s := range shares {
		ids = append(ids, s.ID)
	}
	slices.Sort(ids)
	return ids
}

func TestArtifactShare_AnAnonymousCallerIsRefusedWithTheSame404(t *testing.T) {
	tests := []struct {
		name  string
		extra string
	}{
		{name: "organization-wide with no allowed domains", extra: orgWide},
		{name: "invite-only", extra: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, _ := f.share(tt.extra)
			missing := f.do("GET", artifactSharesURL+"/"+generateShareID(), "", "")

			for _, suffix := range []string{"", "/content"} {
				rec := f.do("GET", artifactSharesURL+"/"+share.ID+suffix, "", "")
				if rec.Code != http.StatusNotFound || errorMessage(t, rec) != errorMessage(t, missing) {
					t.Errorf("anonymous GET %q = %d %s, want the unknown-share 404 %s", suffix, rec.Code, rec.Body, missing.Body)
				}
				if strings.Contains(rec.Body.String(), "<h1>") {
					t.Errorf("anonymous GET %q leaked the artifact: %s", suffix, rec.Body)
				}
			}
			if got := f.status(share.ID, shareAlice); got != http.StatusOK {
				t.Errorf("owner after the anonymous attempts = %d, want 200", got)
			}
		})
	}
}

func TestArtifactShare_OwnerListHoldsOnlyTheCallersLiveLinksAndHonoursFilters(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	reportShare, reportSession := f.shareFile(shareAlice, "report.html", "<h1>r</h1>", "")
	notesShare, _ := f.shareFile(shareAlice, "notes.html", "<h1>n</h1>", "")
	bobShare, _ := f.shareFile(shareBob, "bobs.html", "<h1>b</h1>", "")
	doomed, _ := f.shareFile(shareAlice, "doomed.html", "<h1>d</h1>", "")
	if rec := f.do("DELETE", artifactSharesURL+"/"+doomed.ID, "", shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}

	tests := []struct {
		name   string
		caller string
		query  string
		want   []string
	}{
		{name: "alice sees her two live links", caller: shareAlice, want: []string{reportShare.ID, notesShare.ID}},
		{name: "bob sees only his", caller: shareBob, want: []string{bobShare.ID}},
		{name: "a caller with no links sees none", caller: shareEve, want: []string{}},
		{name: "session filter", caller: shareAlice, query: "?sessionId=" + reportSession, want: []string{reportShare.ID}},
		{name: "filename filter", caller: shareAlice, query: "?filename=notes.html", want: []string{notesShare.ID}},
		{name: "filter on another user's filename", caller: shareAlice, query: "?filename=bobs.html", want: []string{}},
		{name: "session and filename that do not match", caller: shareAlice, query: "?sessionId=" + reportSession + "&filename=notes.html", want: []string{}},
		{name: "deleted file filter", caller: shareAlice, query: "?filename=doomed.html", want: []string{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			page := f.ownListPage(tt.caller, tt.query)
			got := shareIDs(page.Data)
			want := slices.Clone(tt.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("list = %v, want %v", got, want)
			}
			if page.Meta.Pagination.Count != len(want) {
				t.Errorf("count = %d, want %d", page.Meta.Pagination.Count, len(want))
			}
		})
	}
}

func TestArtifactShare_OwnerOnlyRoutesRefuseAViewerAndChangeNothing(t *testing.T) {
	tests := []struct {
		name  string
		extra string
		setup func(f *artifactShareFixture, shareID string)
	}{
		{name: "invitee of an invite-only link", setup: func(f *artifactShareFixture, id string) { f.addUser(id, shareBob) }},
		{name: "viewer of an organization-wide link", extra: orgWide + `,"allowedDomains":["example.com"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, _ := f.share(tt.extra + `,"title":"original"`)
			if tt.setup != nil {
				tt.setup(f, share.ID)
			}
			usersBefore := f.do("GET", artifactSharesURL+"/"+share.ID+"/users", "", shareAlice).Body.String()
			if got := f.status(share.ID, shareBob); got != http.StatusOK {
				t.Fatalf("bob cannot view the link he is meant to view: %d", got)
			}
			url := artifactSharesURL + "/" + share.ID

			for _, rt := range []struct{ method, suffix, body string }{
				{"PATCH", "", `{"title":"hijacked","generalAccess":"organization","allowedDomains":[],"followLatest":false}`},
				{"DELETE", "", ""},
				{"GET", "/users", ""},
				{"POST", "/users", `{"shares":[{"userEmail":"eve@other.com"}]}`},
				{"DELETE", "/users", `{"userEmails":["bob@example.com"]}`},
			} {
				if rec := f.do(rt.method, url+rt.suffix, rt.body, shareBob); rec.Code != http.StatusNotFound {
					t.Errorf("%s %q by bob = %d %s, want 404", rt.method, rt.suffix, rec.Code, rec.Body)
				}
			}

			after := f.get(share.ID, shareAlice)
			if after.Title != "original" || after.GeneralAccess != share.GeneralAccess || !after.FollowLatest ||
				!slices.Equal(after.AllowedDomains, share.AllowedDomains) || after.UpdatedAt != share.UpdatedAt {
				t.Errorf("link changed by a viewer: before %+v after %+v", share, after)
			}
			if usersAfter := f.do("GET", artifactSharesURL+"/"+share.ID+"/users", "", shareAlice).Body.String(); usersAfter != usersBefore {
				t.Errorf("invitees changed by a viewer: before %s after %s", usersBefore, usersAfter)
			}
			if got := f.status(share.ID, shareBob); got != http.StatusOK {
				t.Errorf("bob after his refused attempts = %d, want 200", got)
			}
		})
	}
}

func TestArtifactShare_CreateValidation(t *testing.T) {
	validSession := idgen.New()
	tests := []struct {
		name      string
		body      string
		want      int
		wantField string
	}{
		{name: "session id that is not a uuid", body: `{"sessionId":"not-a-uuid","filename":"report.html"}`, want: http.StatusBadRequest, wantField: "sessionId"},
		{name: "missing session id", body: `{"filename":"report.html"}`, want: http.StatusBadRequest, wantField: "sessionId"},
		{name: "filename with a slash", body: `{"sessionId":"` + validSession + `","filename":"a/report.html"}`, want: http.StatusBadRequest, wantField: "filename"},
		{name: "filename that climbs", body: `{"sessionId":"` + validSession + `","filename":"../report.html"}`, want: http.StatusBadRequest, wantField: "filename"},
		{name: "missing filename", body: `{"sessionId":"` + validSession + `"}`, want: http.StatusBadRequest, wantField: "filename"},
		{name: "negative version", body: `{"sessionId":"` + validSession + `","filename":"report.html","version":-1}`, want: http.StatusBadRequest, wantField: "version"},
		{name: "domain with a space", body: `{"sessionId":"` + validSession + `","filename":"report.html","allowedDomains":["not a domain"]}`, want: http.StatusBadRequest, wantField: "allowedDomains"},
		{name: "domain with no dot", body: `{"sessionId":"` + validSession + `","filename":"report.html","allowedDomains":["localhost"]}`, want: http.StatusBadRequest, wantField: "allowedDomains"},
		{name: "invalid general access", body: `{"sessionId":"` + validSession + `","filename":"report.html","generalAccess":"public"}`, want: http.StatusBadRequest, wantField: "generalAccess"},
		{name: "malformed json", body: `{"sessionId":`, want: http.StatusBadRequest},
		{name: "file that does not exist", body: `{"sessionId":"` + validSession + `","filename":"missing.html"}`, want: http.StatusNotFound},
		{name: "version that does not exist", body: `{"sessionId":"` + validSession + `","filename":"report.html","version":7}`, want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			f.save(validSession, "report.html", "<h1>v0</h1>", "text/html")

			rec := f.do("POST", artifactSharesURL, tt.body, shareAlice)

			if rec.Code != tt.want {
				t.Fatalf("create = %d %s, want %d", rec.Code, rec.Body, tt.want)
			}
			if tt.wantField != "" && !strings.Contains(rec.Body.String(), `"`+tt.wantField+`"`) {
				t.Errorf("body %s does not name %q", rec.Body, tt.wantField)
			}
			if got := f.ownList(shareAlice, ""); len(got) != 0 {
				t.Errorf("a refused create left links behind: %+v", got)
			}
		})
	}
}

func TestArtifactShare_CreateIsIdempotentPerFile(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>v0</h1>", "text/html")
	body := `{"sessionId":"` + sessionID + `","filename":"report.html"}`

	first := f.do("POST", artifactSharesURL, body, shareAlice)
	second := f.do("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"report.html","generalAccess":"organization","title":"other"}`, shareAlice)

	if first.Code != http.StatusCreated || second.Code != http.StatusOK {
		t.Fatalf("statuses = %d, %d; want 201 then 200", first.Code, second.Code)
	}
	a, b := decodeArtifactShare(t, first), decodeArtifactShare(t, second)
	if a.ID != b.ID || a.RevocationID != b.RevocationID {
		t.Errorf("second create returned %+v, want the first link %+v", b, a)
	}
	if b.GeneralAccess != store.GeneralAccessInvited || b.Title != "" {
		t.Errorf("second create = %+v, want the existing link unchanged", b)
	}
	if got := f.get(a.ID, shareAlice).GeneralAccess; got != store.GeneralAccessInvited {
		t.Errorf("stored general access = %q, want invited", got)
	}
	if got := f.ownList(shareAlice, ""); len(got) != 1 || got[0].ID != a.ID {
		t.Errorf("owner list = %+v, want only %s", got, a.ID)
	}
	if rec := f.do("DELETE", artifactSharesURL+"/"+a.ID, "", shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	third := f.do("POST", artifactSharesURL, body, shareAlice)
	if third.Code != http.StatusCreated || decodeArtifactShare(t, third).ID == a.ID {
		t.Errorf("create after delete = %d %s, want a new link", third.Code, third.Body)
	}
}

func TestArtifactShare_AFollowingLinkServesNewVersionsAndAPinnedOneDoesNot(t *testing.T) {
	tests := []struct {
		name           string
		extra          string
		wantFollow     bool
		wantContent    string
		wantRevisionV0 string
		wantRevisionV1 string
	}{
		{name: "following the latest", extra: orgWide, wantFollow: true, wantContent: "<h1>v1</h1>", wantRevisionV0: "0", wantRevisionV1: "1"},
		{name: "pinned to version 0", extra: orgWide + `,"version":0`, wantContent: "<h1>v0</h1>", wantRevisionV0: "0", wantRevisionV1: "0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, sessionID := f.share(tt.extra)
			if share.FollowLatest != tt.wantFollow {
				t.Fatalf("followLatest = %v, want %v", share.FollowLatest, tt.wantFollow)
			}
			if got := f.get(share.ID, shareBob).Revision; got != tt.wantRevisionV0 {
				t.Errorf("revision before the new version = %q, want %q", got, tt.wantRevisionV0)
			}
			if got := f.content(share.ID, shareBob).Body.String(); got != "<h1>v0</h1>" {
				t.Errorf("content before the new version = %q", got)
			}

			f.save(sessionID, "report.html", "<h1>v1</h1>", "text/html")

			if got := f.content(share.ID, shareBob).Body.String(); got != tt.wantContent {
				t.Errorf("content after a new version = %q, want %q", got, tt.wantContent)
			}
			if got := f.get(share.ID, shareBob).Revision; got != tt.wantRevisionV1 {
				t.Errorf("revision after a new version = %q, want %q", got, tt.wantRevisionV1)
			}
		})
	}
}

func TestArtifactShare_FollowLatestPatchPinsKeepsThePinAndFollowsAgain(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	f.save(sessionID, "report.html", "<h1>v1</h1>", "text/html")

	pinned := decodeArtifactShare(t, f.patch(share.ID, `{"followLatest":false}`))
	if pinned.FollowLatest || pinned.Version == nil || *pinned.Version != 1 {
		t.Fatalf("unfollow = %+v, want pinned to version 1", pinned)
	}
	f.save(sessionID, "report.html", "<h1>v2</h1>", "text/html")

	again := decodeArtifactShare(t, f.patch(share.ID, `{"followLatest":false}`))
	if again.FollowLatest || again.Version == nil || *again.Version != 1 {
		t.Errorf("second unfollow = %+v, want the pin to stay on version 1", again)
	}
	if got := f.content(share.ID, shareBob).Body.String(); got != "<h1>v1</h1>" {
		t.Errorf("pinned content = %q, want v1", got)
	}
	if got := f.get(share.ID, shareBob).Revision; got != "1" {
		t.Errorf("pinned revision = %q, want 1", got)
	}

	followed := decodeArtifactShare(t, f.patch(share.ID, `{"followLatest":true}`))
	if !followed.FollowLatest || followed.Version != nil {
		t.Errorf("follow again = %+v, want following with no pin", followed)
	}
	if got := f.content(share.ID, shareBob).Body.String(); got != "<h1>v2</h1>" {
		t.Errorf("content after following again = %q, want v2", got)
	}
}

func TestArtifactShare_UnfollowLeavesAnEarlierPinAloneEvenWhenNewerVersionsExist(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide + `,"version":0`)
	f.save(sessionID, "report.html", "<h1>v1</h1>", "text/html")

	rec := f.patch(share.ID, `{"followLatest":false}`)

	got := decodeArtifactShare(t, rec)
	if rec.Code != http.StatusOK || got.Version == nil || *got.Version != 0 || got.FollowLatest {
		t.Errorf("unfollow of a link pinned to 0 = %d %+v, want the pin to stay at 0", rec.Code, got)
	}
}

func TestArtifactShare_UnfollowWithNoVersionsIs404AndStoresNoPin(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	if err := f.artSvc.Inner.Delete(t.Context(), f.artSvc.Resolve("", shareAlice, sessionID, "report.html")); err != nil {
		t.Fatalf("delete artifact: %v", err)
	}

	rec := f.patch(share.ID, `{"followLatest":false}`)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("unfollow with no versions = %d %s, want 404", rec.Code, rec.Body)
	}
	after := f.get(share.ID, shareAlice)
	if !after.FollowLatest || after.Version != nil {
		t.Errorf("link after the refused unfollow = %+v, want still following latest with no stored version", after)
	}
	var stored *int
	if err := f.db.QueryRowContext(t.Context(), `SELECT artifact_version FROM artifact_share_links WHERE share_id = ?`, share.ID).Scan(&stored); err != nil {
		t.Fatalf("read stored version: %v", err)
	}
	if stored != nil {
		t.Errorf("stored artifact_version = %d, want NULL", *stored)
	}
}

func TestArtifactShare_PatchOnlyChangesTheFieldsItNames(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide + `,"allowedDomains":["example.com"],"title":"first"`)
	id := share.ID

	titled := decodeArtifactShare(t, f.patch(id, `{"title":"second"}`))
	if titled.Title != "second" || titled.GeneralAccess != store.GeneralAccessOrganization || !slices.Equal(titled.AllowedDomains, []string{"example.com"}) || !titled.FollowLatest {
		t.Errorf("after a title patch = %+v, want only the title changed", titled)
	}

	closed := decodeArtifactShare(t, f.patch(id, `{"generalAccess":"invited"}`))
	if closed.GeneralAccess != store.GeneralAccessInvited || closed.Title != "second" || !slices.Equal(closed.AllowedDomains, []string{"example.com"}) {
		t.Errorf("after a generalAccess patch = %+v, want only generalAccess changed", closed)
	}

	retitled := decodeArtifactShare(t, f.patch(id, `{"title":"third"}`))
	if retitled.GeneralAccess != store.GeneralAccessInvited || retitled.Title != "third" {
		t.Errorf("after a second title patch = %+v, want generalAccess to stay invited", retitled)
	}

	cleared := decodeArtifactShare(t, f.patch(id, `{"allowedDomains":[],"title":""}`))
	if len(cleared.AllowedDomains) != 0 || cleared.Title != "" || cleared.GeneralAccess != store.GeneralAccessInvited {
		t.Errorf("after clearing = %+v, want no domains and no title with generalAccess untouched", cleared)
	}

	if rec := f.patch(id, `{}`); rec.Code != http.StatusOK {
		t.Errorf("empty patch = %d, want 200", rec.Code)
	}
}

func TestArtifactShare_ContentIsAnInertDownload(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)

	rec := f.content(share.ID, shareBob)

	if rec.Code != http.StatusOK || rec.Body.String() != "<h1>v0</h1>" {
		t.Fatalf("content = %d %q", rec.Code, rec.Body)
	}
	h := rec.Header()
	if got := h.Get("Content-Length"); got != strconv.Itoa(len("<h1>v0</h1>")) {
		t.Errorf("Content-Length = %q, want the body length", got)
	}
	if got := h.Get("Content-Security-Policy"); got != "default-src 'none'; sandbox" {
		t.Errorf("Content-Security-Policy = %q", got)
	}
	if got := h.Get("Cache-Control"); got != "private, no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := h.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}
	if got := h.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") || !strings.Contains(got, "report.html") {
		t.Errorf("Content-Disposition = %q, want an attachment named report.html", got)
	}
}

func TestArtifactShare_ViewersGetTheRawSourceAndNeverTheOwnersOtherFiles(t *testing.T) {
	tests := []struct {
		name   string
		secret string
	}{
		{name: "session file", secret: "secret.txt"},
		{name: "user-scoped file", secret: "user:secret.txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			sessionID := idgen.New()
			f.save(sessionID, tt.secret, secretOwnerUser, "text/plain")
			page := "A «artifact_content:" + tt.secret + "» B «««template_liquid: data=" + `"` + tt.secret + `"
v={{ x }}»»»`
			f.save(sessionID, "dash.html", page, "text/html")
			share := decodeArtifactShare(t, f.do("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"dash.html"`+orgWide+`}`, shareAlice))

			rec := f.content(share.ID, shareBob)

			if rec.Code != http.StatusOK {
				t.Fatalf("content = %d %s", rec.Code, rec.Body)
			}
			if body := rec.Body.String(); body != page || strings.Contains(body, secretOwnerUser) {
				t.Errorf("viewer body = %q, want the unresolved source %q", body, page)
			}
			if !strings.Contains(rec.Body.String(), "«artifact_content:"+tt.secret+"»") {
				t.Errorf("the embed directive was resolved or stripped: %q", rec.Body)
			}
		})
	}
}

func newArtifactShareAdapter(t *testing.T, enabled bool) (*HTTPSSEAdapter, *entrypoint.GatewayCore) {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })

	adapter := NewHTTPSSEAdapter()
	core := entrypoint.NewGatewayCore(adapter, map[string]any{
		"namespace":             "test-ns",
		"session_secret_key":    "test-secret",
		"gateway_id":            "test-gw",
		"fastapi_host":          "127.0.0.1",
		"fastapi_port":          0,
		"default_user_identity": "sam_dev_user",
		"session_service":       map[string]any{"type": "sql", "database_url": testDBURL(t, "artifactshare")},
	})
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: features.KeyArtifactSharing, Name: "artifact sharing", Default: enabled})
	core.SetServices(runtime.NewRuntime(brk, nil,
		runtime.WithLogger(slog.Default()), runtime.WithArtifacts(newTestArtSvc()), runtime.WithFeatureRegistry(reg)).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = core.Store().Close() })
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	return adapter, core
}

func TestArtifactShare_TheRealAdapterMountsTheRoutesOnlyWhenTheFlagIsOn(t *testing.T) {
	tests := []struct {
		name    string
		enabled bool
		want    int
	}{
		{name: "flag on", enabled: true, want: http.StatusOK},
		{name: "flag off", enabled: false, want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			adapter, _ := newArtifactShareAdapter(t, tt.enabled)
			for _, target := range []string{artifactSharesURL, artifactSharesURL + "/sharedWithMe"} {
				req := httptest.NewRequest(http.MethodGet, target, nil)
				req.Header.Set("X-SAM-User-ID", shareAlice)
				rec := httptest.NewRecorder()

				adapter.Handler().ServeHTTP(rec, req)

				if rec.Code != tt.want {
					t.Errorf("GET %s = %d %s, want %d", target, rec.Code, rec.Body, tt.want)
				}
			}
		})
	}
}

func TestArtifactShare_EachGrantAndEachRemovalIsAudited(t *testing.T) {
	audit := &recordingShareAudit{}
	snapshot := func() ([]coreauth.ShareGrantEvent, []coreauth.ShareRevokeEvent) {
		return slices.Clone(audit.grants), slices.Clone(audit.revocations)
	}
	f := setupArtifactShareTestWith(t, true, runtime.WithAuditLogger(audit))
	share, _ := f.share("")
	url := artifactSharesURL + "/" + share.ID + "/users"

	grant := `{"shares":[{"userEmail":"Bob@Example.com"},{"userEmail":"eve@other.com"}]}`
	if rec := f.do("POST", url, grant, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("grant = %d %s", rec.Code, rec.Body)
	}
	grants, revokes := snapshot()
	if len(grants) != 2 || len(revokes) != 0 {
		t.Fatalf("after granting two people: %d grants %d revokes, want 2 and 0", len(grants), len(revokes))
	}
	var granted []string
	for _, g := range grants {
		if g.Actor != shareAlice || g.ResourceType != store.ResourceTypeArtifactShare || g.ResourceID != share.ID || g.AccessLevel == "" {
			t.Errorf("grant event = %+v, want actor alice on share %s", g, share.ID)
		}
		granted = append(granted, g.RecipientEmail)
	}
	slices.Sort(granted)
	if !slices.Equal(granted, []string{shareBob, shareEve}) {
		t.Errorf("granted recipients = %v, want bob and eve normalized", granted)
	}

	if rec := f.do("POST", url, `{"shares":[{"userEmail":"bob@example.com"}]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("re-grant = %d", rec.Code)
	}
	if grants, _ = snapshot(); len(grants) != 2 {
		t.Errorf("re-granting an existing invitee logged %d grants in total, want still 2", len(grants))
	}

	if rec := f.do("DELETE", url, `{"userEmails":["BOB@example.com","carol@example.com"]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("remove = %d %s", rec.Code, rec.Body)
	}
	_, revokes = snapshot()
	if len(revokes) != 1 {
		t.Fatalf("revoke events = %+v, want one for the one person actually removed", revokes)
	}
	if r := revokes[0]; r.Actor != shareAlice || r.ResourceType != store.ResourceTypeArtifactShare || r.ResourceID != share.ID || !strings.EqualFold(r.RecipientEmail, shareBob) {
		t.Errorf("revoke event = %+v, want alice removing bob from %s", r, share.ID)
	}

	if rec := f.do("DELETE", url, `{"userEmails":["eve@other.com","bob@example.com"]}`, shareAlice); rec.Code != http.StatusNoContent {
		t.Fatalf("second remove = %d", rec.Code)
	}
	if _, revokes = snapshot(); len(revokes) != 2 || !strings.EqualFold(revokes[1].RecipientEmail, shareEve) {
		t.Errorf("revoke events = %+v, want a second one for eve only", revokes)
	}
}

func TestArtifactShare_RevokePushesGoOnlyToPeopleWhoLostAccessNeverTheOwner(t *testing.T) {
	const ownerUserID = "user-alice-0001"
	const carol = "carol@example.com"
	tests := []struct {
		name string
		act  func(f *artifactShareFixture, shareID string) int
	}{
		{name: "removing invitees", act: func(f *artifactShareFixture, id string) int {
			body := `{"userEmails":["` + shareAlice + `","` + shareBob + `","` + carol + `"]}`
			return f.doAs("DELETE", artifactSharesURL+"/"+id+"/users", body, ownerUserID, shareAlice).Code
		}},
		{name: "deleting the link", act: func(f *artifactShareFixture, id string) int {
			return f.doAs("DELETE", artifactSharesURL+"/"+id, "", ownerUserID, shareAlice).Code
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			sessionID := idgen.New()
			f.saveAs(ownerUserID, sessionID, "report.html", "<h1>v0</h1>", "text/html")
			created := f.doAs("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"report.html"}`, ownerUserID, shareAlice)
			if created.Code != http.StatusCreated {
				t.Fatalf("create = %d %s", created.Code, created.Body)
			}
			share := decodeArtifactShare(t, created)
			grant := `{"shares":[{"userEmail":"` + shareAlice + `"},{"userEmail":"` + shareBob + `"}]}`
			if rec := f.doAs("POST", artifactSharesURL+"/"+share.ID+"/users", grant, ownerUserID, shareAlice); rec.Code != http.StatusNoContent {
				t.Fatalf("grant = %d %s", rec.Code, rec.Body)
			}
			ownerEvents, bobEvents, carolEvents, ownerIDEvents := f.events(shareAlice), f.events(shareBob), f.events(carol), f.events(ownerUserID)

			if code := tt.act(f, share.ID); code != http.StatusNoContent {
				t.Fatalf("act = %d", code)
			}

			want := artifactSharedEvent{ShareID: share.ID, RevocationID: share.RevocationID, Reason: shareReasonRevoked}
			if got := nextArtifactEvent(t, bobEvents); got != want {
				t.Errorf("bob's event = %+v, want %+v", got, want)
			}
			assertNoArtifactEvent(t, ownerEvents)
			assertNoArtifactEvent(t, ownerIDEvents)
			assertNoArtifactEvent(t, carolEvents)
		})
	}
}

func TestArtifactShare_CreatingAnExistingLinkReturnsItUnchangedWithoutBroadcasting(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	all := f.events(shareRevocationsKey)

	for _, body := range []string{
		`{"sessionId":"` + sessionID + `","filename":"report.html"}`,
		`{"sessionId":"` + sessionID + `","filename":"report.html","generalAccess":"invited"}`,
		`{"sessionId":"` + sessionID + `","filename":"report.html","generalAccess":"organization","allowedDomains":["corp.example.com"],"title":"other"}`,
		`{"sessionId":"` + sessionID + `","filename":"report.html","version":0}`,
	} {
		rec := f.do("POST", artifactSharesURL, body, shareAlice)
		got := decodeArtifactShare(t, rec)
		if rec.Code != http.StatusOK || got.ID != share.ID || got.GeneralAccess != store.GeneralAccessOrganization || len(got.AllowedDomains) != 0 || got.Title != share.Title {
			t.Fatalf("create %s = %d %+v, want 200 with the existing link unchanged", body, rec.Code, got)
		}
	}
	stored := f.get(share.ID, shareAlice)
	if stored.GeneralAccess != store.GeneralAccessOrganization || len(stored.AllowedDomains) != 0 || !stored.FollowLatest {
		t.Errorf("stored link = %+v, want organization, following the latest version, with no domain restriction", stored)
	}
	if !stored.IsOwner || stored.SessionID != sessionID {
		t.Errorf("owner view = isOwner %v, sessionId %q; want true and %q", stored.IsOwner, stored.SessionID, sessionID)
	}
	if viewer := f.get(share.ID, shareBob); viewer.IsOwner || viewer.SessionID != "" {
		t.Errorf("viewer view = isOwner %v, sessionId %q; want false and no session", viewer.IsOwner, viewer.SessionID)
	}
	assertNoArtifactEvent(t, all)
	if code := f.status(share.ID, shareBob); code != http.StatusOK {
		t.Errorf("bob after repeat creates = %d, want 200", code)
	}
}

type unknownSizeService struct {
	artifact.Service
	size int64
}

func (u unknownSizeService) OpenReader(ctx context.Context, loc artifact.Locator, version *int) (io.ReadCloser, string, int64, error) {
	rc, mimeType, _, err := u.Service.OpenReader(ctx, loc, version)
	return rc, mimeType, u.size, err
}

func TestArtifactShare_ContentOfUnknownSizeIsSentWholeWithoutAContentLength(t *testing.T) {
	for _, size := range []int64{0, -1} {
		t.Run(strconv.FormatInt(size, 10), func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, _ := f.share(orgWide)
			f.artSvc.Inner = unknownSizeService{Service: f.artSvc.Inner, size: size}

			rec := f.content(share.ID, shareBob)

			if rec.Code != http.StatusOK || rec.Body.String() != "<h1>v0</h1>" {
				t.Fatalf("content = %d %q, want the whole body", rec.Code, rec.Body)
			}
			if got := rec.Header().Get("Content-Length"); got != "" {
				t.Errorf("Content-Length = %q, want none", got)
			}
		})
	}
}

func TestArtifactShare_InviteeChangesRejectAnEmptyListAndBadAddresses(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share("")
	for _, tt := range []struct {
		method, body, field string
	}{
		{method: "POST", body: `{"shares":[]}`, field: "shares"},
		{method: "POST", body: `{"shares":[{"userEmail":"not-an-address"}]}`, field: "shares[0].userEmail"},
		{method: "DELETE", body: `{"userEmails":[]}`, field: "userEmails"},
	} {
		rec := f.do(tt.method, artifactSharesURL+"/"+share.ID+"/users", tt.body, shareAlice)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"`+tt.field+`"`) {
			t.Errorf("%s /users %s = %d %s, want 400 naming %s", tt.method, tt.body, rec.Code, rec.Body, tt.field)
		}
	}
}

func TestArtifactShare_DeletingAChatRevokesEveryLinkInIt(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	first, sessionID := f.share(orgWide)
	f.save(sessionID, "other.html", "<p>other</p>", "text/html")
	second := f.createIn(sessionID, "other.html")
	elsewhere, _ := f.share("")
	sessions := store.NewSessionRepo(f.db)
	if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	chats := &sessionHandler{core: f.core, sessRepo: sessions, logger: slog.Default(), shareRevoker: f.shareH}

	if fail := chats.deleteSession(t.Context(), shareAlice, sessionID); fail != nil {
		t.Fatalf("delete session: %+v", fail)
	}

	if got, want := shareIDs(f.ownList(shareAlice, "")), []string{elsewhere.ID}; !slices.Equal(got, want) {
		t.Errorf("owner list = %v, want only %v; the chat's links %s and %s should be gone", got, want, first.ID, second.ID)
	}
}

type failingVersionsService struct {
	artifact.Service
}

func (failingVersionsService) ListVersions(context.Context, artifact.Locator) ([]int, error) {
	return nil, errors.New("storage unavailable")
}

func TestArtifactShare_AStorageErrorListingVersionsIs500AndChangesNothing(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	healthy := f.artSvc.Inner
	f.artSvc.Inner = failingVersionsService{Service: healthy}

	if rec := f.patch(share.ID, `{"followLatest":false}`); rec.Code != http.StatusInternalServerError {
		t.Errorf("unfollow = %d %s, want 500", rec.Code, rec.Body)
	}
	if rec := f.do("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"other.html"}`, shareAlice); rec.Code != http.StatusInternalServerError {
		t.Errorf("create = %d %s, want 500", rec.Code, rec.Body)
	}
	if got := f.get(share.ID, shareAlice); got.Revision != "-1" || !got.FollowLatest {
		t.Errorf("share during the outage = %+v, want following latest with an unknown revision", got)
	}
	if got := f.ownList(shareAlice, ""); len(got) != 1 || got[0].ID != share.ID {
		t.Errorf("owner list after the failed create = %+v, want only %s", got, share.ID)
	}

	f.artSvc.Inner = healthy
	if got := f.get(share.ID, shareAlice); !got.FollowLatest || got.Revision != "0" {
		t.Errorf("share after the outage = %+v, want following latest at revision 0", got)
	}
}

func TestArtifactShare_PatchRejectsAnInvalidAllowedDomainAndKeepsTheLink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)

	rec := f.patch(share.ID, `{"allowedDomains":["bad domain"]}`)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("patch = %d %s, want 400", rec.Code, rec.Body)
	}
	if got := f.get(share.ID, shareAlice); len(got.AllowedDomains) != 0 || got.GeneralAccess != store.GeneralAccessOrganization {
		t.Errorf("link after the rejected patch = %+v, want it unchanged", got)
	}
}

func (f *artifactShareFixture) artifacts() *artifactHandler {
	return &artifactHandler{core: f.core, artSvc: f.artSvc, allCache: newArtifactCache(30*time.Second, 200), logger: slog.Default(), shareRevoker: f.shareH}
}

func (f *artifactShareFixture) createIn(sessionID, filename string) ArtifactShareResponse {
	f.t.Helper()
	rec := f.do("POST", artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"`+filename+`"}`, shareAlice)
	if rec.Code != http.StatusCreated {
		f.t.Fatalf("create share of %s: %d %s", filename, rec.Code, rec.Body)
	}
	return decodeArtifactShare(f.t, rec)
}

func TestArtifactShare_DeletingTheArtifactRevokesItsLinkAndARecreatedFileIsNotShared(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	f.save(sessionID, "other.html", "<p>other</p>", "text/html")
	sibling := f.createIn(sessionID, "other.html")
	elsewhere, _ := f.share("")
	all := f.events(shareRevocationsKey)

	if fail := f.artifacts().removeArtifact(t.Context(), shareAlice, sessionID, "report.html"); fail != nil {
		t.Fatalf("delete artifact: %+v", fail)
	}

	if got, want := nextArtifactEvent(t, all), (artifactSharedEvent{RevocationID: share.RevocationID, Reason: shareReasonRevoked}); got != want {
		t.Errorf("broadcast = %+v, want %+v", got, want)
	}
	f.save(sessionID, "report.html", "<h1>unrelated draft</h1>", "text/html")
	if code := f.status(share.ID, shareBob); code != http.StatusNotFound {
		t.Errorf("bob after delete and recreate = %d, want 404", code)
	}
	if got, want := shareIDs(f.ownList(shareAlice, "")), shareIDs([]ArtifactShareResponse{sibling, elsewhere}); !slices.Equal(got, want) {
		t.Errorf("owner list = %v, want %v", got, want)
	}
	if again := f.createIn(sessionID, "report.html"); again.ID == share.ID || again.GeneralAccess != store.GeneralAccessInvited {
		t.Errorf("create after recreate = %+v, want a new invite-only link", again)
	}
}

func TestArtifactShare_DeletingTheSessionRevokesItsLinksButNotItsUserFiles(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	sessions := store.NewSessionRepo(f.db)
	if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	f.save(sessionID, "user:notes.md", "# notes", "text/markdown")
	userFile := f.createIn(sessionID, "user:notes.md")
	all := f.events(shareRevocationsKey)
	sh := &sessionHandler{core: f.core, sessRepo: sessions, logger: slog.Default(), shareRevoker: f.shareH}

	if fail := sh.deleteSession(t.Context(), shareAlice, sessionID); fail != nil {
		t.Fatalf("delete session: %+v", fail)
	}

	if got, want := nextArtifactEvent(t, all), (artifactSharedEvent{RevocationID: share.RevocationID, Reason: shareReasonRevoked}); got != want {
		t.Errorf("broadcast = %+v, want %+v", got, want)
	}
	if code := f.status(share.ID, shareBob); code != http.StatusNotFound {
		t.Errorf("bob after the session was deleted = %d, want 404", code)
	}
	if got := shareIDs(f.ownList(shareAlice, "")); !slices.Equal(got, []string{userFile.ID}) {
		t.Errorf("owner list = %v, want only the user file's link %s", got, userFile.ID)
	}
}

func TestArtifactShare_DeletingAUserFileFromAnotherSessionRevokesItsLink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "user:notes.md", "# notes", "text/markdown")
	f.createIn(sessionID, "user:notes.md")

	if fail := f.artifacts().removeArtifact(t.Context(), shareAlice, idgen.New(), "user:notes.md"); fail != nil {
		t.Fatalf("delete artifact: %+v", fail)
	}

	if got := f.ownList(shareAlice, ""); len(got) != 0 {
		t.Errorf("owner list = %+v, want no live links", got)
	}
}

func TestArtifactShare_ConcurrentCreatesForOneFileMakeOneLink(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>v0</h1>", "text/html")
	body := `{"sessionId":"` + sessionID + `","filename":"report.html"}`

	const callers = 8
	codes := make([]int, callers)
	ids := make([]string, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() {
			rec := f.do("POST", artifactSharesURL, body, shareAlice)
			codes[i] = rec.Code
			var resp ArtifactShareResponse
			_ = json.Unmarshal(rec.Body.Bytes(), &resp)
			ids[i] = resp.ID
		})
	}
	wg.Wait()

	created := 0
	for i, code := range codes {
		switch code {
		case http.StatusCreated:
			created++
		case http.StatusOK:
		default:
			t.Fatalf("caller %d got %d", i, code)
		}
		if ids[i] != ids[0] || ids[i] == "" {
			t.Errorf("caller %d got share %q, want every caller to get %q", i, ids[i], ids[0])
		}
	}
	if created != 1 {
		t.Errorf("%d callers got 201, want exactly one", created)
	}
	if page := f.ownListPage(shareAlice, ""); len(page.Data) != 1 || page.Meta.Pagination.Count != 1 {
		t.Errorf("owner list = %d links (count %d), want one", len(page.Data), page.Meta.Pagination.Count)
	}
}

func TestArtifactShare_TheRealAdapterRevokesLinksWhenTheFileOrTheChatIsDeleted(t *testing.T) {
	adapter, core := newArtifactShareAdapter(t, true)
	sessions := store.NewSessionRepo(core.Store())
	serve := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.Header.Set("X-SAM-User-ID", shareAlice)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		adapter.Handler().ServeHTTP(rec, req)
		return rec
	}
	tests := []struct {
		name   string
		delete func(sessionID string) string
	}{
		{name: "file", delete: func(sessionID string) string { return "/api/v1/artifacts/" + sessionID + "/report.html" }},
		{name: "chat", delete: func(sessionID string) string { return "/api/v1/sessions/" + sessionID }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sessionID := idgen.New()
			if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
				t.Fatalf("create session: %v", err)
			}
			if _, err := artifact.SaveWithMetadata(t.Context(), core.Services().Artifacts(), "", shareAlice, sessionID, "report.html", []byte("<h1>v0</h1>"), "text/html", artifact.MetadataOpts{}, slog.Default()); err != nil {
				t.Fatalf("save: %v", err)
			}
			rec := serve(http.MethodPost, artifactSharesURL, `{"sessionId":"`+sessionID+`","filename":"report.html"}`)
			if rec.Code != http.StatusCreated {
				t.Fatalf("create share = %d %s", rec.Code, rec.Body)
			}
			share := decodeArtifactShare(t, rec)

			if rec := serve(http.MethodDelete, tt.delete(sessionID), ""); rec.Code != http.StatusNoContent {
				t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
			}

			if links, err := store.NewArtifactShareLinkRepo(core.Store()).ListLive(t.Context(), shareAlice, store.LiveShareMatch{SessionID: sessionID}); err != nil || len(links) != 0 {
				t.Errorf("live links right after the delete = %d, %v; want none", len(links), err)
			}
			if rec := serve(http.MethodGet, artifactSharesURL+"/"+share.ID, ""); rec.Code != http.StatusNotFound {
				t.Errorf("share after the delete = %d %s, want 404", rec.Code, rec.Body)
			}
		})
	}
}

func TestArtifactShare_AChatDeletedWithItsProjectTakesItsLinksDown(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	projectID := idgen.New()
	sessions := store.NewSessionRepo(f.db)
	if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice, ProjectID: &projectID}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	f.save(sessionID, "user:notes.md", "# notes", "text/markdown")
	userFile := f.createIn(sessionID, "user:notes.md")
	f.addUser(share.ID, shareBob)
	f.addUser(userFile.ID, shareBob)
	all := f.events(shareRevocationsKey)

	if err := store.NewProjectRepo(f.db).SoftDeleteSessionsByProject(t.Context(), projectID, shareAlice); err != nil {
		t.Fatalf("cascade: %v", err)
	}

	if got := shareIDs(f.ownList(shareAlice, "")); !slices.Equal(got, []string{userFile.ID}) {
		t.Errorf("owner list before any read = %v, want only the user file's link %s", got, userFile.ID)
	}
	if got := f.sharedWithMe(shareBob); len(got) != 1 || got[0].ID != userFile.ID {
		t.Errorf("bob's shared-with-me before any read = %+v, want only the user file's link %s", got, userFile.ID)
	}
	for _, caller := range []string{shareBob, shareAlice} {
		if code := f.status(share.ID, caller); code != http.StatusNotFound {
			t.Errorf("%s after the project delete = %d, want 404", caller, code)
		}
		if rec := f.content(share.ID, caller); rec.Code != http.StatusNotFound {
			t.Errorf("%s content after the project delete = %d, want 404", caller, rec.Code)
		}
	}
	if got, want := nextArtifactEvent(t, all), (artifactSharedEvent{RevocationID: share.RevocationID, Reason: shareReasonRevoked}); got != want {
		t.Errorf("broadcast = %+v, want %+v", got, want)
	}
	if got := shareIDs(f.ownList(shareAlice, "")); !slices.Equal(got, []string{userFile.ID}) {
		t.Errorf("owner list = %v, want only the user file's link %s", got, userFile.ID)
	}
	if code := f.status(userFile.ID, shareAlice); code != http.StatusOK {
		t.Errorf("user file link = %d, want 200", code)
	}
}

func TestArtifactShare_ARevokeOutlivesTheRequestThatAskedForIt(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share("")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	if err := f.shareH.revokeForArtifact(ctx, artifact.Locator{AppName: "test-ns", UserID: shareAlice, SessionID: sessionID, Filename: "report.html"}); err != nil {
		t.Fatalf("revoke with a canceled request: %v", err)
	}

	if code := f.status(share.ID, shareAlice); code != http.StatusNotFound {
		t.Errorf("share after the revoke = %d, want 404", code)
	}
}

type failingShareRevoker struct{}

func (failingShareRevoker) revokeForArtifact(context.Context, artifact.Locator) error {
	return errors.New("database unavailable")
}

func (failingShareRevoker) revokeForSession(context.Context, string, string) error {
	return errors.New("database unavailable")
}

func TestArtifactShare_AFailedRevokeLeavesTheFileAndTheChatInPlace(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, sessionID := f.share(orgWide)
	sessions := store.NewSessionRepo(f.db)
	if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	files := f.artifacts()
	files.shareRevoker = failingShareRevoker{}
	chats := &sessionHandler{core: f.core, sessRepo: sessions, logger: slog.Default(), shareRevoker: failingShareRevoker{}}

	if fail := files.removeArtifact(t.Context(), shareAlice, sessionID, "report.html"); fail == nil || fail.status != http.StatusInternalServerError {
		t.Errorf("delete artifact = %+v, want a 500", fail)
	}
	if fail := chats.deleteSession(t.Context(), shareAlice, sessionID); fail == nil || fail.status != http.StatusInternalServerError {
		t.Errorf("delete session = %+v, want a 500", fail)
	}

	if rec := f.content(share.ID, shareBob); rec.Code != http.StatusOK || rec.Body.String() != "<h1>v0</h1>" {
		t.Errorf("content after the failed deletes = %d %q, want the file", rec.Code, rec.Body)
	}
	if sess, err := sessions.GetByID(t.Context(), sessionID); err != nil || sess == nil {
		t.Errorf("session after the failed delete = %+v, %v; want it live", sess, err)
	}
}

func TestArtifactShare_DeletingAUserFileLeavesAnotherUsersLinkToTheSameName(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	aliceSession, bobSession := idgen.New(), idgen.New()
	f.save(aliceSession, "user:notes.md", "# alice", "text/markdown")
	f.saveAs(shareBob, bobSession, "user:notes.md", "# bob", "text/markdown")
	alices := f.createIn(aliceSession, "user:notes.md")
	rec := f.do("POST", artifactSharesURL, `{"sessionId":"`+bobSession+`","filename":"user:notes.md"}`, shareBob)
	if rec.Code != http.StatusCreated {
		t.Fatalf("bob's share = %d %s", rec.Code, rec.Body)
	}
	bobs := decodeArtifactShare(t, rec)

	if fail := f.artifacts().removeArtifact(t.Context(), shareAlice, aliceSession, "user:notes.md"); fail != nil {
		t.Fatalf("delete artifact: %+v", fail)
	}

	if code := f.status(alices.ID, shareAlice); code != http.StatusNotFound {
		t.Errorf("alice's link = %d, want 404", code)
	}
	if code := f.status(bobs.ID, shareBob); code != http.StatusOK {
		t.Errorf("bob's link = %d, want 200", code)
	}
}

type brokenStreamService struct {
	artifact.Service
}

func (brokenStreamService) OpenReader(context.Context, artifact.Locator, *int) (io.ReadCloser, string, int64, error) {
	return io.NopCloser(io.MultiReader(strings.NewReader("<h1>"), iotest.ErrReader(errors.New("disk gone")))), "text/html", 0, nil
}

func TestArtifactShare_AStreamThatBreaksAbortsTheResponse(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)
	f.artSvc.Inner = brokenStreamService{Service: f.artSvc.Inner}

	defer func() {
		if r := recover(); r != http.ErrAbortHandler {
			t.Errorf("recovered %v, want http.ErrAbortHandler so the client sees a broken response", r)
		}
	}()
	f.content(share.ID, shareBob)
}

func (f *artifactShareFixture) hideTable(name string) func() {
	f.t.Helper()
	if _, err := f.db.ExecContext(f.t.Context(), "ALTER TABLE "+name+" RENAME TO "+name+"_hidden"); err != nil {
		f.t.Fatalf("hide %s: %v", name, err)
	}
	return func() {
		f.t.Helper()
		if _, err := f.db.ExecContext(f.t.Context(), "ALTER TABLE "+name+"_hidden RENAME TO "+name); err != nil {
			f.t.Fatalf("restore %s: %v", name, err)
		}
	}
}

func TestArtifactShare_AFailedChatLookupRefusesTheReadInsteadOfServingIt(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)
	defer f.hideTable("sessions")()

	for _, caller := range []string{shareBob, shareAlice} {
		if rec := f.content(share.ID, caller); rec.Code != http.StatusInternalServerError {
			t.Errorf("%s content with the chat lookup failing = %d %q, want 500", caller, rec.Code, rec.Body)
		}
	}
}

func TestArtifactShare_AViewerCheckThatFailsRefusesTheRead(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	share, _ := f.share(orgWide)
	defer f.hideTable("resource_access_shares")()

	if rec := f.content(share.ID, shareBob); rec.Code != http.StatusInternalServerError {
		t.Errorf("bob's content with the grants lookup failing = %d %q, want 500", rec.Code, rec.Body)
	}
}

func TestArtifactShare_TheRealRevokerFailsTheDeleteWhenItCannotRevoke(t *testing.T) {
	for _, table := range []string{"artifact_share_links", "resource_access_shares"} {
		t.Run(table, func(t *testing.T) {
			f := setupArtifactShareTest(t, true)
			share, sessionID := f.share(orgWide)
			f.save(sessionID, "other.html", "<p>other</p>", "text/html")
			sibling := f.createIn(sessionID, "other.html")
			sessions := store.NewSessionRepo(f.db)
			if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
				t.Fatalf("create session: %v", err)
			}
			chats := &sessionHandler{core: f.core, sessRepo: sessions, logger: slog.Default(), shareRevoker: f.shareH}
			restore := f.hideTable(table)

			fileFail := f.artifacts().removeArtifact(t.Context(), shareAlice, sessionID, "report.html")
			chatFail := chats.deleteSession(t.Context(), shareAlice, sessionID)
			restore()

			if fileFail == nil || fileFail.status != http.StatusInternalServerError {
				t.Errorf("delete artifact = %+v, want a 500", fileFail)
			}
			if chatFail == nil || chatFail.status != http.StatusInternalServerError {
				t.Errorf("delete session = %+v, want a 500", chatFail)
			}
			versions, err := f.artSvc.Inner.ListVersions(t.Context(), artifact.Locator{AppName: "test-ns", UserID: shareAlice, SessionID: sessionID, Filename: "report.html"})
			if err != nil || len(versions) == 0 {
				t.Errorf("file after the failed delete: versions %v, %v; want it kept", versions, err)
			}
			if sess, err := sessions.GetByID(t.Context(), sessionID); err != nil || sess == nil {
				t.Errorf("session after the failed delete = %+v, %v; want it live", sess, err)
			}
			if got, want := shareIDs(f.ownList(shareAlice, "")), shareIDs([]ArtifactShareResponse{share, sibling}); !slices.Equal(got, want) {
				t.Errorf("owner list after the failed delete = %v, want both links still live %v", got, want)
			}
		})
	}
}

type failingOpenService struct {
	artifact.Service
}

func (failingOpenService) OpenReader(context.Context, artifact.Locator, *int) (io.ReadCloser, string, int64, error) {
	return nil, "", 0, errors.New("storage unavailable")
}

func TestArtifactShare_ContentOfAMissingOrUnreadableFile(t *testing.T) {
	t.Run("deleted outside the gateway", func(t *testing.T) {
		f := setupArtifactShareTest(t, true)
		share, sessionID := f.share(orgWide)
		if err := f.artSvc.Inner.Delete(t.Context(), artifact.Locator{AppName: "test-ns", UserID: shareAlice, SessionID: sessionID, Filename: "report.html"}); err != nil {
			t.Fatalf("delete: %v", err)
		}
		for _, caller := range []string{shareBob, shareAlice} {
			if rec := f.content(share.ID, caller); rec.Code != http.StatusNotFound {
				t.Errorf("%s content of a deleted file = %d %q, want 404", caller, rec.Code, rec.Body)
			}
		}
	})
	t.Run("storage error", func(t *testing.T) {
		f := setupArtifactShareTest(t, true)
		share, _ := f.share(orgWide)
		f.artSvc.Inner = failingOpenService{Service: f.artSvc.Inner}
		if rec := f.content(share.ID, shareBob); rec.Code != http.StatusInternalServerError {
			t.Errorf("content with storage failing = %d %q, want 500", rec.Code, rec.Body)
		}
	})
}

func TestArtifactShare_AnUppercaseSessionIDIsStoredInCanonicalForm(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	sessionID := idgen.New()
	f.save(sessionID, "report.html", "<h1>v0</h1>", "text/html")

	rec := f.do("POST", "/api/v1/artifactShares", `{"sessionId":"`+strings.ToUpper(sessionID)+`","filename":"report.html"}`, shareAlice)

	if rec.Code != http.StatusCreated {
		t.Fatalf("create share with an uppercase session id: %d %s", rec.Code, rec.Body)
	}
	if got := decodeArtifactShare(t, rec).SessionID; got != sessionID {
		t.Errorf("stored session id = %q, want %q", got, sessionID)
	}
}

func TestArtifactShare_AChatDeleteThatFailsAfterTheRevokeIsA500AndKeepsTheChat(t *testing.T) {
	f := setupArtifactShareTest(t, true)
	_, sessionID := f.share(orgWide)
	sessions := store.NewSessionRepo(f.db)
	if err := sessions.Create(t.Context(), &store.Session{ID: sessionID, UserID: shareAlice}); err != nil {
		t.Fatalf("create session: %v", err)
	}
	chats := &sessionHandler{core: f.core, sessRepo: sessions, logger: slog.Default(), shareRevoker: f.shareH}
	restore := f.hideTable("gateway_session_keys")

	fail := chats.deleteSession(t.Context(), shareAlice, sessionID)
	restore()

	if fail == nil || fail.status != http.StatusInternalServerError {
		t.Errorf("delete session with the soft delete failing = %+v, want a 500", fail)
	}
	if sess, err := sessions.GetByID(t.Context(), sessionID); err != nil || sess == nil {
		t.Errorf("session after the failed delete = %+v, %v; want it live", sess, err)
	}
}
