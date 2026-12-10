// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const failoverNoteID = "0192e3a4-5b6c-7d8e-9f01-23456789abcd"

func TestAnAnswerThatIsNotAFailureToReachTheAgentIsNeverRetriedOnAnotherCard(t *testing.T) {
	cases := []struct {
		name       string
		code       int
		wantStatus int
	}{
		{"not found", extensions.CodeNotFound, http.StatusNotFound},
		{"forbidden", extensions.CodeForbidden, http.StatusNotFound},
		{"conflict", extensions.CodeConflict, http.StatusConflict},
		{"invalid parameters", codeInvalidParams, http.StatusUnprocessableEntity},
		{"unknown method", extensions.CodeMethodNotFound, http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
				calls.Add(1)
				return &a2a.Response{Error: &a2a.Error{Code: tc.code, Message: "refused"}}
			}
			_, logger := newLogCapture()
			mux, core := memorySetupLogged(t, nil, logger)
			addStaleCards(core, "aaa_card", "bbb_card")
			startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)
			rec := serveMemory(t, mux, memoryAlice, http.MethodGet, pathMemories, "")
			if rec.Code != tc.wantStatus || calls.Load() != 1 {
				t.Errorf("GET with the first card answering %s = %d after %d calls, want %d after exactly one", tc.name, rec.Code, calls.Load(), tc.wantStatus)
			}
		})
	}
}

func TestEditAndReviewAreAskedOfTheFirstCardOnly(t *testing.T) {
	cases := []struct {
		name, method, target, body string
		scopes                     []string
	}{
		{"edit", http.MethodPatch, pathMemories + "/" + failoverNoteID, `{"version":1,"content":"Works in Porto"}`, nil},
		{"review", http.MethodPatch, pathMemoryReviews + "/" + failoverNoteID, `{"agentName":"aaa_card","version":1,"state":"approved"}`,
			[]string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
				if calls.Add(1) == 1 {
					return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
				}
				return &a2a.Response{Result: struct{}{}}
			}
			_, logger := newLogCapture()
			mux, core := memorySetupLogged(t, nil, logger)
			addStaleCards(core, "aaa_card", "bbb_card")
			startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)
			rec := serveMemoryAs(mux, memoryAlice, tc.scopes, tc.method, tc.target, tc.body)
			if rec.Code != http.StatusBadGateway || calls.Load() != 1 {
				t.Errorf("%s with a failing first card = %d after %d calls, want 502 after exactly one: it is never failed over, so a lost reply cannot turn into a false conflict", tc.name, rec.Code, calls.Load())
			}
		})
	}
}

func TestADeleteThatTheFirstCardMayHaveAppliedAndTheSecondDoesNotFindIsADelete(t *testing.T) {
	firstFailsThenNotFound := func() fakeRPCAgentReply {
		var calls atomic.Int64
		return func(*a2a.Request, a2a.UserProperties) *a2a.Response {
			if calls.Add(1) == 1 {
				return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
			}
			return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeNotFound, Message: "gone"}}
		}
	}
	t.Run("after a failed first card a not-found second card is a success", func(t *testing.T) {
		_, logger := newLogCapture()
		mux, core := memorySetupLogged(t, nil, logger)
		addStaleCards(core, "aaa_card", "bbb_card")
		startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, firstFailsThenNotFound())
		rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, pathMemories+"/"+failoverNoteID, "")
		if rec.Code != http.StatusNoContent {
			t.Errorf("DELETE after a failed first card and a not-found second = %d, want 204: the note is gone either way", rec.Code)
		}
	})
	t.Run("a project note delete follows the same rule", func(t *testing.T) {
		_, logger := newLogCapture()
		mux, core := memorySetupLogged(t, nil, logger)
		addStaleCards(core, "aaa_card", "bbb_card")
		startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, firstFailsThenNotFound())
		project := &store.Project{Name: "Acme", UserID: memoryAlice}
		if err := store.NewProjectRepo(core.Store()).Create(t.Context(), project); err != nil {
			t.Fatalf("create project: %v", err)
		}
		rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, "/api/v1/projects/"+project.ID+"/memories/"+failoverNoteID, "")
		if rec.Code != http.StatusNoContent {
			t.Errorf("project note DELETE after a failed first card and a not-found second = %d, want 204", rec.Code)
		}
	})
	t.Run("a not-found from the only card is still a 404", func(t *testing.T) {
		_, logger := newLogCapture()
		mux, core := memorySetupLogged(t, nil, logger)
		addStaleCards(core, "aaa_card")
		startFakeRPCAgentNamed(t, core, []string{"aaa_card"}, func(*a2a.Request, a2a.UserProperties) *a2a.Response {
			return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeNotFound, Message: "gone"}}
		})
		rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, pathMemories+"/"+failoverNoteID, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("DELETE of a note the only card does not find = %d, want 404", rec.Code)
		}
	})
	t.Run("a not-found read after a failed first card stays a 404", func(t *testing.T) {
		_, logger := newLogCapture()
		mux, core := memorySetupLogged(t, nil, logger)
		addStaleCards(core, "aaa_card", "bbb_card")
		startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, firstFailsThenNotFound())
		rec := serveMemory(t, mux, memoryAlice, http.MethodGet, pathMemories, "")
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET after a failed first card and a not-found second = %d, want 404: only deletes treat it as done", rec.Code)
		}
	})
}

