// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package notify

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

const notifyGuardRefusal = "cross-site request refused"

func TestHandlerRefusesCrossSitePlainTextWrites(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	brk := broker.NewDevBroker()
	if err := brk.Connect(ctx); err != nil {
		t.Fatalf("DevBroker.Connect() = %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(ctx) })
	core := NewNotifyCore(map[string]any{"namespace": "test-ns", "cors_allowed_origins": []any{"https://sam.example.com"}}, NotifyExtensions{})
	core.SetServices(runtime.NewRuntime(brk, nil, runtime.WithLogger(slog.Default())).Services())
	if err := core.Init(ctx, nil); err != nil {
		t.Fatalf("NotifyCore.Init() = %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(ctx) })

	for name, tc := range map[string]struct {
		origin, fetchSite, contentType string
		wantRefused                    bool
	}{
		"cross-site text/plain form":    {"https://attacker.example.net", "cross-site", "text/plain", true},
		"sibling-site text/plain form":  {"https://evil.example.com", "same-site", "text/plain", true},
		"configured web UI, text/plain": {"https://sam.example.com", "same-site", "text/plain", false},
		"cross-site JSON (preflighted)": {"https://attacker.example.net", "cross-site", "application/json", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/notify", strings.NewReader(`{"message":"hi"}`))
			req.Header.Set("Content-Type", tc.contentType)
			req.Header.Set("Origin", tc.origin)
			req.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			rr := httptest.NewRecorder()
			core.handler.ServeHTTP(rr, req)

			refused := rr.Code == http.StatusForbidden && strings.Contains(rr.Body.String(), notifyGuardRefusal)
			if refused != tc.wantRefused {
				t.Errorf("POST /api/v1/notify (%s from %s, Sec-Fetch-Site %s) refused by the origin guard = %v, want %v; status %d, body %s",
					tc.contentType, tc.origin, tc.fetchSite, refused, tc.wantRefused, rr.Code, rr.Body.String())
			}
		})
	}
}
