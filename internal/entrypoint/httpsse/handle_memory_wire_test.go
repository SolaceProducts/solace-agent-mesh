// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

func TestTheV1MemoryResponsesCarryTheirPublishedFieldNames(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		got  any
		want string
	}{
		{"an entry", MemoryEntryResponse{
			ID: "e1", Scope: "project", AgentName: "Support", Kind: "fact", Content: "Acme renews in May", Origin: "user_turn",
			CreatorType: "agent", ReviewState: "none", Version: 2, UseCount: 3, InDigest: true,
			CreatedAt: "2026-01-01T00:00:00.000Z", UpdatedAt: "2026-01-02T00:00:00.000Z", LastUsedAt: "2026-01-03T00:00:00.000Z",
		}, `{"id":"e1","scope":"project","agentName":"Support","kind":"fact","content":"Acme renews in May","origin":"user_turn",` +
			`"creatorType":"agent","reviewState":"none","version":2,"useCount":3,"inDigest":true,` +
			`"createdAt":"2026-01-01T00:00:00.000Z","updatedAt":"2026-01-02T00:00:00.000Z","lastUsedAt":"2026-01-03T00:00:00.000Z"}`},
		{"an entry with nothing optional", MemoryEntryResponse{ID: "e2"},
			`{"id":"e2","scope":"","kind":"","content":"","origin":"","creatorType":"","reviewState":"","version":0,"useCount":0,"inDigest":false,"createdAt":"","updatedAt":""}`},
		{"the settings", MemorySettingsResponse{Enabled: true, ErasedAt: "2026-01-01T00:00:00.000Z", UsedEntries: 12, UsedChars: 1840, MaxEntries: 200, MaxTotalChars: 20000, MaxEntryChars: 500},
			`{"enabled":true,"erasedAt":"2026-01-01T00:00:00.000Z","usedEntries":12,"usedChars":1840,"maxEntries":200,"maxTotalChars":20000,"maxEntryChars":500}`},
		{"the erasure", EraseMemoriesResponse{Deleted: 12}, `{"deleted":12}`},
		{"an audit event", MemoryAuditEventResponse{
			ID: "a1", At: "2026-01-01T00:00:00.000Z", ActorType: "human", ActorID: "alice@example.com", Action: "supersede",
			EntryID: "e1", Scope: "user", SourceTaskID: "t1",
		}, `{"id":"a1","at":"2026-01-01T00:00:00.000Z","actorType":"human","actorId":"alice@example.com","action":"supersede",` +
			`"entryId":"e1","scope":"user","sourceTaskId":"t1"}`},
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

func TestTheV1MemoryRequestsReadTheirPublishedFieldNames(t *testing.T) {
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
		{"review", `{"agentName":"Support","version":3,"state":"rejected"}`, &UpdateMemoryReviewRequest{}, &UpdateMemoryReviewRequest{AgentName: "Support", Version: 3, State: "rejected"}},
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

func TestTheMemoryHandlerCutsOffAnAgentThatNeverAnswersAtItsOwnTimeout(t *testing.T) {
	agent, release := hangingAgent()
	adapter, _, _, _, _ := setupTestAdapterWithDB(t)
	registerMemoryAgent(t, adapter.core, agent)
	t.Cleanup(release)
	h := &memoryHandler{core: adapter.core, logger: slog.New(slog.DiscardHandler), rpcTimeout: 50 * time.Millisecond}

	start := time.Now()
	rec := httptest.NewRecorder()
	h.handleList(rec, reqWithUser(http.MethodGet, pathMemories, "", memoryAlice, ""))

	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("GET %s with an agent that never answers = %d, want 504; body %s", pathMemories, rec.Code, rec.Body.String())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("the handler waited %v for an agent that never answers; its own timeout is 50ms and the call's context carries no other deadline", elapsed)
	}
}

func TestMemoryRoutesRefuseABadIdBeforeAskingTheAgent(t *testing.T) {
	var asked atomic.Int64
	mux, core := memorySetup(t, func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		asked.Add(1)
		return &a2a.Response{Result: struct{}{}}
	})
	repo := store.NewProjectRepo(core.Store())
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := repo.Create(t.Context(), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	const notAnID = "not-an-id"
	cases := []struct {
		name, method, target, body string
		wantStatus                 int
	}{
		{"update a note", http.MethodPatch, pathMemories + "/" + notAnID, `{"version":1,"content":"x"}`, http.StatusNotFound},
		{"delete a note", http.MethodDelete, pathMemories + "/" + notAnID, "", http.StatusNotFound},
		{"delete a project note", http.MethodDelete, "/api/v1/projects/" + project.ID + "/memories/" + notAnID, "", http.StatusNotFound},
		{"list the notes of a project", http.MethodGet, "/api/v1/projects/" + notAnID + "/memories", "", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := asked.Load()
			rec := serveMemory(t, mux, memoryAlice, tc.method, tc.target, tc.body)
			if rec.Code != tc.wantStatus {
				t.Errorf("%s %s = %d, want %d; body %s", tc.method, tc.target, rec.Code, tc.wantStatus, rec.Body.String())
			}
			if n := asked.Load() - before; n != 0 {
				t.Errorf("%s %s asked the agent %d times, want 0", tc.method, tc.target, n)
			}
		})
	}
}
