// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"net/http"
	"slices"
	"strconv"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

type liveAgentIdentity struct {
	user    *store.User
	role    *store.RBACRole
	grantID string
	scopes  []string
}

func seedLiveAgentIdentity(t *testing.T, db *store.DB) liveAgentIdentity {
	t.Helper()
	sub := rbac.LiveAgentPrincipal(idgen.New())
	user := seedSystemUser(t, store.NewUsersRepo(db), sub)
	repo := store.NewRBACRepo(db)
	role := &store.RBACRole{Name: sub, CreatedBy: "test", UpdatedBy: "test"}
	scopes := []string{rbac.AgentInvokeScope(idgen.New())}
	if err := repo.CreateRole(t.Context(), role, scopes, nil); err != nil {
		t.Fatalf("seed the Live Agent's role: %v", err)
	}
	grantID, err := repo.AddUserRoleWithSubject(t.Context(), user.ID, role.ID, "test",
		store.RoleGrantSubject{Type: "sub", Value: sub, Issuer: rbac.SystemUserIssuer})
	if err != nil {
		t.Fatalf("grant the Live Agent's role: %v", err)
	}
	return liveAgentIdentity{user: user, role: role, grantID: grantID, scopes: scopes}
}

func seedPerson(t *testing.T, db *store.DB, name string) *store.User {
	t.Helper()
	email := name + "@example.com"
	u := &store.User{
		Issuer: "https://idp.example.com", Sub: name, Email: &email,
		ProvisionedVia: rbac.ProvisionedViaJIT, Source: "oidc", CreatedBy: "test", UpdatedBy: "test",
	}
	if err := store.NewUsersRepo(db).UpsertUser(t.Context(), u, nil); err != nil {
		t.Fatalf("seed %s: %v", name, err)
	}
	return u
}

func TestLiveAgentNamespace_IsReservedWhetherOrNotLiveAgentsIsOn(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run("live_agents="+strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv(features.EnvVarName(features.KeyLiveAgents), strconv.FormatBool(enabled))
			core, deps := newTestCore(t)
			api := newAPIClient(t, core)
			liveAgent := seedLiveAgentIdentity(t, deps.DB)
			bob := seedPerson(t, deps.DB, "bob")
			other := expectCreated[Role](t, api.call(http.MethodPost, "/rbac/roles",
				map[string]any{"name": "helpers", "scopes": []string{rbac.ScopeAgentInvokeAny}}), "rbac/roles")
			liveAgentAccount := "/rbac/serviceAccounts/" + liveAgent.user.ID

			for _, tc := range []struct {
				name   string
				method string
				path   string
				body   any
				status int
				field  string
			}{
				{"create a service account in the namespace", http.MethodPost, "/rbac/serviceAccounts",
					map[string]any{"name": "live-agent-" + idgen.New(), "roleIds": []string{other.ID}}, http.StatusUnprocessableEntity, "name"},
				{"create a service account whose name differs only in case", http.MethodPost, "/rbac/serviceAccounts",
					map[string]any{"name": "Live-Agent-lookalike", "roleIds": []string{other.ID}}, http.StatusUnprocessableEntity, "name"},
				{"change the Live Agent's service account", http.MethodPut, liveAgentAccount,
					map[string]any{"roleIds": []string{other.ID}}, http.StatusConflict, ""},
				{"delete the Live Agent's service account", http.MethodDelete, liveAgentAccount, nil, http.StatusConflict, ""},
				{"grant the Live Agent's subject another role", http.MethodPost, "/rbac/grants",
					map[string]any{"subject": map[string]any{"type": "sub", "value": liveAgent.user.Sub, "issuer": rbac.SystemUserIssuer}, "roleId": other.ID},
					http.StatusConflict, ""},
				{"create a role in the namespace", http.MethodPost, "/rbac/roles",
					map[string]any{"name": rbac.LiveAgentPrincipal(idgen.New())}, http.StatusUnprocessableEntity, "name"},
				{"widen the Live Agent's role", http.MethodPut, "/rbac/roles/" + liveAgent.role.ID,
					map[string]any{"name": liveAgent.role.Name, "scopes": []string{"*:*:*"}}, http.StatusConflict, ""},
				{"delete the Live Agent's role", http.MethodDelete, "/rbac/roles/" + liveAgent.role.ID, nil, http.StatusConflict, ""},
				{"grant the Live Agent's role to a person", http.MethodPost, "/rbac/grants",
					map[string]any{"subject": map[string]any{"type": "email", "value": *bob.Email}, "roleId": liveAgent.role.ID},
					http.StatusUnprocessableEntity, "roleId"},
				{"inherit the Live Agent's role", http.MethodPost, "/rbac/roles",
					map[string]any{"name": "wider", "inherits": []string{liveAgent.role.ID}}, http.StatusUnprocessableEntity, "inherits"},
				{"replace the Live Agent's grants", http.MethodPut, "/users/" + liveAgent.user.ID + "/roleGrants",
					map[string]any{"roleIds": []string{other.ID}}, http.StatusConflict, ""},
				{"give a person the Live Agent's role", http.MethodPut, "/users/" + bob.ID + "/roleGrants",
					map[string]any{"roleIds": []string{liveAgent.role.ID}}, http.StatusUnprocessableEntity, "roleIds"},
				{"make the Live Agent's role a default", http.MethodPut, "/rbac/defaultRoles",
					map[string]any{"roleIds": []string{liveAgent.role.ID}}, http.StatusUnprocessableEntity, "roleIds"},
				{"delete the Live Agent's grant", http.MethodDelete, "/rbac/grants/" + liveAgent.grantID, nil, http.StatusConflict, ""},
			} {
				t.Run(tc.name, func(t *testing.T) {
					rec := api.call(tc.method, tc.path, tc.body)
					if tc.field != "" {
						expectDetail(t, rec, tc.status, tc.field)
						return
					}
					expectStatus(t, rec, tc.status)
				})
			}

			_, scopes, _, err := store.NewRBACRepo(deps.DB).GetRoleByID(t.Context(), liveAgent.role.ID)
			if err != nil || !slices.Equal(scopes, liveAgent.scopes) {
				t.Errorf("after the refused writes the Live Agent's role holds %v (%v), want %v", scopes, err, liveAgent.scopes)
			}
			for _, role := range decodeList[Role](t, api.call(http.MethodGet, "/rbac/roles?pageSize=100", nil)).Data {
				if role.ID == liveAgent.role.ID {
					t.Errorf("the role list shows the Live Agent's role %s", role.Name)
				}
			}
			for _, account := range decodeList[ServiceAccount](t, api.call(http.MethodGet, "/rbac/serviceAccounts?pageSize=100", nil)).Data {
				if account.ID == liveAgent.user.ID {
					t.Errorf("the service account list shows the Live Agent's identity %s", account.Name)
				}
			}
		})
	}
}