func TestAProjectDeleteThatTheFirstCardMayHavePurgedAndTheSecondDoesNotFindProceeds(t *testing.T) {
	var calls atomic.Int64
	reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		if calls.Add(1) == 1 {
			return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
		}
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeForbidden, Message: "no memory"}}
	}
	f := newDeleteFixtureNamed(t, reply, []string{"aaa_card", "bbb_card"}, 0)
	rec := f.delete(t, 0)
	if rec.Code != http.StatusNoContent || calls.Load() != 2 {
		t.Errorf("DELETE with a failed first card and a no-memory second = %d after %d calls, want 204 after two", rec.Code, calls.Load())
	}
	if rec := f.delete(t, 0); rec.Code != http.StatusNotFound {
		t.Errorf("second DELETE of the same project = %d, want 404", rec.Code)
	}
}

func TestAClientThatLeavesWhileACardIsBeingAskedTriesNoOtherCard(t *testing.T) {
	purged := func(*a2a.Request, a2a.UserProperties) *a2a.Response { return &a2a.Response{Result: struct{}{}} }
	f := newDeleteFixture(t, purged, 400*time.Millisecond)
	addStaleCards(f.handler.core, "aaa_stale", "bbb_stale")
	f.delete(t, 50*time.Millisecond)
	for _, r := range f.records(t) {
		if r["msg"] == "agent memory call attempt failed" {
			t.Errorf("a failed-attempt line after the client left = %v, want none: no second card is tried for a caller that is gone", r)
		}
	}
}

