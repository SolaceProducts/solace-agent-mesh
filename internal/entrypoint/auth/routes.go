// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package auth

import (
	"encoding/json"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/httputil"
)

func RegisterAuthRoutes(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/auth/logout", httputil.RequireJSONMiddleware(http.HandlerFunc(handleLogout)))

	mux.HandleFunc("GET /api/v1/auth/login", handleNotImplemented)
	mux.HandleFunc("GET /api/v1/auth/callback", handleNotImplemented)
	mux.Handle("POST /api/v1/auth/refresh", httputil.RequireJSONMiddleware(http.HandlerFunc(handleNotImplemented)))
}

func handleLogout(w http.ResponseWriter, _ *http.Request) {
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": "Logged out successfully",
	})
}

func handleNotImplemented(w http.ResponseWriter, _ *http.Request) {
	writeAuthJSON(w, http.StatusNotImplemented, map[string]any{
		"message":           "Authentication not configured on this entrypoint.",
		"validationDetails": nil,
	})
}

func writeAuthJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
