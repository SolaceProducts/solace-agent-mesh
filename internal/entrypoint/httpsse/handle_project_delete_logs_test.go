// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

type deleteFixture struct {
	mux     *http.ServeMux
	repo    *store.ProjectRepo
	project *store.Project
	logs    *bytes.Buffer
	handler *projectHandler
}

type goroutineScopedHandler struct {
	slog.Handler
	goroutine string
}

func currentGoroutine() string {
	stack := make([]byte, 64)
	stack = stack[:runtime.Stack(stack, false)]
	fields := strings.Fields(string(stack))
	if len(fields) < 2 {
		return ""
	}
	return fields[1]
}

func (h goroutineScopedHandler) Handle(ctx context.Context, rec slog.Record) error {
	if currentGoroutine() != h.goroutine {
		return nil
	}
	return h.Handler.Handle(ctx, rec)
}

func (h goroutineScopedHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return goroutineScopedHandler{Handler: h.Handler.WithAttrs(attrs), goroutine: h.goroutine}
}

func (h goroutineScopedHandler) WithGroup(name string) slog.Handler {
	return goroutineScopedHandler{Handler: h.Handler.WithGroup(name), goroutine: h.goroutine}
}

func newLogCapture() (*bytes.Buffer, *slog.Logger) {
	logs := &bytes.Buffer{}
	inner := slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})
	return logs, slog.New(goroutineScopedHandler{Handler: inner, goroutine: currentGoroutine()})
}

func installAsDefaultLogger(t *testing.T, logger *slog.Logger) {
	t.Helper()
	previous := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(previous) })
}

func captureAllLogs(t *testing.T) (*bytes.Buffer, *slog.Logger) {
	t.Helper()
	logs, logger := newLogCapture()
	installAsDefaultLogger(t, logger)
	return logs, logger
}

func newDeleteFixture(t *testing.T, agent fakeRPCAgentReply, timeout time.Duration) *deleteFixture {
	t.Helper()
	return newDeleteFixtureWithFlag(t, agent, timeout, true)
}

func newDeleteFixtureNamed(t *testing.T, agent fakeRPCAgentReply, names []string, timeout time.Duration) *deleteFixture {
	t.Helper()
	return newDeleteFixtureBuilt(t, agent, names, timeout, true)
}

func newDeleteFixtureWithFlag(t *testing.T, agent fakeRPCAgentReply, timeout time.Duration, flagOn bool) *deleteFixture {
	t.Helper()
	return newDeleteFixtureBuilt(t, agent, nil, timeout, flagOn)
}

func newDeleteFixtureBuilt(t *testing.T, agent fakeRPCAgentReply, names []string, timeout time.Duration, flagOn bool) *deleteFixture {
	t.Helper()
	adapter, _, _, _, _ := setupTestAdapterWithDB(t)
	core := adapter.core
	switch {
	case agent != nil && len(names) > 0:
		addStaleCards(core, names...)
		startFakeRPCAgentNamed(t, core, names, agent)
	case agent != nil:
		registerMemoryAgent(t, core, agent)
	}
	if flagOn {
		enableAgentMemory(t, core)
	}
	repo := store.NewProjectRepo(core.Store())
	project := &store.Project{Name: "Acme", UserID: memoryAlice}
	if err := repo.Create(t.Context(), project); err != nil {
		t.Fatalf("create project: %v", err)
	}
	logs, logger := captureAllLogs(t)
	ph := &projectHandler{core: core, projectRepo: repo, sessRepo: store.NewSessionRepo(core.Store()),
		logger: logger, memoryTimeout: timeout}
	mux := http.NewServeMux()
	mux.HandleFunc("DELETE /api/v1/projects/{id}", ph.handleDelete)
	return &deleteFixture{mux: mux, repo: repo, project: project, logs: logs, handler: ph}
}

func (f *deleteFixture) delete(t *testing.T, cancelAfter time.Duration) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := reqWithUser(http.MethodDelete, "/api/v1/projects/"+f.project.ID, "", memoryAlice, "")
	if cancelAfter > 0 {
		ctx, cancel := context.WithCancel(req.Context())
		time.AfterFunc(cancelAfter, cancel)
		req = req.WithContext(ctx)
	}
	f.mux.ServeHTTP(rec, req)
	return rec
}

