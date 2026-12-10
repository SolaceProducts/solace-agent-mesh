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
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const testScopesHeader = "X-Test-Scopes"

func withScopesFromHeader(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var scopes []string
		if raw := r.Header.Get(testScopesHeader); raw != "" {
			scopes = strings.Split(raw, ",")
		}
		subject := auth.NewTestSubject(auth.SubjectFields{UserID: "ops@example.com", Authenticated: true, Scopes: scopes})
		next.ServeHTTP(w, r.WithContext(auth.ContextWithSubject(r.Context(), subject)))
	})
}

type runAsAccountsCase struct {
	name   string
	scopes string
	want   []RunAsAccountResponse
}

func newRunAsAccountsPlatform(t *testing.T) *platpkg.PlatformCore {
	t.Helper()
	var deps *RouteDeps
	core := newAllowlistPlatform(t, func(d *RouteDeps) platpkg.ExtensionPoints {
		deps = d
		deps.RBACYAMLState = embeddedYAMLState(t)
		return platpkg.ExtensionPoints{
			RegisterRoutes: func(mux *http.ServeMux, core *platpkg.PlatformCore) {
				RegisterRoutesWithDeps(mux, core, deps)
			},
			AuthMiddleware: withScopesFromHeader,
		}
	})
	role, err := deps.RBACSvc.CreateRole(t.Context(), CreateRBACRoleRequest{Name: "billing_invoker", Scopes: []string{"agent:billing:invoke"}}, "admin", []string{"*:*:*"})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	for _, name := range []string{"billing-bot", "channel-user"} {
		if _, err := deps.RBACSvc.CreateSystemUser(t.Context(), CreateSystemUserRequest{Name: name, DisplayName: name, RoleIDs: []string{role.ID}}, "admin"); err != nil {
			t.Fatalf("CreateSystemUser(%s): %v", name, err)
		}
	}
	return core
}

func runRunAsAccountsCases(t *testing.T, core *platpkg.PlatformCore, suffix string, cases []runAsAccountsCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, platpkg.V1Prefix+suffix, nil)
			req.Header.Set(testScopesHeader, tc.scopes)
			resp := httptest.NewRecorder()
			core.Handler().ServeHTTP(resp, req)

			if resp.Code != http.StatusOK {
				t.Fatalf("GET %s with scopes %q status = %d, want 200; body=%s", suffix, tc.scopes, resp.Code, resp.Body.String())
			}
			var got PaginatedResponse[RunAsAccountResponse]
			if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode %s: %v; body=%s", suffix, err, resp.Body.String())
			}
			if diff := cmp.Diff(tc.want, got.Data); diff != "" {
				t.Errorf("GET %s with scopes %q data mismatch (-want +got):\n%s", suffix, tc.scopes, diff)
			}
		})
	}
}

var billingBotAccount = RunAsAccountResponse{Name: "billing-bot", Sub: "system:billing-bot", DisplayName: "billing-bot"}

func TestRunAsAccounts_ListsOnlyTheAccountsTheCallerCovers(t *testing.T) {
	t.Parallel()
	core := newRunAsAccountsPlatform(t)
	defaultAccount := RunAsAccountResponse{Name: "default", Sub: rbac.DefaultSystemUserSub, DisplayName: "Default", IsDefault: true}

	runRunAsAccountsCases(t, core, runAsAccountsSuffix, []runAsAccountsCase{
		{
			name:   "a creator holding every agent and workflow is offered the default and their custom accounts",
			scopes: rbac.ScopeEntrypointCreate + ",agent:*:invoke,workflow:*:invoke",
			want:   []RunAsAccountResponse{billingBotAccount, defaultAccount},
		},
		{
			name:   "an editor holding one agent is offered only the account scoped to it, never the deprecated channel-user alias",
			scopes: rbac.ScopeEntrypointUpdate + ",agent:billing:invoke",
			want:   []RunAsAccountResponse{billingBotAccount},
		},
		{
			name:   "a creator holding no invoke scope is offered nothing",
			scopes: rbac.ScopeEntrypointCreate,
			want:   []RunAsAccountResponse{},
		},
	})
}

func TestExperimentRunAsAccounts_OffersEvalAsTheDefaultAndNeverAnotherBuiltIn(t *testing.T) {
	t.Parallel()
	core := newRunAsAccountsPlatform(t)
	evalAccount := RunAsAccountResponse{Name: "eval", Sub: rbac.EvalSystemUserSub, DisplayName: "Eval", IsDefault: true}

	runRunAsAccountsCases(t, core, experimentRunAsAccountsSuffix, []runAsAccountsCase{
		{
			name:   "a creator holding every scope is offered eval as the default and their custom accounts, not default, channel, evidence or the channel-user alias",
			scopes: rbac.ScopeEvaluationCreate + ",*:*:*",
			want:   []RunAsAccountResponse{evalAccount, billingBotAccount},
		},
		{
			name:   "a creator holding default's scopes but not eval's is not offered eval",
			scopes: rbac.ScopeEvaluationCreate + ",agent:*:invoke,workflow:*:invoke",
			want:   []RunAsAccountResponse{billingBotAccount},
		},
		{
			name:   "an editor holding one agent is offered only the account scoped to it",
			scopes: rbac.ScopeEvaluationUpdate + ",agent:billing:invoke",
			want:   []RunAsAccountResponse{billingBotAccount},
		},
		{
			name:   "a creator holding no invoke scope is offered nothing, not even the scopeless evidence account",
			scopes: rbac.ScopeEvaluationCreate,
			want:   []RunAsAccountResponse{},
		},
	})
}

type fixedServiceAccounts []SystemUserResponse

func (f fixedServiceAccounts) ListSystemUsers(context.Context) ([]SystemUserResponse, error) {
	return f, nil
}

func TestRunAsAccounts_UnavailableAuthorityAnswers503AndLogsTheCause(t *testing.T) {
	logs := captureDefaultLogsSafe(t)
	mux := http.NewServeMux()
	registerRunAsAccountsRoutes(mux, fixedServiceAccounts{{Name: "billing-bot", Sub: "system:billing-bot"}}, nil)
	req := httptest.NewRequest(http.MethodGet, platpkg.V1Prefix+runAsAccountsSuffix, nil)
	req.Header.Set(testScopesHeader, rbac.ScopeEntrypointCreate)
	resp := httptest.NewRecorder()

	withScopesFromHeader(mux).ServeHTTP(resp, req)

	if resp.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET %s with no run-as authority status = %d, want 503; body=%s", runAsAccountsSuffix, resp.Code, resp.Body.String())
	}
	if got := logs.String(); !strings.Contains(got, `"error":"run-as authority is not wired into this service"`) {
		t.Errorf("GET %s with no run-as authority logged %s, want the cause in its error field", runAsAccountsSuffix, got)
	}
}