func TestLiveAgentNamespace_TheIdentityCannotOwnAnAPIKey(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run("live_agents="+strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv(features.EnvVarName(features.KeyLiveAgents), strconv.FormatBool(enabled))
			core, deps := newTestCore(t)
			liveAgent := seedLiveAgentIdentity(t, deps.DB)
			svc := entplatform.NewAPIKeyService(store.NewAPIKeysRepo(deps.DB), store.NewUsersRepo(deps.DB), ownerScopes(liveAgent.scopes), "default_rbac", core.Logger())
			keys := &apiKeyAPI{t: t, mux: http.NewServeMux()}
			register(keys.mux, core, false, apiKeyRoutes(&entplatform.RouteDeps{APIKeySvc: svc}, core.Logger()))

			rec := keys.call(http.MethodPost, "/apiKeys", map[string]any{
				"userId": liveAgent.user.ID, "label": "live-agent-key", "scopes": liveAgent.scopes, "neverExpires": true,
			}, signedInSuperAdmin())

			expectDetail(t, rec, http.StatusUnprocessableEntity, "userId")
		})
	}
}

func TestLiveAgentNamespace_NamesAndSubjectsCannotMoveIntoIt(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run("live_agents="+strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv(features.EnvVarName(features.KeyLiveAgents), strconv.FormatBool(enabled))
			core, deps := newTestCore(t)
			api := newAPIClient(t, core)
			liveAgent := seedLiveAgentIdentity(t, deps.DB)
			bob := seedPerson(t, deps.DB, "bob")
			ordinary := expectCreated[Role](t, api.call(http.MethodPost, "/rbac/roles",
				map[string]any{"name": "helpers", "scopes": []string{rbac.ScopeAgentInvokeAny}}), "rbac/roles")
			grant := expectCreated[Grant](t, api.call(http.MethodPost, "/rbac/grants",
				map[string]any{"subject": map[string]any{"type": "email", "value": *bob.Email}, "roleId": ordinary.ID}), "rbac/grants")

			renamed := api.call(http.MethodPut, "/rbac/roles/"+ordinary.ID,
				map[string]any{"name": rbac.LiveAgentPrincipal("alice"), "scopes": []string{rbac.ScopeAgentInvokeAny}})
			expectDetail(t, renamed, http.StatusUnprocessableEntity, "name")

			moved := api.call(http.MethodPatch, "/rbac/grants/"+grant.ID,
				map[string]any{"subject": map[string]any{"type": "sub", "value": liveAgent.user.Sub, "issuer": rbac.SystemUserIssuer}})
			expectStatus(t, moved, http.StatusConflict)

			got := decodeData[Role](t, api.call(http.MethodGet, "/rbac/roles/"+ordinary.ID, nil))
			if got.Name != "helpers" {
				t.Errorf("after the refused rename the role is named %q, want helpers", got.Name)
			}
			after := decodeData[Grant](t, api.call(http.MethodGet, "/rbac/grants/"+grant.ID, nil))
			if after.Subject == nil || after.Subject.Value != *bob.Email {
				t.Errorf("after the refused subject change the grant names %+v, want %s", after.Subject, *bob.Email)
			}
		})
	}
}