func TestEveryReadAndDeleteRouteFailsOverFromAStaleFirstCard(t *testing.T) {
	svc := newMemoryService()
	_, logger := newLogCapture()
	mux, core := memorySetupWith(t, memoryAgentReply(svc), logger, 50*time.Millisecond)
	addStaleCards(core, "aaa_stale")
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := store.NewProjectRepo(core.Store()).Create(t.Context(), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	author := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{SessionID: "s1", ProjectID: project.ID})
	note, _, err := author.AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
	if err != nil {
		t.Fatalf("AddTo(project): %v", err)
	}
	reviewScopes := []string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}
	cases := []struct {
		name, method, target string
		scopes               []string
		want                 int
	}{
		{"audit", http.MethodGet, pathMemoryAudit, nil, http.StatusOK},
		{"settings read", http.MethodGet, pathMemorySettings, nil, http.StatusOK},
		{"project notes", http.MethodGet, "/api/v1/projects/" + project.ID + "/memories", nil, http.StatusOK},
		{"agent knowledge", http.MethodGet, pathMemoryReviews, reviewScopes, http.StatusOK},
		{"project note delete", http.MethodDelete, "/api/v1/projects/" + project.ID + "/memories/" + note.ID, nil, http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveMemoryAs(mux, memoryAlice, tc.scopes, tc.method, tc.target, "")
			if rec.Code != tc.want {
				t.Errorf("%s %s with a stale first card = %d, want %d: it must reach the second card; body %s", tc.method, tc.target, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestAProjectDeleteWhoseFirstCardIsStalePurgesThroughTheNextOne(t *testing.T) {
	purged := func(*a2a.Request, a2a.UserProperties) *a2a.Response { return &a2a.Response{Result: struct{}{}} }
	f := newDeleteFixture(t, purged, 50*time.Millisecond)
	addStaleCards(f.handler.core, "aaa_stale")

	rec := f.delete(t, 0)

	if rec.Code != http.StatusNoContent {
		t.Errorf("DELETE of a project with a stale first card and a live second = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
}

func TestACallAnsweredByALaterCardSaysWhichCardAnsweredAndWhenANotFoundCountedAsDone(t *testing.T) {
	cases := []struct {
		name       string
		secondCode int
		method     string
		target     string
		wantStatus int
		wantMsg    string
	}{
		{"a read answered by the second card", 0, http.MethodGet, pathMemories, http.StatusOK, "agent memory call answered by a later card"},
		{"a delete the second card does not find", extensions.CodeNotFound, http.MethodDelete, pathMemories + "/" + failoverNoteID, http.StatusNoContent, "agent memory delete counted as done after a not-found from a later card"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int64
			reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
				if calls.Add(1) == 1 {
					return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
				}
				if tc.secondCode != 0 {
					return &a2a.Response{Error: &a2a.Error{Code: tc.secondCode, Message: "gone"}}
				}
				return &a2a.Response{Result: map[string]any{"entries": []any{}}}
			}
			logs, logger := newLogCapture()
			mux, core := memorySetupLogged(t, nil, logger)
			addStaleCards(core, "aaa_card", "bbb_card")
			startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)

			rec := serveMemory(t, mux, memoryAlice, tc.method, tc.target, "")

			if rec.Code != tc.wantStatus {
				t.Fatalf("%s %s = %d, want %d; body %s", tc.method, tc.target, rec.Code, tc.wantStatus, rec.Body.String())
			}
			var found map[string]any
			for _, r := range logRecords(t, logs) {
				if r["msg"] == tc.wantMsg {
					found = r
				}
			}
			if found == nil || found["level"] != "WARN" || found["agentName"] != "bbb_card" {
				t.Errorf("log line %q = %v, want a Warn naming the card that answered (bbb_card): %s", tc.wantMsg, found, logs.String())
			}
			if tried, _ := found["agentsTried"].([]any); len(tried) != 2 {
				t.Errorf("agentsTried = %v, want both cards", found["agentsTried"])
			}
		})
	}
}

func TestACallTheFirstCardAnswersLogsNoFailoverLine(t *testing.T) {
	logs, logger := newLogCapture()
	mux, core := memorySetupLogged(t, nil, logger)
	addStaleCards(core, "aaa_card", "bbb_card")
	startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Result: map[string]any{"entries": []any{}}}
	})

	if rec := serveMemory(t, mux, memoryAlice, http.MethodGet, pathMemories, ""); rec.Code != http.StatusOK {
		t.Fatalf("GET = %d, want 200; body %s", rec.Code, rec.Body.String())
	}

	for _, r := range logRecords(t, logs) {
		if r["msg"] == "agent memory call answered by a later card" {
			t.Errorf("a call the first card answered logged %v, want no failover line", r)
		}
	}
}

func TestADeleteByTheIdOfAnEarlierVersionIsRefusedWithAConflictFromEveryCard(t *testing.T) {
	svc := newMemoryService()
	first, err := svc.AddByPerson(t.Context(), memoryAlice, agentmemory.Config{}, agentmemory.KindPreference, "Likes tea")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	next, err := svc.EditByPerson(t.Context(), memoryAlice, agentmemory.Config{}, first.ID, first.Version, "", "Likes green tea")
	if err != nil {
		t.Fatalf("EditByPerson: %v", err)
	}
	real := memoryAgentReply(svc)
	for _, failFirst := range []bool{false, true} {
		for name, target := range map[string]string{"v1": pathMemories + "/" + first.ID, "v2": memoryRoutesV2Prefix + "/memories/" + first.ID} {
			t.Run(name+map[bool]string{false: " first card answers", true: " first card fails"}[failFirst], func(t *testing.T) {
				var calls atomic.Int64
				reply := func(req *a2a.Request, props a2a.UserProperties) *a2a.Response {
					if failFirst && calls.Add(1) == 1 {
						return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
					}
					return real(req, props)
				}
				_, logger := newLogCapture()
				mux, core := memorySetupLogged(t, nil, logger)
				addStaleCards(core, "aaa_card", "bbb_card")
				startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)

				rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, target, "")

				if rec.Code != http.StatusConflict {
					t.Errorf("DELETE of a superseded id = %d, want 409 whichever card answers; body %s", rec.Code, rec.Body.String())
				}
				view, err := svc.UserMemory(t.Context(), memoryAlice, agentmemory.Config{})
				if err != nil || len(view.Entries) != 1 || view.Entries[0].ID != next.ID {
					t.Errorf("notes after the refused delete = %+v, %v; want only the successor", view.Entries, err)
				}
			})
		}
	}
}

