// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

func TestTheMemoryControlResultsCarryTheirWireFieldNames(t *testing.T) {
	t.Parallel()
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	updated := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	used := time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)
	entry := Entry{
		ID: "e1", Scope: "project", ScopeID: "p1", AgentName: "Support", Kind: "fact", Content: "Acme renews in May",
		Origin: "user_turn", CreatorType: "agent", ReviewState: "none", Version: 2, UseCount: 3, InDigest: true,
		CreatedAt: created, UpdatedAt: updated, LastUsedAt: &used,
	}
	const entryJSON = `{"id":"e1","scope":"project","scopeId":"p1","agentName":"Support","kind":"fact","content":"Acme renews in May",` +
		`"origin":"user_turn","creatorType":"agent","reviewState":"none","version":2,"useCount":3,"inDigest":true,` +
		`"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-02T00:00:00Z","lastUsedAt":"2026-01-03T00:00:00Z"}`
	cases := []struct {
		name string
		got  any
		want string
	}{
		{"an entry", entry, entryJSON},
		{"an entry never used", Entry{ID: "e2"},
			`{"id":"e2","scope":"","scopeId":"","kind":"","content":"","origin":"","creatorType":"","reviewState":"","version":0,"useCount":0,"inDigest":false,` +
				`"createdAt":"0001-01-01T00:00:00Z","updatedAt":"0001-01-01T00:00:00Z"}`},
		{"a list", ListResult{Entries: []Entry{entry}, Enabled: true, ErasedAt: &created, UsedEntries: 1, UsedChars: 18, MaxEntries: 200, MaxTotalChars: 20000, MaxEntryChars: 500},
			`{"entries":[` + entryJSON + `],"enabled":true,"erasedAt":"2026-01-01T00:00:00Z","usedEntries":1,"usedChars":18,"maxEntries":200,"maxTotalChars":20000,"maxEntryChars":500}`},
		{"a list of entries", EntriesResult{Entries: []Entry{{ID: "e2"}}},
			`{"entries":[{"id":"e2","scope":"","scopeId":"","kind":"","content":"","origin":"","creatorType":"","reviewState":"","version":0,"useCount":0,"inDigest":false,` +
				`"createdAt":"0001-01-01T00:00:00Z","updatedAt":"0001-01-01T00:00:00Z"}]}`},
		{"an erasure", EraseResult{Deleted: 12}, `{"deleted":12}`},
		{"an audit trail", AuditResult{Events: []AuditEvent{{
			ID: "a1", At: created, ActorType: "human", ActorID: "alice@example.com", Action: "supersede",
			EntryID: "e1", Scope: "user", Origin: "human_edit", SourceTaskID: "t1",
		}}}, `{"events":[{"id":"a1","at":"2026-01-01T00:00:00Z","actorType":"human","actorId":"alice@example.com","action":"supersede",` +
			`"entryId":"e1","scope":"user","origin":"human_edit","sourceTaskId":"t1"}]}`},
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

func TestReviewStateRefusalsAreConflictsNotInvalidParameters(t *testing.T) {
	t.Parallel()
	for _, err := range []error{agentmemory.ErrNotPending, agentmemory.ErrInvalidEntry, agentmemory.ErrOptimisticLock, agentmemory.ErrErased, agentmemory.ErrDuplicate} {
		if got := toRPCError(err); got.Code != extensions.CodeConflict {
			t.Errorf("toRPCError(%v) = code %d, want the conflict code %d", err, got.Code, extensions.CodeConflict)
		}
	}
}

func TestTheMemoryControlParametersReadTheirWireFieldNames(t *testing.T) {
	t.Parallel()
	approve := true
	enabled := false
	cases := []struct {
		name string
		body string
		into any
		want any
	}{
		{"add", `{"kind":"fact","content":"c"}`, &AddParams{}, &AddParams{Kind: "fact", Content: "c"}},
		{"edit", `{"id":"e1","version":2,"kind":"fact","content":"c"}`, &EditParams{}, &EditParams{ID: "e1", Version: 2, Kind: "fact", Content: "c"}},
		{"delete", `{"id":"e1"}`, &IDParams{}, &IDParams{ID: "e1"}},
		{"settings", `{"enabled":false}`, &SetEnabledParams{}, &SetEnabledParams{Enabled: &enabled}},
		{"audit", `{"limit":5}`, &AuditParams{}, &AuditParams{Limit: 5}},
		{"project", `{"projectId":"p1","id":"e1"}`, &ProjectParams{}, &ProjectParams{ProjectID: "p1", ID: "e1"}},
		{"knowledge list", `{"agentName":"Support"}`, &KnowledgeListParams{}, &KnowledgeListParams{AgentName: "Support"}},
		{"review", `{"agentName":"Support","id":"e1","version":3,"approve":true}`, &ReviewParams{}, &ReviewParams{AgentName: "Support", ID: "e1", Version: 3, Approve: &approve}},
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
				t.Errorf("decoded parameters mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
