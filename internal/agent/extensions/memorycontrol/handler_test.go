// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package memorycontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
)

type failingEraseStore struct{ agentmemory.Store }

func (failingEraseStore) Erase(context.Context, string, time.Time) (int, error) {
	return 0, errors.New("disk full while erasing")
}

func TestStoreFailuresAreLoggedWithTheirCauseAndNoContent(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := agentmemory.NewService(failingEraseStore{agentmemory.NewInMemoryStore()}, logger)
	handlers := Handlers(svc, agentmemory.Config{}, logger)

	_, extErr := handlers[MethodErase](t.Context(), extensions.RequestInfo{UserID: "alice"}, json.RawMessage("null"))
	if extErr == nil || extErr.Code != extensions.CodeInternal {
		t.Fatalf("erase with a failing store = %+v, want an internal error", extErr)
	}
	out := logs.String()
	for _, want := range []string{`"level":"ERROR"`, MethodErase, `"userID":"alice"`, "disk full while erasing"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %q: %s", want, out)
		}
	}
}

func TestExpectedRefusalsAreNotLoggedAsFailures(t *testing.T) {
	t.Parallel()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc := agentmemory.NewService(agentmemory.NewInMemoryStore(), logger)
	handlers := Handlers(svc, agentmemory.Config{}, logger)

	_, extErr := handlers[MethodDelete](t.Context(), extensions.RequestInfo{UserID: "alice"}, json.RawMessage(`{"id":"missing"}`))
	if extErr == nil || extErr.Code != extensions.CodeNotFound {
		t.Fatalf("delete of a missing note = %+v, want not found", extErr)
	}
	if strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Errorf("a not-found answer was logged as an error: %s", logs.String())
	}
}
