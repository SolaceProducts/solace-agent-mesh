// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
)

func logRecords(t *testing.T, logs *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(logs.String()), "\n") {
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

func alertsIn(records []map[string]any) []map[string]any {
	var out []map[string]any
	for _, rec := range records {
		if rec["level"] == "WARN" || rec["level"] == "ERROR" {
			out = append(out, rec)
		}
	}
	return out
}

func TestAMemoryRouteLogsEachServerFailureOnceAndNeverAnErrorForAnExpectedOne(t *testing.T) {
	failing := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeInternal, Message: "store is down"}}
	}
	paths := map[string]string{"v1": pathMemories, "v2": memoryRoutesV2Prefix + "/memories"}
	cases := []struct {
		name       string
		agent      fakeRPCAgentReply
		wantStatus int
		wantLevel  string
		wantMsg    string
	}{
		{"the agent fails", failing, http.StatusBadGateway, "WARN", "agent memory call failed"},
		{"no memory agent is running", nil, http.StatusServiceUnavailable, "WARN", "agent memory call refused"},
	}
	for version, target := range paths {
		for _, tc := range cases {
			t.Run(version+" "+tc.name, func(t *testing.T) {
				logs, logger := newLogCapture()
				mux, _ := memorySetupLogged(t, tc.agent, logger)
				installAsDefaultLogger(t, logger)
				logs.Reset()
				rec := serveMemory(t, mux, memoryAlice, http.MethodGet, target, "")
				if rec.Code != tc.wantStatus {
					t.Fatalf("GET %s = %d, want %d; body %s", target, rec.Code, tc.wantStatus, rec.Body.String())
				}
				alerts := alertsIn(logRecords(t, logs))
				if len(alerts) == 1 && tc.wantStatus == http.StatusBadGateway && alerts[0]["error"] == nil {
					t.Errorf("the failed-call line carries no cause: %v", alerts[0])
				}
				if len(alerts) != 1 || alerts[0]["level"] != tc.wantLevel || alerts[0]["msg"] != tc.wantMsg {
					t.Errorf("a %d on %s logged %v, want exactly one %s line saying %q", tc.wantStatus, version, alerts, tc.wantLevel, tc.wantMsg)
				}
			})
		}
	}
}

func TestAClientThatGivesUpOnAMemoryRouteLogsNoWarningOrError(t *testing.T) {
	paths := map[string]string{"v1": pathMemories, "v2": memoryRoutesV2Prefix + "/memories"}
	for version, target := range paths {
		t.Run(version, func(t *testing.T) {
			agent, release := hangingAgent()
			logs, logger := newLogCapture()
			mux, _ := memorySetupLogged(t, agent, logger)
			t.Cleanup(release)
			installAsDefaultLogger(t, logger)
			logs.Reset()
			req := reqWithUser(http.MethodGet, target, "", memoryAlice, "")
			ctx, cancel := context.WithCancel(req.Context())
			time.AfterFunc(100*time.Millisecond, cancel)
			mux.ServeHTTP(httptest.NewRecorder(), req.WithContext(ctx))
			records := logRecords(t, logs)
			if alerts := alertsIn(records); len(alerts) != 0 {
				t.Errorf("a client disconnect on %s was logged as %v", version, alerts)
			}
			abandoned := 0
			for _, rec := range records {
				if rec["level"] == "DEBUG" && rec["msg"] == "agent memory call abandoned by the client" && rec["errorId"] != nil {
					abandoned++
				}
			}
			if abandoned != 1 {
				t.Errorf("abandoned-call Debug lines on %s = %d, want 1 carrying an errorId", version, abandoned)
			}
		})
	}
}

func TestAnAgentRefusalOnAMemoryRouteLogsTheGenericLineOnce(t *testing.T) {
	notFound := func(*a2a.Request, a2a.UserProperties) *a2a.Response {
		return &a2a.Response{Error: &a2a.Error{Code: extensions.CodeNotFound, Message: "gone"}}
	}
	for version, target := range map[string]string{"v1": pathMemories} {
		t.Run(version, func(t *testing.T) {
			logs, logger := newLogCapture()
			mux, _ := memorySetupLogged(t, notFound, logger)
			installAsDefaultLogger(t, logger)
			logs.Reset()
			rec := serveMemory(t, mux, memoryAlice, http.MethodGet, target, "")
			alerts := alertsIn(logRecords(t, logs))
			if rec.Code != http.StatusNotFound || len(alerts) != 1 || alerts[0]["msg"] != "http error response" || alerts[0]["errorId"] != bodyErrorID(t, rec.Body.String()) {
				t.Errorf("a 4xx from the agent = %d with %v, want one generic line carrying the response's errorId", rec.Code, alerts)
			}
		})
	}
}