func (f *deleteFixture) records(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(f.logs.String()), "\n") {
		if line == "" {
			continue
		}
		rec := map[string]any{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func (f *deleteFixture) logged(t *testing.T, msg string) map[string]any {
	t.Helper()
	for _, rec := range f.records(t) {
		if rec["msg"] == msg {
			return rec
		}
	}
	return nil
}

func hangingAgent() (fakeRPCAgentReply, func()) {
	release := make(chan struct{})
	return func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		<-release
		return &a2a.Response{Result: struct{}{}}
	}, func() { close(release) }
}

func (f *deleteFixture) alerts(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, rec := range f.records(t) {
		if rec["level"] == "WARN" || rec["level"] == "ERROR" {
			out = append(out, rec)
		}
	}
	return out
}

func TestARefusedProjectDeleteIsLoggedOnceWithTheProjectAndTheStatus(t *testing.T) {
	failing := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
	}
	cases := []struct {
		name       string
		agent      fakeRPCAgentReply
		hangs      bool
		timeout    time.Duration
		wantStatus int
		wantText   string
	}{
		{"the agent fails", failing, false, 0, http.StatusBadGateway, "so the project was kept; try again"},
		{"no memory agent is up", nil, false, 0, http.StatusServiceUnavailable, "while no agent that keeps memory is running"},
		{"the agent never answers", nil, true, 50 * time.Millisecond, http.StatusGatewayTimeout, "so the project was kept; try again"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			agent, release := tc.agent, func() {}
			if tc.hangs {
				agent, release = hangingAgent()
			}
			f := newDeleteFixture(t, agent, tc.timeout)
			t.Cleanup(release)
			resp := f.delete(t, 0)
			if resp.Code != tc.wantStatus {
				t.Fatalf("DELETE = %d, want %d", resp.Code, tc.wantStatus)
			}
			if !strings.Contains(resp.Body.String(), tc.wantText) {
				t.Errorf("refusal body = %s, want it to say %q", resp.Body.String(), tc.wantText)
			}
			alerts := f.alerts(t)
			if len(alerts) != 1 {
				t.Fatalf("a refused delete logged %d Warn or Error lines, want exactly 1: %s", len(alerts), f.logs.String())
			}
			rec := alerts[0]
			if rec["msg"] != "project delete refused, memory not purged" || rec["level"] != "WARN" || rec["projectID"] != f.project.ID || rec["httpStatus"] != float64(tc.wantStatus) {
				t.Errorf("refusal log = %v, want a Warn with the project and %d", rec, tc.wantStatus)
			}
			if _, leaked := rec["userID"]; leaked {
				t.Errorf("refusal log carries the user: %v", rec)
			}
		})
	}
}

func TestADeleteWithTheFlagOffNeverAsksForAPurge(t *testing.T) {
	f := newDeleteFixtureWithFlag(t, nil, 0, false)
	if rec := f.delete(t, 0); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", rec.Code)
	}
	if alerts := f.alerts(t); len(alerts) != 0 {
		t.Errorf("a delete with the flag off logged %v", alerts)
	}
}

func TestADeleteWhoseCallerHasNoMemoryLogsNoWarning(t *testing.T) {
	forbidden := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeForbidden, Message: "no memory"}}
	}
	f := newDeleteFixture(t, forbidden, 0)
	if rec := f.delete(t, 0); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", rec.Code)
	}
	for _, rec := range f.records(t) {
		if rec["level"] == "WARN" || rec["level"] == "ERROR" {
			t.Errorf("an expected skip was logged at %v: %v", rec["level"], rec)
		}
	}
}

func TestAnAgentThatNeverAnswersAnswers504ToTheDeleteWithinTheHandlersOwnTimeout(t *testing.T) {
	agent, release := hangingAgent()
	f := newDeleteFixture(t, agent, 50*time.Millisecond)
	t.Cleanup(release)
	start := time.Now()
	rec := f.delete(t, 0)
	if rec.Code != http.StatusGatewayTimeout {
		t.Fatalf("DELETE with an agent that never answers = %d, want 504; body %s", rec.Code, rec.Body.String())
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("the delete waited %v: the memory call has its own timeout", time.Since(start))
	}
	if kept, err := f.repo.GetByID(t.Context(), f.project.ID); err != nil || kept == nil {
		t.Errorf("project after the 504 = %v, %v; want it kept", kept, err)
	}
}

