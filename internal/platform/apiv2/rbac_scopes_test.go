// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

func scopeStrings(entries []ScopeCatalogEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Scope
	}
	return out
}

func TestScopes_ListPagingAndFilters(t *testing.T) {
	t.Setenv(features.EnvVarName(features.KeyObservabilityAgent), "true")
	t.Setenv(features.EnvVarName(features.KeyNotifyService), "true")
	api := newRBACAPI(t)
	list := func(query string) ([]ScopeCatalogEntry, int) {
		t.Helper()
		rec := api.call(http.MethodGet, "/rbac/scopes?"+query, nil)
		expectStatus(t, rec, http.StatusOK)
		page := decodeList[ScopeCatalogEntry](t, rec)
		return page.Data, page.Meta.Pagination.Count
	}

	all, total := list("pageSize=100")
	if want := len(rbac.Catalog()); total != want {
		t.Fatalf("total %d, want %d catalog scopes", total, want)
	}
	if !slices.IsSorted(scopeStrings(all)) {
		t.Errorf("default order is not scope ascending: %v", scopeStrings(all))
	}

	byName, _ := list("pageSize=100&sort=name:desc")
	for i := 1; i < len(byName); i++ {
		if strings.ToLower(byName[i-1].Name) < strings.ToLower(byName[i].Name) {
			t.Fatalf("name desc out of order at %d: %q before %q", i, byName[i-1].Name, byName[i].Name)
		}
	}

	agents, agentTotal := list("pageSize=100&category=agent")
	if agentTotal == 0 || agentTotal >= total {
		t.Errorf("category=agent matched %d of %d", agentTotal, total)
	}
	for _, e := range agents {
		if !strings.HasPrefix(e.Scope, "agent:") {
			t.Errorf("category=agent returned %q", e.Scope)
		}
	}

	found, foundTotal := list("pageSize=100&search=INVOKE")
	if foundTotal == 0 || foundTotal >= total {
		t.Errorf("search matched %d of %d", foundTotal, total)
	}
	for _, e := range found {
		if !strings.Contains(strings.ToLower(e.Scope+" "+e.Name), "invoke") {
			t.Errorf("search=INVOKE returned %+v", e)
		}
	}

	first, _ := list("pageSize=5")
	second, _ := list("pageSize=5&pageNumber=2")
	if len(first) != 5 || len(second) == 0 || first[0].Scope == second[0].Scope {
		t.Errorf("page 1 %v and page 2 %v should differ", scopeStrings(first), scopeStrings(second))
	}
	if past, _ := list("pageSize=5&pageNumber=1000"); len(past) != 0 {
		t.Errorf("page past the end = %v, want []", scopeStrings(past))
	}

	var raw struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(api.call(http.MethodGet, "/rbac/scopes", nil).Body.Bytes(), &raw); err != nil || len(raw.Data) == 0 {
		t.Fatalf("decode raw list: %v", err)
	}
	for _, key := range []string{"scope", "name", "description", "resourceName", "sensitive", "elevated", "featureEnabled"} {
		if _, ok := raw.Data[0][key]; !ok {
			t.Errorf("entry lacks key %q: %v", key, raw.Data[0])
		}
	}
	type tags struct{ sensitive, elevated bool }
	listed := map[string]tags{}
	for _, e := range all {
		listed[e.Scope] = tags{e.Sensitive, e.Elevated}
	}
	wantTags := map[string]tags{
		rbac.ScopeActivityRead:         {sensitive: true},
		rbac.ScopeReadUsage:            {sensitive: true},
		rbac.ScopeBudgetUpdate:         {elevated: true},
		rbac.ScopeEntrypointCreate:     {elevated: true},
		rbac.ScopeWebuiSettingsUpdate:  {elevated: true},
		rbac.ScopeSkillUpdate:          {},
		rbac.ScopeAgentReadFeedbackAny: {},
		rbac.ScopeConnectorRead:        {},
	}
	for scope, want := range wantTags {
		if got, ok := listed[scope]; !ok || got != want {
			t.Errorf("%s: listed %v, tags %+v; want listed, tags %+v", scope, ok, got, want)
		}
	}
	if raw.Data[0]["resourceName"] != nil {
		t.Errorf("resourceName on a template = %v, want null", raw.Data[0]["resourceName"])
	}

	expectDetail(t, api.call(http.MethodGet, "/rbac/scopes?expand=bogus", nil), http.StatusUnprocessableEntity, "expand")
	expectDetail(t, api.call(http.MethodGet, "/rbac/scopes?sort=bogus:asc", nil), http.StatusUnprocessableEntity, "sort")
}

