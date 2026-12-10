// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
)

func addStaleCards(core *entrypoint.GatewayCore, names ...string) {
	for _, name := range names {
		core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
			Name:         name,
			Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
		})
	}
}

func TestEraseOptOutNoteDeleteAndAddFailOverFromAStaleCard(t *testing.T) {
	svc := newMemoryService()
	_, logger := newLogCapture()
	mux, core := memorySetupWith(t, memoryAgentReply(svc), logger, 50*time.Millisecond)
	addStaleCards(core, "aaa_stale")
	note, err := svc.AddByPerson(t.Context(), memoryAlice, agentmemory.Config{}, agentmemory.KindFact, "Works in Lisbon")
	if err != nil {
		t.Fatalf("AddByPerson: %v", err)
	}
	cases := []struct {
		name, method, target, body string
		want                       int
	}{
		{"add a note", http.MethodPost, pathMemories, `{"kind":"fact","content":"Works in Porto"}`, http.StatusCreated},
		{"note delete", http.MethodDelete, pathMemories + "/" + note.ID, "", http.StatusNoContent},
		{"opt out", http.MethodPut, pathMemorySettings, `{"enabled":false}`, http.StatusOK},
		{"erase all", http.MethodDelete, pathMemories, "", http.StatusOK},
		{"list the notes", http.MethodGet, pathMemories, "", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := serveMemory(t, mux, memoryAlice, tc.method, tc.target, tc.body)
			if rec.Code != tc.want {
				t.Errorf("%s %s = %d, want %d; body %s", tc.method, tc.target, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
	view, err := svc.UserMemory(t.Context(), memoryAlice, agentmemory.Config{})
	if err != nil || len(view.Entries) != 0 || !view.Settings.Disabled {
		t.Errorf("memory after the failed-over actions = %+v, %v; want it erased and switched off", view, err)
	}
}

func TestACardThatAnswersWithAnErrorIsFailedOverToTheNextOne(t *testing.T) {
	var calls atomic.Int64
	reply := func(req *a2a.Request, props a2a.UserProperties) *a2a.Response {
		if calls.Add(1) == 1 {
			return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
		}
		return &a2a.Response{Result: struct{}{}}
	}
	f := newDeleteFixtureNamed(t, reply, []string{"aaa_failing", "memory_agent"}, 0)
	rec := f.delete(t, 0)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE with the first card failing and the second purging = %d, want 204; body %s", rec.Code, rec.Body.String())
	}
	attempts := 0
	for _, r := range f.alerts(t) {
		if r["msg"] == "agent memory call attempt failed" {
			attempts++
			if r["projectID"] != f.project.ID || r["agentName"] != "aaa_failing" || r["attempt"] != float64(1) {
				t.Errorf("attempt line = %v, want the project, the failing card and attempt 1", r)
			}
		}
	}
	if attempts != 1 {
		t.Errorf("failed-attempt lines = %d, want 1: %s", attempts, f.logs.String())
	}
}

func TestAnUnreadableAnswerIsAFaultOfTheAgentAndNotRetriedOnAnotherCard(t *testing.T) {
	var calls atomic.Int64
	reply := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		if calls.Add(1) == 1 {
			return &a2a.Response{Result: "not a list result"}
		}
		return &a2a.Response{Result: struct{}{}}
	}
	_, logger := newLogCapture()
	mux, core := memorySetupLogged(t, nil, logger)
	addStaleCards(core, "aaa_card", "bbb_card")
	startFakeRPCAgentNamed(t, core, []string{"aaa_card", "bbb_card"}, reply)
	rec := serveMemory(t, mux, memoryAlice, http.MethodGet, pathMemories, "")
	if rec.Code != http.StatusBadGateway || calls.Load() != 1 {
		t.Errorf("GET with an unreadable first answer = %d after %d calls, want 502 after exactly one", rec.Code, calls.Load())
	}
}

func TestEachFailedPurgeAttemptIsLoggedAndTheRefusalNamesEveryCardTried(t *testing.T) {
	purged := func(*a2a.Request, a2a.UserProperties) *a2a.Response { return &a2a.Response{Result: struct{}{}} }
	f := newDeleteFixture(t, purged, 50*time.Millisecond)
	addStaleCards(f.handler.core, "aaa_stale", "bbb_stale", "ccc_stale")
	rec := f.delete(t, 0)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("DELETE = %d, want 504", rec.Code)
	}
	var attempts []string
	var refusal map[string]any
	for _, r := range f.alerts(t) {
		switch r["msg"] {
		case "agent memory call attempt failed":
			attempts = append(attempts, r["agentName"].(string))
		case "project delete refused, memory not purged":
			refusal = r
		}
	}
	if strings.Join(attempts, ",") != "aaa_stale,bbb_stale" {
		t.Errorf("failed-attempt lines = %v, want one per card that was followed by another try; the last one is the refusal line", attempts)
	}
	tried, _ := refusal["agentsTried"].([]any)
	if len(tried) != 3 || tried[0] != "aaa_stale" || tried[2] != "ccc_stale" {
		t.Errorf("refusal line = %v, want it to name the three cards tried", refusal)
	}
}

func bodyErrorID(t *testing.T, body string) string {
	t.Helper()
	var envelope struct {
		ErrorID string `json:"errorId"`
	}
	if err := json.Unmarshal([]byte(body), &envelope); err != nil || envelope.ErrorID == "" {
		t.Fatalf("body %q carries no errorId: %v", body, err)
	}
	return envelope.ErrorID
}

func TestTheErrorIdAUserQuotesIsTheOneTheServerLogged(t *testing.T) {
	failing := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
	}
	garbled := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Result: "not a list result"}
	}
	paths := map[string]string{"v1": pathMemories, "v2": memoryRoutesV2Prefix + "/memories"}
	cases := []struct {
		name  string
		agent fakeRPCAgentReply
	}{
		{"the agent fails", failing},
		{"the agent answers with something unreadable", garbled},
		{"no memory agent is running", nil},
	}
	for version, target := range paths {
		for _, tc := range cases {
			t.Run(version+" "+tc.name, func(t *testing.T) {
				logs, logger := newLogCapture()
				mux, _ := memorySetupLogged(t, tc.agent, logger)
				installAsDefaultLogger(t, logger)
				logs.Reset()
				rec := serveMemory(t, mux, memoryAlice, http.MethodGet, target, "")
				if rec.Code < 500 {
					t.Fatalf("GET %s = %d, want a server failure", target, rec.Code)
				}
				alerts := alertsIn(logRecords(t, logs))
				if len(alerts) != 1 || alerts[0]["errorId"] != bodyErrorID(t, rec.Body.String()) {
					t.Errorf("logged = %v, body errorId = %s; want one line carrying the id the response quotes", alerts, rec.Body.String())
				}
			})
		}
	}
}

func TestTheErrorIdOfARefusedProjectDeleteIsTheOneLogged(t *testing.T) {
	f := newDeleteFixture(t, nil, 0)
	rec := f.delete(t, 0)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("DELETE = %d, want 503", rec.Code)
	}
	alerts := f.alerts(t)
	if len(alerts) != 1 || alerts[0]["errorId"] != bodyErrorID(t, rec.Body.String()) {
		t.Errorf("logged = %v, body = %s; want the refusal line to carry the id the response quotes", alerts, rec.Body.String())
	}
}