func TestAClientThatGivesUpMidPurgeLogsOnlyADebugLine(t *testing.T) {
	agent, release := hangingAgent()
	f := newDeleteFixture(t, agent, 0)
	t.Cleanup(release)
	f.delete(t, 100*time.Millisecond)
	if alerts := f.alerts(t); len(alerts) != 0 {
		t.Errorf("a client disconnect was logged as %v", alerts)
	}
	if rec := f.logged(t, "project delete abandoned by the client"); rec == nil || rec["level"] != "DEBUG" {
		t.Errorf("abandoned log = %v; logs: %s", rec, f.logs.String())
	}
}

func TestADeleteWhoseClientLeftBeforeTheStoreFailedIsLoggedAsMainDoesUnlessMemoryWasPurged(t *testing.T) {
	purged := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Result: struct{}{}}
	}
	forbidden := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeForbidden, Message: "no memory"}}
	}
	cases := []struct {
		name       string
		flagOn     bool
		agent      fakeRPCAgentReply
		wantStatus int
		wantAlerts int
	}{
		{"flag off", false, nil, http.StatusInternalServerError, 1},
		{"flag on and the memory purged", true, purged, http.StatusServiceUnavailable, 0},
		{"flag on and the caller has no memory", true, forbidden, http.StatusInternalServerError, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteFixtureWithFlag(t, tc.agent, 0, tc.flagOn)
			req := reqWithUser(http.MethodDelete, "/api/v1/projects/"+f.project.ID, "", memoryAlice, "")
			ctx, cancel := context.WithCancel(req.Context())
			f.handler.softDeleteProject = func(context.Context, string, string) error {
				cancel()
				return context.Canceled
			}
			req = req.WithContext(ctx)
			rec := httptest.NewRecorder()
			f.mux.ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Errorf("DELETE = %d, want %d; body %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			storeErrors := 0
			for _, alert := range f.alerts(t) {
				if alert["msg"] == "soft delete project error" && alert["level"] == "ERROR" {
					storeErrors++
				}
			}
			if storeErrors != tc.wantAlerts {
				t.Errorf("Error lines for the failed soft delete = %d, want %d: %s", storeErrors, tc.wantAlerts, f.logs.String())
			}
			if tc.wantAlerts == 0 && len(f.alerts(t)) != 0 {
				t.Errorf("an abandoned delete logged %v", f.alerts(t))
			}
		})
	}
}

func addStaleMemoryCards(f *deleteFixture, names ...string) {
	for _, name := range names {
		f.handler.core.AgentRegistry().AddOrUpdate(a2a.AgentCard{
			Name:         name,
			Capabilities: a2a.AgentCapabilities{Extensions: []a2a.AgentExtension{{URI: memorycontrol.URI}}},
		})
	}
}

func TestAStaleMemoryCardDoesNotBlockTheDeleteButFourOfThemDo(t *testing.T) {
	purged := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Result: struct{}{}}
	}
	cases := []struct {
		name       string
		stale      []string
		wantStatus int
	}{
		{"one stale card before the live one", []string{"aaa_stale"}, http.StatusNoContent},
		{"two stale cards before the live one", []string{"aaa_stale", "bbb_stale"}, http.StatusNoContent},
		{"more stale cards than the purge tries", []string{"aaa_stale", "bbb_stale", "ccc_stale"}, http.StatusGatewayTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeleteFixture(t, purged, 50*time.Millisecond)
			addStaleMemoryCards(f, tc.stale...)
			if rec := f.delete(t, 0); rec.Code != tc.wantStatus {
				t.Fatalf("DELETE = %d, want %d; body %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			kept, _ := f.repo.GetByID(t.Context(), f.project.ID)
			if deleted := kept == nil; deleted != (tc.wantStatus == http.StatusNoContent) {
				t.Errorf("project deleted = %v after %d, want it kept exactly when the delete was refused", deleted, tc.wantStatus)
			}
		})
	}
}

func TestADeleteWithNoMemoryAgentAtAllSaysSoAndNotToTryAgain(t *testing.T) {
	f := newDeleteFixture(t, nil, 0)
	rec := f.delete(t, 0)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "no agent that keeps memory is running") || strings.Contains(rec.Body.String(), "try again") {
		t.Errorf("DELETE with no memory agent = %d %s, want 503 naming the missing agent and not asking to retry", rec.Code, rec.Body.String())
	}
}

func TestTheMemoryCallTimeoutIsFifteenSeconds(t *testing.T) {
	if memoryRPCTimeout != 15*time.Second {
		t.Errorf("memoryRPCTimeout = %v, want 15s", memoryRPCTimeout)
	}
}