func TestScopes_ExpandResourceScopes(t *testing.T) {
	api, _ := newAWEAPI(t)
	agent := createAgent(api, "Scope catalog agent")

	base := decodeList[ScopeCatalogEntry](t, api.call(http.MethodGet, "/rbac/scopes?pageSize=100", nil))
	rec := api.call(http.MethodGet, "/rbac/scopes?pageSize=100&expand=resourceScopes&search=Scope%20catalog%20agent", nil)
	expectStatus(t, rec, http.StatusOK)
	expanded := decodeList[ScopeCatalogEntry](t, rec)
	if len(expanded.Data) == 0 {
		t.Fatalf("expand=resourceScopes found no entry for agent %s", agent.ID)
	}
	sensitiveByVerb := map[string]bool{}
	for _, e := range expanded.Data {
		if e.ResourceName == nil || *e.ResourceName != "Scope catalog agent" || strings.Contains(e.Scope, "*") {
			t.Errorf("per-instance entry %+v", e)
		}
		if category, rest, _ := strings.Cut(e.Scope, ":"); category == "agent" {
			_, verb, _ := strings.Cut(rest, ":")
			sensitiveByVerb[verb] = e.Sensitive
		}
	}
	for verb, want := range map[string]bool{"read_trace": true, "read_feedback": false, "invoke": false} {
		if got, listed := sensitiveByVerb[verb]; !listed || got != want {
			t.Errorf("agent instance %s: listed %v, sensitive %v; want listed, sensitive %v", verb, listed, got, want)
		}
	}

	all := decodeList[ScopeCatalogEntry](t, api.call(http.MethodGet, "/rbac/scopes?pageSize=1&expand=resourceScopes", nil))
	if all.Meta.Pagination.Count < base.Meta.Pagination.Count+len(expanded.Data) {
		t.Errorf("expanded total %d, want at least %d base + %d instance scopes",
			all.Meta.Pagination.Count, base.Meta.Pagination.Count, len(expanded.Data))
	}
}

func TestScopes_MarksScopesOfAFeatureThatIsOff(t *testing.T) {
	enabledByCategory := func(on bool) map[string]bool {
		t.Helper()
		t.Setenv(features.EnvVarName(features.KeyObservabilityAgent), strconv.FormatBool(on))
		t.Setenv(features.EnvVarName(features.KeyNotifyService), strconv.FormatBool(on))
		t.Setenv(features.EnvVarName(features.KeyAgentMemory), strconv.FormatBool(on))
		t.Setenv(features.EnvVarName(features.KeyEventCatalog), strconv.FormatBool(on))
		api := newRBACAPI(t)
		found := map[string]bool{}
		for _, e := range decodeList[ScopeCatalogEntry](t, api.call(http.MethodGet, "/rbac/scopes?pageSize=100", nil)).Data {
			category, _, _ := strings.Cut(e.Scope, ":")
			switch category {
			case "analytics", "notify", "memory", "event_catalog", "rbac":
				found[category] = e.FeatureEnabled
			}
		}
		return found
	}

	for _, on := range []bool{false, true} {
		got := enabledByCategory(on)
		want := map[string]bool{"analytics": on, "notify": on, "memory": on, "event_catalog": on, "rbac": true}
		if !maps.Equal(got, want) {
			t.Errorf("features on=%v: featureEnabled by category = %v, want %v", on, got, want)
		}
	}
}

func TestScopes_RBACFlagOffIs404(t *testing.T) {
	t.Setenv(features.EnvVarName("rbac"), "false")
	api := newRBACAPI(t)
	expectStatus(t, api.call(http.MethodGet, "/rbac/scopes", nil), http.StatusNotFound)
	expectStatus(t, api.call(http.MethodGet, "/rbac/roles", nil), http.StatusOK)
}

func TestScopes_Scopes(t *testing.T) {
	api := newRBACAPI(t)
	expectStatus(t, api.call(http.MethodGet, "/rbac/scopes", nil, rbac.ScopeRBACRead), http.StatusOK)
	expectStatus(t, api.call(http.MethodGet, "/rbac/scopes", nil, rbac.ScopeConnectorRead), http.StatusForbidden)
}
