// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package chatv2

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
)

func TestEveryMemoryRouteAnswers503WhenTheGatewayHasNoMemoryBehindIt(t *testing.T) {
	t.Parallel()
	const (
		id      = "0190f600-4a5b-7c6d-8e7f-9a0b1c2d3e4f"
		project = "0190f601-5b6c-7d7e-8f80-ab1c2d3e4f50"
	)
	mux := http.NewServeMux()
	routes := MemoryRoutes(Deps{})
	apicontract.Mount(mux, Prefix, routes, func(_ apicontract.Route, next http.HandlerFunc) http.HandlerFunc { return next }, nil)
	cases := []struct{ method, template, path, body string }{
		{"GET", "/memories", "/memories", ""},
		{"POST", "/memories", "/memories", `{"kind":"fact","content":"Works in Lisbon"}`},
		{"PATCH", "/memories/{id}", "/memories/" + id, `{"version":1,"content":"Works in Porto"}`},
		{"DELETE", "/memories/{id}", "/memories/" + id, ""},
		{"PUT", "/memories/erasure", "/memories/erasure", ""},
		{"GET", "/memories/settings", "/memories/settings", ""},
		{"PUT", "/memories/settings", "/memories/settings", `{"enabled":false}`},
		{"GET", "/memories/audit", "/memories/audit", ""},
		{"GET", "/projects/{projectId}/memories", "/projects/" + project + "/memories", ""},
		{"DELETE", "/projects/{projectId}/memories/{id}", "/projects/" + project + "/memories/" + id, ""},
		{"GET", "/memoryReviews", "/memoryReviews", ""},
		{"PATCH", "/memoryReviews/{id}", "/memoryReviews/" + id, `{"agentId":"Support","version":1,"state":"approved"}`},
	}
	covered := map[string]bool{}
	for _, tc := range cases {
		covered[tc.method+" "+tc.template] = true
		req := httptest.NewRequest(tc.method, Prefix+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s without a memory backend = %d, want 503; body %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
	for _, route := range routes {
		if key := route.Method + " " + route.Path; !covered[key] {
			t.Errorf("route %s is not in the 503 table", key)
		}
	}
}

func TestTheMemoryResponsesCarryTheirPublishedFieldNames(t *testing.T) {
	t.Parallel()
	const (
		jan1 = apicontract.Instant(1767225600000)
		jan2 = apicontract.Instant(1767312000000)
		jan3 = apicontract.Instant(1767398400000)
	)
	agent, entryID, scope, task := "Support", "e1", "user", "t1"
	cases := []struct {
		name string
		got  any
		want string
	}{
		{"an entry", MemoryEntry{
			ID: "e1", Type: "memoryEntry", Scope: "user", AgentID: &agent, Kind: "preference", Content: "Prefers tables",
			Origin: "user_turn", CreatorType: "agent", ReviewState: "none", Version: 2, UseCount: 3, InDigest: true,
			CreatedTime: jan1, UpdatedTime: jan2, LastUsedTime: jan3,
		}, `{"id":"e1","type":"memoryEntry","scope":"user","agentId":"Support","kind":"preference","content":"Prefers tables",` +
			`"origin":"user_turn","creatorType":"agent","reviewState":"none","version":2,"useCount":3,"inDigest":true,` +
			`"createdTime":"2026-01-01T00:00:00.000Z","updatedTime":"2026-01-02T00:00:00.000Z","lastUsedTime":"2026-01-03T00:00:00.000Z"}`},
		{"an entry that was never used and has no agent", MemoryEntry{ID: "e2", Type: "memoryEntry", CreatedTime: jan1, UpdatedTime: jan1},
			`{"id":"e2","type":"memoryEntry","scope":"","agentId":null,"kind":"","content":"","origin":"","creatorType":"","reviewState":"",` +
				`"version":0,"useCount":0,"inDigest":false,"createdTime":"2026-01-01T00:00:00.000Z","updatedTime":"2026-01-01T00:00:00.000Z","lastUsedTime":null}`},
		{"the settings", MemorySettings{Enabled: true, ErasedTime: jan1, UsedEntries: 12, UsedChars: 1840, MaxEntries: 200, MaxTotalChars: 20000, MaxEntryChars: 500},
			`{"enabled":true,"erasedTime":"2026-01-01T00:00:00.000Z","usedEntries":12,"usedChars":1840,"maxEntries":200,"maxTotalChars":20000,"maxEntryChars":500}`},
		{"the erasure", MemoryErasure{Deleted: 12}, `{"deleted":12}`},
		{"an audit event", MemoryAuditEvent{
			ID: "a1", Type: "memoryAuditEvent", OccurredTime: jan1, ActorType: "human", ActorID: "alice@example.com", Action: "supersede",
			EntryID: &entryID, Scope: &scope, SourceTaskID: &task,
		}, `{"id":"a1","type":"memoryAuditEvent","occurredTime":"2026-01-01T00:00:00.000Z","actorType":"human","actorId":"alice@example.com",` +
			`"action":"supersede","entryId":"e1","scope":"user","sourceTaskId":"t1"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw, err := json.Marshal(tc.got)
			if err != nil {
				t.Fatalf("Marshal: %v", err)
			}
			if string(raw) != tc.want {
				t.Errorf("wire form =\n%s\nwant\n%s", raw, tc.want)
			}
		})
	}
}

func TestTheMemoryRequestsReadTheirPublishedFieldNames(t *testing.T) {
	t.Parallel()
	enabled := false
	cases := []struct {
		name string
		body string
		into any
		want any
	}{
		{"create", `{"kind":"fact","content":"Works in Lisbon"}`, &CreateMemoryRequest{}, &CreateMemoryRequest{Kind: "fact", Content: "Works in Lisbon"}},
		{"update", `{"version":2,"kind":"fact","content":"Works in Porto"}`, &UpdateMemoryRequest{}, &UpdateMemoryRequest{Version: 2, Kind: "fact", Content: "Works in Porto"}},
		{"settings", `{"enabled":false}`, &UpdateMemorySettingsRequest{}, &UpdateMemorySettingsRequest{Enabled: &enabled}},
		{"review", `{"agentId":"Support","version":3,"state":"rejected"}`, &UpdateMemoryReviewRequest{}, &UpdateMemoryReviewRequest{AgentID: "Support", Version: 3, State: "rejected"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dec := json.NewDecoder(strings.NewReader(tc.body))
			dec.DisallowUnknownFields()
			if err := dec.Decode(tc.into); err != nil {
				t.Fatalf("Decode(%s): %v", tc.body, err)
			}
			if diff := cmp.Diff(tc.want, tc.into); diff != "" {
				t.Errorf("decoded request mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestTheAuditActionListInTheApiDocNamesEveryRecordedAction(t *testing.T) {
	t.Parallel()
	doc := MemoryAuditEvent{}.APIDoc().Fields["Action"].Doc
	for _, action := range []string{"add", "patch", "supersede", "delete", "approve", "reject", "revoke", "erase", "disable", "enable"} {
		if !strings.Contains(doc, action) {
			t.Errorf("the published action list %q does not name %q", doc, action)
		}
	}
}

func TestEveryMemoryOperationDeclaresTheStatusesAnUnreachableAgentAnswers(t *testing.T) {
	t.Parallel()
	for _, route := range MemoryRoutes(Deps{}) {
		for _, status := range []int{http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout} {
			if !slices.Contains(route.Doc.Errors, status) {
				t.Errorf("%s %s does not declare %d", route.Method, route.Path, status)
			}
		}
	}
	if !strings.Contains(memoriesTag.Text, "could not be reached") {
		t.Errorf("tag text %q does not say what 502, 503 and 504 mean here", memoriesTag.Text)
	}
}
