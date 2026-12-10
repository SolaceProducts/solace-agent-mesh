// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/httpsse/chatv2"
	"github.com/SolaceProducts/solace-agent-mesh/internal/identity"
)

func TestChatV2PeopleSearch(t *testing.T) {
	alice := &identity.Profile{ID: "alice@example.com", DisplayName: "Alice Example", WorkEmail: "alice@example.com", JobTitle: "Engineer"}
	aliceWire := chatv2.ChatPerson{ID: "alice@example.com", Type: "person", DisplayName: new("Alice Example"), WorkEmail: new("alice@example.com"), JobTitle: new("Engineer")}

	tests := []struct {
		name       string
		identity   *fakeIdentitySvc
		query      string
		wantStatus int
		wantData   []chatv2.ChatPerson
		wantLimit  int
	}{
		{name: "a match carries typed fields and null for what the directory lacks", identity: &fakeIdentitySvc{results: []*identity.Profile{alice}}, query: "?search=ali", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{aliceWire}, wantLimit: 20},
		{name: "a page size above 25 is lowered to 25", identity: &fakeIdentitySvc{results: []*identity.Profile{alice}}, query: "?search=ali&pageSize=80", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{aliceWire}, wantLimit: 25},
		{name: "a small page size reaches the directory", identity: &fakeIdentitySvc{results: []*identity.Profile{alice}}, query: "?search=ali&pageSize=3", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{aliceWire}, wantLimit: 3},
		{name: "every page after the first is empty", identity: &fakeIdentitySvc{results: []*identity.Profile{alice}}, query: "?search=ali&pageNumber=2", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{}},
		{name: "a directory error answers an empty list", identity: &fakeIdentitySvc{err: errors.New("directory down")}, query: "?search=ali", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{}, wantLimit: 20},
		{name: "no directory answers an empty list", query: "?search=ali", wantStatus: http.StatusOK, wantData: []chatv2.ChatPerson{}},
		{name: "a missing search is 422", identity: &fakeIdentitySvc{}, query: "", wantStatus: http.StatusUnprocessableEntity},
		{name: "a blank search is 422", identity: &fakeIdentitySvc{}, query: "?search=%20%20", wantStatus: http.StatusUnprocessableEntity},
		{name: "a search of 51 characters is 422", identity: &fakeIdentitySvc{}, query: "?search=" + url.QueryEscape(strings.Repeat("a", chatv2.MaxPeopleSearchLength+1)), wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newV2Session(t)
			if tc.identity != nil {
				f.core.SetIdentityService(tc.identity)
			}
			rec := f.call(http.MethodGet, "/people"+tc.query, v2Alice, "")
			if rec.Code != tc.wantStatus {
				t.Fatalf("GET /people%s = %d %s, want %d", tc.query, rec.Code, rec.Body, tc.wantStatus)
			}
			if tc.wantData == nil {
				return
			}
			got := decodeBody[apicontract.PaginatedResponse[chatv2.ChatPerson]](t, rec)
			if diff := cmp.Diff(tc.wantData, got.Data); diff != "" {
				t.Errorf("GET /people%s data mismatch (-want +got):\n%s", tc.query, diff)
			}
			if tc.identity != nil && tc.identity.gotLim != tc.wantLimit {
				t.Errorf("GET /people%s asked the directory for %d people, want %d", tc.query, tc.identity.gotLim, tc.wantLimit)
			}
		})
	}
}

func TestChatV2PeopleSearchFindsWhomV1Finds(t *testing.T) {
	f := newV2Session(t)
	f.core.SetIdentityService(&fakeIdentitySvc{results: []*identity.Profile{{ID: "bob@example.com", DisplayName: "Bob"}}})

	v1Rec := httptest.NewRecorder()
	f.a.Mux().ServeHTTP(v1Rec, withIdentity(httptest.NewRequest(http.MethodGet, "/api/v1/people/search?q=bob", nil), v2Alice))
	v1 := decodeBody[apicontract.PaginatedResponse[identity.Profile]](t, v1Rec)
	v2 := decodeBody[apicontract.PaginatedResponse[chatv2.ChatPerson]](t, f.call(http.MethodGet, "/people?search=bob", v2Alice, ""))
	if len(v1.Data) != 1 || len(v2.Data) != 1 || v1.Data[0].ID != v2.Data[0].ID {
		t.Errorf("v1 found %+v and v2 found %+v, want the same person", v1.Data, v2.Data)
	}
}