func TestADeleteWhoseEveryCardFailsIsNeverReportedAsDone(t *testing.T) {
	failing := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
	}
	_, logger := newLogCapture()
	mux, core := memorySetupLogged(t, nil, logger)
	addStaleCards(core, "aaa_card", "bbb_card")
	startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, failing)
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := store.NewProjectRepo(core.Store()).Create(t.Context(), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	targets := map[string]string{
		"note":         pathMemories + "/" + failoverNoteID,
		"project note": "/api/v1/projects/" + project.ID + "/memories/" + failoverNoteID,
	}
	for name, target := range targets {
		t.Run(name, func(t *testing.T) {
			rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, target, "")
			if rec.Code != http.StatusBadGateway {
				t.Errorf("DELETE with both cards failing = %d, want 502, never a 204 for a delete that was not made; body %s", rec.Code, rec.Body.String())
			}
		})
	}
}

func TestAProjectNoteDeleteByTheIdOfAnEarlierVersionIsAConflictWhicheverCardAnswers(t *testing.T) {
	svc := newMemoryService()
	real := memoryAgentReply(svc)
	for _, failFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "first card answers", true: "first card fails"}[failFirst], func(t *testing.T) {
			var calls atomic.Int64
			reply := func(req *a2a.Request, props a2a.UserProperties) *a2a.Response {
				if failFirst && calls.Add(1) == 1 {
					return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
				}
				return real(req, props)
			}
			_, logger := newLogCapture()
			mux, core := memorySetupLogged(t, nil, logger)
			addStaleCards(core, "aaa_card", "bbb_card")
			startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)
			project := &store.Project{Name: "Acme", UserID: memoryAlice}
			if err := store.NewProjectRepo(core.Store()).Create(t.Context(), project); err != nil {
				t.Fatalf("create project: %v", err)
			}
			author := svc.ForUser(t.Context(), memoryAlice, memoryTestAgent, agentmemory.Config{}, agentmemory.Source{SessionID: "s1", ProjectID: project.ID})
			first, _, err := author.AddTo(t.Context(), agentmemory.ScopeProject, agentmemory.KindFact, "Acme budget is frozen to Q2")
			if err != nil {
				t.Fatalf("AddTo: %v", err)
			}
			next, err := author.Supersede(t.Context(), first.ID, agentmemory.KindFact, "Acme budget is frozen to Q3")
			if err != nil {
				t.Fatalf("Supersede: %v", err)
			}

			rec := serveMemory(t, mux, memoryAlice, http.MethodDelete, "/api/v1/projects/"+project.ID+"/memories/"+first.ID, "")

			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "the note changed since it was read; reload and try again") {
				t.Errorf("DELETE of a superseded project note = %d %s, want 409 with the reload message", rec.Code, rec.Body.String())
			}
			if live, err := svc.ProjectMemory(t.Context(), project.ID); err != nil || len(live) != 1 || live[0].ID != next.ID {
				t.Errorf("project notes after the refused delete = %+v, %v; want only the successor", live, err)
			}
		})
	}
}

func TestAnEditByTheIdOfAnEarlierVersionIsAConflictOverHTTP(t *testing.T) {
	svc := newMemoryService()
	first, err := svc.AddByPerson(t.Context(), memoryAlice, agentmemory.Config{}, agentmemory.KindPreference, "Likes tea")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	next, err := svc.EditByPerson(t.Context(), memoryAlice, agentmemory.Config{}, first.ID, first.Version, "", "Likes green tea")
	if err != nil {
		t.Fatalf("EditByPerson: %v", err)
	}
	mux, _ := memorySetup(t, memoryAgentReply(svc))
	targets := map[string]string{"v1": pathMemories + "/" + first.ID, "v2": memoryRoutesV2Prefix + "/memories/" + first.ID}
	for name, target := range targets {
		for _, version := range []int{first.Version, next.Version} {
			t.Run(name+" at version "+strconv.Itoa(version), func(t *testing.T) {
				body := `{"version":` + strconv.Itoa(version) + `,"content":"Likes black tea"}`

				rec := serveMemory(t, mux, memoryAlice, http.MethodPatch, target, body)

				if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "the note changed since it was read; reload and try again") {
					t.Errorf("PATCH of a superseded id = %d %s, want 409 with the reload message", rec.Code, rec.Body.String())
				}
			})
		}
	}
	if view, err := svc.UserMemory(t.Context(), memoryAlice, agentmemory.Config{}); err != nil || len(view.Entries) != 1 || view.Entries[0].ID != next.ID || view.Entries[0].Content != "Likes green tea" {
		t.Errorf("notes after the refused edits = %+v, %v; want only the unchanged successor", view.Entries, err)
	}
}