func TestLiveAgentNamespace_UnpagedListsHideTheIdentity(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run("live_agents="+strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv(features.EnvVarName(features.KeyLiveAgents), strconv.FormatBool(enabled))
			core, deps := newTestCore(t)
			api := newAPIClient(t, core)
			liveAgent := seedLiveAgentIdentity(t, deps.DB)
			ordinary := expectCreated[Role](t, api.call(http.MethodPost, "/rbac/roles",
				map[string]any{"name": "helpers", "scopes": []string{rbac.ScopeAgentInvokeAny}}), "rbac/roles")

			roles, err := deps.RBACSvc.ListRoles(t.Context())
			if err != nil {
				t.Fatalf("ListRoles: %v", err)
			}
			foundOrdinary := false
			for _, role := range roles {
				if role.ID == liveAgent.role.ID || role.Name == liveAgent.role.Name {
					t.Errorf("the unpaged role list shows the Live Agent's role %s", role.Name)
				}
				foundOrdinary = foundOrdinary || role.ID == ordinary.ID
			}
			if !foundOrdinary {
				t.Error("the unpaged role list omits an ordinary role")
			}

			accounts, err := deps.RBACSvc.ListSystemUsers(t.Context())
			if err != nil {
				t.Fatalf("ListSystemUsers: %v", err)
			}
			for _, account := range accounts {
				if account.ID == liveAgent.user.ID {
					t.Errorf("the unpaged service account list shows the Live Agent's identity %s", account.Name)
				}
			}
		})
	}
}

func TestLiveAgentNamespace_GetByIDMarksTheOrigin(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run("live_agents="+strconv.FormatBool(enabled), func(t *testing.T) {
			t.Setenv(features.EnvVarName(features.KeyLiveAgents), strconv.FormatBool(enabled))
			core, deps := newTestCore(t)
			api := newAPIClient(t, core)
			liveAgent := seedLiveAgentIdentity(t, deps.DB)
			ordinary := expectCreated[Role](t, api.call(http.MethodPost, "/rbac/roles",
				map[string]any{"name": "helpers", "scopes": []string{rbac.ScopeAgentInvokeAny}}), "rbac/roles")

			account := decodeData[ServiceAccount](t, api.call(http.MethodGet, "/rbac/serviceAccounts/"+liveAgent.user.ID, nil))
			if account.Origin != entplatform.RBACOriginLiveAgent {
				t.Errorf("the Live Agent's service account has origin %q, want %q", account.Origin, entplatform.RBACOriginLiveAgent)
			}
			role := decodeData[Role](t, api.call(http.MethodGet, "/rbac/roles/"+liveAgent.role.ID, nil))
			if role.Origin != entplatform.RBACOriginLiveAgent {
				t.Errorf("the Live Agent's role has origin %q, want %q", role.Origin, entplatform.RBACOriginLiveAgent)
			}
			if got := decodeData[Role](t, api.call(http.MethodGet, "/rbac/roles/"+ordinary.ID, nil)); got.Origin != entplatform.RBACOriginCustom {
				t.Errorf("an ordinary role has origin %q, want %q", got.Origin, entplatform.RBACOriginCustom)
			}
		})
	}
}
