// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gwauth "github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type taskCostEnv struct {
	*usageEnv
	mux *http.ServeMux
}

func newTaskCostEnv(t *testing.T) *taskCostEnv {
	t.Helper()
	e := &taskCostEnv{usageEnv: newUsageEnv(t), mux: http.NewServeMux()}
	e.svc.Ledger = store.NewSpendLedgerRepo(e.db)
	registerTaskCostRoute(e.mux, e.svc, e.svc.Logger)
	return e
}

func (e *taskCostEnv) fileOn(trace, task string, cents int64, edit func(*store.SpendLedgerEntry)) {
	e.t.Helper()
	e.file(cents, func(entry *store.SpendLedgerEntry) {
		entry.TraceID, entry.TaskID = &trace, &task
		if edit != nil {
			edit(entry)
		}
	})
}

func (e *taskCostEnv) post(subject *gwauth.SubjectFields, body string) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, platpkg.InternalPrefix+taskCostsSuffix, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if subject != nil {
		req = req.WithContext(gwauth.ContextWithSubject(req.Context(), gwauth.NewTestSubject(*subject)))
	}
	resp := httptest.NewRecorder()
	e.mux.ServeHTTP(resp, req)
	return resp
}

func (e *taskCostEnv) costs(subject gwauth.SubjectFields, traces ...string) map[string]TaskCostEntry {
	e.t.Helper()
	body, err := json.Marshal(TaskCostsRequest{TraceIDs: traces})
	if err != nil {
		e.t.Fatal(err)
	}
	resp := e.post(&subject, string(body))
	if resp.Code != http.StatusOK {
		e.t.Fatalf("status = %d, body = %s", resp.Code, resp.Body.String())
	}
	var got PaginatedResponse[TaskCostEntry]
	if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
		e.t.Fatalf("decode %s: %v", resp.Body.String(), err)
	}
	byTask := make(map[string]TaskCostEntry, len(got.Data))
	for _, entry := range got.Data {
		byTask[entry.TaskID] = entry
	}
	return byTask
}

func TestTaskCosts_ACallerReadsTheirOwnTasksAndOnlyAUsageReaderReadsEveryones(t *testing.T) {
	e := newTaskCostEnv(t)
	bob := e.addUser("bob")
	bobs := func(entry *store.SpendLedgerEntry) { entry.UserSub, entry.UserID = nil, &bob }
	e.fileOn("trace-bob", "bob-root", 300, bobs)
	e.fileOn("trace-bob", "bob-sub", 200, bobs)
	e.fileOn("trace-bob", "bob-sub", 0, func(entry *store.SpendLedgerEntry) { bobs(entry); entry.Cost = nil })
	e.fileOn("trace-carol", "carol-root", 900, func(entry *store.SpendLedgerEntry) { entry.UserSub = new("carol") })

	asBob := gwauth.SubjectFields{UserID: "bob", PlatformUserID: bob, Authenticated: true, Scopes: []string{rbac.ScopeActivityRead}}
	own := e.costs(asBob, "trace-bob", "trace-carol")
	if len(own) != 2 {
		t.Fatalf("bob read %+v, want only his two tasks", own)
	}
	if root := own["bob-root"]; root.Cost != "3.0000000000" || root.Calls != 1 || root.UnpricedCalls != 0 || root.TraceID != "trace-bob" {
		t.Errorf("bob-root = %+v, want one priced $3 call", root)
	}
	if sub := own["bob-sub"]; sub.Cost != "2.0000000000" || sub.Calls != 2 || sub.UnpricedCalls != 1 {
		t.Errorf("bob-sub = %+v, want the priced $2 and one unpriced call", sub)
	}
	if strings.Contains(e.logs.String(), msgUsageRead) {
		t.Errorf("logs = %q, want no cross-user audit for an own read", e.logs.String())
	}

	asCarol := gwauth.SubjectFields{UserID: "carol", Authenticated: true}
	if got := e.costs(asCarol, "trace-bob", "trace-carol"); len(got) != 1 || got["carol-root"].Cost != "9.0000000000" {
		t.Errorf("carol read %+v, want only the task filed under her subject", got)
	}

	asReader := gwauth.SubjectFields{UserID: "admin-sub", PlatformUserID: idgen.New(), Authenticated: true, Scopes: []string{rbac.ScopeReadUsage}}
	if got := e.costs(asReader, "trace-bob", "trace-carol"); len(got) != 3 {
		t.Errorf("a usage reader read %+v, want all three tasks", got)
	}
	if logs := e.logs.String(); !strings.Contains(logs, msgUsageRead) || !strings.Contains(logs, "POST "+platpkg.InternalPrefix+taskCostsSuffix) {
		t.Errorf("logs = %q, want the cross-user audit line naming the route that was called", logs)
	}

	partialGlob := gwauth.SubjectFields{UserID: "dave", Authenticated: true, Scopes: []string{"a*:*:read_usage"}}
	if got := e.costs(partialGlob, "trace-bob"); len(got) != 0 {
		t.Errorf("a partial-glob grant read %+v, want nothing", got)
	}
}

func TestTaskCosts_RefusesAnUnidentifiedCallerAndAnUnreadableList(t *testing.T) {
	e := newTaskCostEnv(t)
	someone := gwauth.SubjectFields{UserID: "someone", Authenticated: true}

	if resp := e.post(nil, `{"traceIds":["t"]}`); resp.Code != http.StatusUnauthorized {
		t.Errorf("no identity: status = %d, want 401", resp.Code)
	}
	tooMany, err := json.Marshal(TaskCostsRequest{TraceIDs: make([]string, 101)})
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"too many traces":   string(tooMany),
		"an empty trace id": `{"traceIds":[""]}`,
		"an overlong id":    `{"traceIds":["` + strings.Repeat("x", 65) + `"]}`,
		"an unknown field":  `{"taskIds":["t"]}`,
	} {
		if resp := e.post(&someone, body); resp.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400; body = %s", name, resp.Code, resp.Body.String())
		}
	}
	if got := e.costs(someone); len(got) != 0 {
		t.Errorf("no traces = %+v, want an empty list", got)
	}
	if resp := e.post(&someone, `{"traceIds":[]}`); !strings.Contains(resp.Body.String(), `"data":[]`) {
		t.Errorf("body = %s, want an empty array, not null", resp.Body.String())
	}
}
