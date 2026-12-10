// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package openapi

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

func TestExecuteTool_ABackendErrorStatusCarriesItsCodeAndStatus(t *testing.T) {
	t.Parallel()
	const limit = 512
	cases := map[string]struct {
		status        int
		bodySize      int
		wantCode      string
		wantTruncated bool
	}{
		"unauthorized":          {status: http.StatusUnauthorized, bodySize: 10, wantCode: "DISPATCH_AUTH_REQUIRED"},
		"forbidden":             {status: http.StatusForbidden, bodySize: 10, wantCode: "PERMISSION_DENIED"},
		"gateway_timeout":       {status: http.StatusGatewayTimeout, bodySize: 10, wantCode: "DISPATCH_TIMEOUT"},
		"rate_limited":          {status: http.StatusTooManyRequests, bodySize: 10, wantCode: "RATE_LIMITED"},
		"payment_required":      {status: http.StatusPaymentRequired, bodySize: 10, wantCode: "DISPATCH_BACKEND_4XX"},
		"conflict":              {status: http.StatusConflict, bodySize: 10, wantCode: "DISPATCH_BACKEND_4XX"},
		"server_error":          {status: http.StatusInternalServerError, bodySize: 10, wantCode: "DISPATCH_BACKEND_5XX"},
		"truncated_server_body": {status: http.StatusBadGateway, bodySize: limit * 4, wantCode: "DISPATCH_BACKEND_5XX", wantTruncated: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			srv := httptest.NewUnstartedServer(mux)
			mux.HandleFunc("/spec/", func(w http.ResponseWriter, r *http.Request) {
				op := strings.TrimPrefix(r.URL.Path, "/spec/")
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(respLimitSpec(srv.URL, op, "/data/"+op)))
			})
			mux.HandleFunc("/data/", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(strings.Repeat("x", tc.bodySize)))
			})
			srv.Start()
			t.Cleanup(srv.Close)

			mgr := NewManager(slog.Default(), nil)
			fetch := respLimitDiscoverOne(t, mgr, map[string]any{
				"specification_url": srv.URL + "/spec/fetch",
				"max_response_size": limit,
			})
			result, err := mgr.ExecuteTool(t.Context(), fetch, nil)
			if err != nil {
				t.Fatalf("ExecuteTool: %v", err)
			}
			if result.Status != tool.StatusError {
				t.Fatalf("status = %q, want error", result.Status)
			}
			if result.ErrorCode != tc.wantCode {
				t.Errorf("ErrorCode = %q, want %q", result.ErrorCode, tc.wantCode)
			}
			if got := result.Data[tool.ResponseStatusCodeKey]; got != tc.status {
				t.Errorf("Data[%s] = %v, want %d", tool.ResponseStatusCodeKey, got, tc.status)
			}
			if !strings.HasPrefix(result.Message, "HTTP "+strconv.Itoa(tc.status)+": ") {
				t.Errorf("Message = %q, want it to open with the status", result.Message)
			}
			if got := strings.Contains(result.Message, "body truncated at"); got != tc.wantTruncated {
				t.Errorf("Message = %q, mentions truncation = %v, want %v", result.Message, got, tc.wantTruncated)
			}
		})
	}
}
