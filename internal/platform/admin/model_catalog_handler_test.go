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

	"github.com/google/go-cmp/cmp"

	gwauth "github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/modelcatalog"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const modelCatalogTestTable = `{"sourceCommit": "0123456789abcdef0123456789abcdef01234567", "dataAsOf": "2026-11-20T08:30:00Z", "providers": {
  "openai": {"models": {
    "gpt-4o": {"cost": {"input": 2.5, "output": 10, "cache_read": 1.25}, "limit": {"context": 128000, "input": 100000}}
  }},
  "gateway": {"models": {
    "typesafe-ai/jev-1.13.0": {"type": "decision", "cost": {"input": 0.042, "output": 0}, "limit": {"context": 32000}}
  }}
}}`

func getModelCatalogEntry(t *testing.T, tableJSON, query string, scopes ...string) *httptest.ResponseRecorder {
	t.Helper()
	var table modelcatalog.Table
	if err := json.Unmarshal([]byte(tableJSON), &table); err != nil {
		t.Fatalf("json.Unmarshal(table) error: %v", err)
	}
	mux := http.NewServeMux()
	registerModelCatalogRoute(mux, modelcatalog.Of(table))
	req := httptest.NewRequest(http.MethodGet, platpkg.InternalPrefix+modelCatalogEntrySuffix+"?"+query, nil)
	req = req.WithContext(gwauth.ContextWithSubject(req.Context(), gwauth.NewTestSubject(gwauth.SubjectFields{Scopes: scopes})))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestModelCatalogEntry_CarriesThePricesAndLimitTheTableLists(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		table string
		query string
		want  string
	}{
		{
			name:  "a model with a cache-read rate only prices cache writes at the input rate, and its input limit wins over its context limit",
			table: modelCatalogTestTable,
			query: "provider=openai&modelName=gpt-4o&modelType=chat",
			want:  `{"dataAsOf":"2026-11-20T08:30:00.000000+00:00","catalogModelId":"openai/gpt-4o","pricing":{"input":"2.5","output":"10","cacheRead":"1.25","cacheWrite":"2.5"},"maxInputTokens":100000}`,
		},
		{
			name:  "a model type of decision finds a model only another provider lists, with a free output rate and no context window",
			table: modelCatalogTestTable,
			query: "provider=openai&modelName=jev-1.13.0&modelType=decision",
			want:  `{"dataAsOf":"2026-11-20T08:30:00.000000+00:00","catalogModelId":"gateway/typesafe-ai/jev-1.13.0","pricing":{"input":"0.042","output":"0","cacheRead":null,"cacheWrite":null},"maxInputTokens":null}`,
		},
		{
			name:  "a table with no date sends an empty date",
			table: `{"providers": {"openai": {"models": {"gpt-4o": {"limit": {"context": 128000}}}}}}`,
			query: "provider=openai&modelName=gpt-4o",
			want:  `{"dataAsOf":"","catalogModelId":"openai/gpt-4o","pricing":null,"maxInputTokens":128000}`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := getModelCatalogEntry(t, tc.table, tc.query, rbac.ScopeModelConfigCreate)
			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s?%s = %d, want 200; body %s", modelCatalogEntrySuffix, tc.query, rec.Code, rec.Body.String())
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.want {
				t.Errorf("GET %s?%s body = %s, want %s", modelCatalogEntrySuffix, tc.query, got, tc.want)
			}
		})
	}
}

func TestModelCatalogEntry_Is404ForAModelTheTableDoesNotList(t *testing.T) {
	t.Parallel()
	const query = "provider=openai&modelName=no-such-model"
	rec := getModelCatalogEntry(t, modelCatalogTestTable, query, rbac.ScopeModelConfigCreate)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET %s?%s = %d, want 404; body %s", modelCatalogEntrySuffix, query, rec.Code, rec.Body.String())
	}
	if got := decodeErrorEnvelope(t, rec).Message; got != msgCatalogNoEntry {
		t.Errorf("GET %s?%s message = %q, want %q", modelCatalogEntrySuffix, query, got, msgCatalogNoEntry)
	}
}

func TestModelCatalogEntry_RejectsAnIncompleteQuery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		query       string
		wantDetails map[string][]string
	}{
		{name: "no provider", query: "modelName=gpt-4o", wantDetails: map[string][]string{"provider": {"required"}}},
		{name: "a model name of spaces only", query: "provider=openai&modelName=%20", wantDetails: map[string][]string{"modelName": {"required"}}},
		{name: "neither", query: "", wantDetails: map[string][]string{"provider": {"required"}, "modelName": {"required"}}},
		{name: "a model type that is neither chat nor decision", query: "provider=openai&modelName=gpt-4o&modelType=embedding", wantDetails: map[string][]string{"modelType": {"must be chat or decision"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := getModelCatalogEntry(t, modelCatalogTestTable, tc.query, rbac.ScopeModelConfigCreate)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("GET %s?%s = %d, want 422; body %s", modelCatalogEntrySuffix, tc.query, rec.Code, rec.Body.String())
			}
			if diff := cmp.Diff(tc.wantDetails, decodeErrorEnvelope(t, rec).ValidationDetails); diff != "" {
				t.Errorf("GET %s?%s validationDetails mismatch (-want +got):\n%s", modelCatalogEntrySuffix, tc.query, diff)
			}
		})
	}
}

func TestModelCatalogEntry_TakesEitherModelWriteScope(t *testing.T) {
	t.Parallel()
	const query = "provider=openai&modelName=gpt-4o"
	tests := []struct {
		scope string
		want  int
	}{
		{scope: rbac.ScopeModelConfigCreate, want: http.StatusOK},
		{scope: rbac.ScopeModelConfigUpdate, want: http.StatusOK},
		{scope: rbac.ScopeModelConfigRead, want: http.StatusForbidden},
	}
	for _, tc := range tests {
		t.Run(tc.scope, func(t *testing.T) {
			t.Parallel()
			if rec := getModelCatalogEntry(t, modelCatalogTestTable, query, tc.scope); rec.Code != tc.want {
				t.Errorf("GET %s?%s with %s = %d, want %d; body %s", modelCatalogEntrySuffix, query, tc.scope, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