func TestAWhitespaceOnlyNoteIsRefusedOnEveryVersion(t *testing.T) {
	svc := newMemoryService()
	mux, _ := memorySetup(t, memoryAgentReply(svc))
	first, err := svc.AddByPerson(t.Context(), memoryAlice, agentmemory.Config{}, agentmemory.KindPreference, "Likes tea")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	cases := []struct {
		name, method, target, body string
		want                       int
	}{
		{"v1 add", http.MethodPost, pathMemories, `{"kind":"fact","content":"   \n\t "}`, http.StatusBadRequest},
		{"v2 add", http.MethodPost, memoryRoutesV2Prefix + "/memories", `{"kind":"fact","content":"   \n\t "}`, http.StatusUnprocessableEntity},
		{"v1 edit", http.MethodPatch, pathMemories + "/" + first.ID, `{"version":1,"content":"   "}`, http.StatusBadRequest},
		{"v2 edit", http.MethodPatch, memoryRoutesV2Prefix + "/memories/" + first.ID, `{"version":1,"content":"   "}`, http.StatusUnprocessableEntity},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveMemory(t, mux, memoryAlice, tc.method, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Errorf("%s %s with only whitespace = %d, want %d; body %s", tc.method, tc.target, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	if view, viewErr := svc.UserMemory(t.Context(), memoryAlice, agentmemory.Config{}); viewErr != nil || len(view.Entries) != 1 || view.Entries[0].Content != "Likes tea" {
		t.Errorf("notes after the refused writes = %+v, %v; want only the original note", view.Entries, viewErr)
	}
}

func TestAnApprovalIsAnsweredByTheCardOfTheAgentThatOwnsTheKnowledge(t *testing.T) {
	reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Result: map[string]any{"id": failoverNoteID, "scope": "agent", "kind": "procedure", "content": "x", "reviewState": "approved", "version": 2}}
	}
	scopes := []string{rbac.ScopeMemoryRead, rbac.ScopeMemoryUpdate}
	cases := []struct {
		name       string
		agentName  string
		state      string
		wantStatus int
		wantAgents []string
	}{
		{"an approval for the second agent goes to the second card", "bbb_agent", "approved", http.StatusOK, []string{"bbb_agent"}},
		{"an approval for the first agent goes to the first card", "aaa_agent", "approved", http.StatusOK, []string{"aaa_agent"}},
		{"an approval whose owner is not running is refused and asks nobody", "ghost_agent", "approved", http.StatusServiceUnavailable, nil},
		{"a rejection whose owner is not running is answered by any card", "ghost_agent", "rejected", http.StatusOK, []string{"aaa_agent"}},
		{"a rejection for the second agent still goes to the owner", "bbb_agent", "rejected", http.StatusOK, []string{"bbb_agent"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, logger := newLogCapture()
			mux, core := memorySetupLogged(t, nil, logger)
			addStaleCards(core, "aaa_agent", "bbb_agent")
			startFakeRPCAgentNamed(t, core, []string{"aaa_agent", "bbb_agent"}, reply)
			body := `{"agentName":"` + tc.agentName + `","version":1,"state":"` + tc.state + `"}`

			rec := serveMemoryAs(mux, "reviewer", scopes, http.MethodPatch, pathMemoryReviews+"/"+failoverNoteID, body)

			if rec.Code != tc.wantStatus {
				t.Errorf("PATCH review = %d, want %d; body %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if got := observedAgents(core); !slices.Equal(got, tc.wantAgents) {
				t.Errorf("cards asked = %v, want %v", got, tc.wantAgents)
			}
		})
	}
}
