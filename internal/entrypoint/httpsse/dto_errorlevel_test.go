// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
)

type levelByErrorID struct {
	mu     sync.Mutex
	levels map[string]slog.Level
}

func (h *levelByErrorID) Enabled(context.Context, slog.Level) bool { return true }

func (h *levelByErrorID) Handle(_ context.Context, r slog.Record) error {
	var errID string
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == "errorId" {
			errID = a.Value.String()
			return false
		}
		return true
	})
	if errID == "" {
		return nil
	}
	h.mu.Lock()
	h.levels[errID] = r.Level
	h.mu.Unlock()
	return nil
}

func (h *levelByErrorID) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *levelByErrorID) WithGroup(string) slog.Handler      { return h }

func TestWriteErrorLogLevel(t *testing.T) {
	capture := &levelByErrorID{levels: map[string]slog.Level{}}
	prev := slog.Default()
	slog.SetDefault(slog.New(capture))
	t.Cleanup(func() { slog.SetDefault(prev) })

	cases := []struct {
		name   string
		errID  string
		status int
		want   slog.Level
	}{
		{"bad request", "errid-400", 400, slog.LevelWarn},
		{"not found", "errid-404", 404, slog.LevelWarn},
		{"conflict", "errid-409", 409, slog.LevelWarn},
		{"server error", "errid-500", 500, slog.LevelError},
		{"client closed request", "errid-499", statusClientClosed, slog.LevelDebug},
	}
	for _, tc := range cases {
		writeErrorWithID(httptest.NewRecorder(), tc.status, "boom", tc.errID)
	}

	capture.mu.Lock()
	defer capture.mu.Unlock()
	for _, tc := range cases {
		if got := capture.levels[tc.errID]; got != tc.want {
			t.Errorf("status %d (%s): logged at %v, want %v", tc.status, tc.name, got, tc.want)
		}
	}
}

func TestServerFailureWhenClientIsGone(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		err        error
		wantStatus int
		wantError  bool
	}{
		{"client canceled", context.Canceled, statusClientClosed, false},
		{"client canceled mid query", fmt.Errorf("TaskRepo.Search: %w", context.Canceled), statusClientClosed, false},
		{"server error", errors.New("connection refused"), http.StatusInternalServerError, true},
		{"server deadline", fmt.Errorf("TaskRepo.Search: %w", context.DeadlineExceeded), http.StatusInternalServerError, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handlerLogger, handlerLogs := newCapturingLogger()
			rec := httptest.NewRecorder()
			writeInternalError(rec, handlerLogger, msgInternalErr, "search tasks error", tc.err)
			if rec.Code != tc.wantStatus {
				t.Errorf("writeInternalError status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if got := strings.Contains(handlerLogs.String(), "level=ERROR"); got != tc.wantError {
				t.Errorf("writeInternalError logged ERROR = %v, want %v: %q", got, tc.wantError, handlerLogs.String())
			}

			failureLogger, failureLogs := newCapturingLogger()
			fail := logFailure(failureLogger, http.StatusInternalServerError, sessionListFailedMsg, "list sessions", tc.err)
			if fail.status != tc.wantStatus {
				t.Errorf("logFailure status = %d, want %d", fail.status, tc.wantStatus)
			}
			if got := strings.Contains(failureLogs.String(), "level=ERROR"); got != tc.wantError {
				t.Errorf("logFailure logged ERROR = %v, want %v: %q", got, tc.wantError, failureLogs.String())
			}
		})
	}
}

func TestSearchTasksWhenClientCancels(t *testing.T) {
	adapter, core, _, _, _ := setupTestAdapterWithDB(t)
	logger, logs := newCapturingLogger()
	th := &taskHandler{
		core:      adapter.core,
		taskRepo:  store.NewTaskRepo(core.Store()),
		eventRepo: store.NewTaskEventRepo(core.Store()),
		sessRepo:  store.NewSessionRepo(core.Store()),
		logger:    logger,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/tasks", th.handleList)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/tasks", nil))

	if rec.Code != statusClientClosed {
		t.Errorf("status = %d, want %d", rec.Code, statusClientClosed)
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Errorf("a client that went away was logged at ERROR: %q", logs.String())
	}
}
