// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"

	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

func TestCORS_ExposesLocation(t *testing.T) {
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
	core := NewPlatformCore(map[string]any{
		"namespace":            "test-ns",
		"database_url":         "sqlite:///" + filepath.Join(t.TempDir(), "platform.db"),
		"cors_allowed_origins": []any{"http://desktop.example"},
	}, ExtensionPoints{})
	core.SetServices(runtime.NewRuntime(brk, nil).Services())
	if err := core.Init(t.Context(), nil); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/health", nil)
	req.Header.Set("Origin", "http://desktop.example")
	rec := httptest.NewRecorder()
	core.Handler().ServeHTTP(rec, req)

	if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "Location" {
		t.Errorf("Access-Control-Expose-Headers = %q, want Location", got)
	}
}

func TestThePlatformRefusesACrossSiteFormPost(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		origin       string
		secFetchSite string
		wantRefused  bool
	}{
		"form from another site":       {"http://evil.example", "cross-site", true},
		"form from a sibling site":     {"http://sibling.example", "same-site", true},
		"form from an allowed origin":  {"http://desktop.example", "cross-site", false},
		"form from the platform's own": {"", "same-origin", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			brk := broker.NewDevBroker()
			if err := brk.Connect(t.Context()); err != nil {
				t.Fatalf("Connect() = %v", err)
			}
			t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
			core := NewPlatformCore(map[string]any{
				"namespace":            "test-ns",
				"database_url":         "sqlite:///" + filepath.Join(t.TempDir(), "platform.db"),
				"cors_allowed_origins": []any{"http://desktop.example"},
			}, ExtensionPoints{})
			core.SetServices(runtime.NewRuntime(brk, nil).Services())
			if err := core.Init(t.Context(), nil); err != nil {
				t.Fatalf("Init() = %v", err)
			}

			req := httptest.NewRequest(http.MethodPost, "/api/v1/platform/agents", strings.NewReader("{}"))
			req.Header.Set("Content-Type", "text/plain")
			req.Header.Set("Sec-Fetch-Site", tc.secFetchSite)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			rec := httptest.NewRecorder()
			core.Handler().ServeHTTP(rec, req)

			if refused := rec.Code == http.StatusForbidden && strings.Contains(rec.Body.String(), "cross-site request refused"); refused != tc.wantRefused {
				t.Errorf("POST text/plain from %q (%s) = %d %s, refused by the origin guard = %v, want %v", tc.origin, tc.secFetchSite, rec.Code, rec.Body.String(), refused, tc.wantRefused)
			}
			if !tc.wantRefused {
				return
			}
			var body apicontract.ErrorBody
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.ErrorID == "" {
				t.Errorf("POST text/plain from %q refusal body = %s (decode error %v), want the platform envelope with an errorId", tc.origin, rec.Body.String(), err)
			}
		})
	}
}
