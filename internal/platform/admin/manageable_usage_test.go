// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const usageAdminUserID = "01a10c9e-0000-7e77-be6a-3cdc8d0b9999"

var usageAdmin = &auth.Identity{UserID: "admin-sub", PlatformUserID: usageAdminUserID, Scopes: []string{"*:*:*"}}

var usageNow = time.Date(2026, time.October, 15, 19, 20, 0, 0, time.UTC)

type usageEnv struct {
	t    *testing.T
	db   *store.DB
	svc  *usage.Service
	logs *bytes.Buffer
}

func newUsageEnv(t *testing.T) *usageEnv {
	t.Helper()
	return newUsageEnvOn(t, store.TestDB(t))
}

func newSerialUsageEnv(t *testing.T) *usageEnv {
	t.Helper()
	return newUsageEnvOn(t, testOpenDB(t))
}

func newUsageEnvOn(t *testing.T, db *store.DB) *usageEnv {
	t.Helper()
	e := &usageEnv{t: t, db: db, logs: &bytes.Buffer{}}
	e.svc = &usage.Service{
		Usage:     store.NewSpendUsageRepo(db, rbac.UserListingHiddenIDs()),
		Budgets:   usage.Budgets{Assignments: store.NewBudgetAssignmentsRepo(db), Budgets: store.NewBudgetsRepo(db), TopUps: store.NewBudgetTopUpsRepo(db)},
		Workflows: store.NewWorkflowRepo(db),
		Logger:    slog.New(slog.NewJSONHandler(e.logs, nil)),
		Now:       func() time.Time { return usageNow },
	}
	return e
}

func (e *usageEnv) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.ExecContext(e.t.Context(), query, args...); err != nil {
		e.t.Fatalf("exec %q: %v", query, err)
	}
}

func (e *usageEnv) file(cents int64, edit func(*store.SpendLedgerEntry)) {
	e.t.Helper()
	day := time.Date(2026, time.October, 3, 0, 0, 0, 0, time.UTC)
	entry := store.SpendLedgerEntry{
		ID: idgen.New(), CompletedTime: day.Add(9 * time.Hour).UnixMilli(), UserSub: new("someone"), Surface: "agent",
		ModelName: new("m"), TraceID: new(idgen.New()), UncachedInputTokens: 1,
		Cost: &spend.Cost{UncachedInput: cents * 100_000_000},
	}
	if edit != nil {
		edit(&entry)
	}
	if _, err := store.NewSpendLedgerRepo(e.db).Insert(e.t.Context(), []store.SpendLedgerEntry{entry}); err != nil {
		e.t.Fatalf("file a call: %v", err)
	}
	if err := store.NewSpendRollupRepo(e.db).RefreshDay(e.t.Context(), day.UnixMilli(), true); err != nil {
		e.t.Fatalf("roll up: %v", err)
	}
}

func (e *usageEnv) dashboard(build func(ctx context.Context) (any, error)) string {
	e.t.Helper()
	got, err := build(e.t.Context())
	if err != nil {
		e.t.Fatalf("dashboard read: %v", err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		e.t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func (e *usageEnv) usageControlPlatform() *ManageablePlatform {
	return &ManageablePlatform{deps: &RouteDeps{UsageSvc: e.svc}, logger: e.svc.Logger}
}

func (e *usageEnv) control(identity *auth.Identity, path string, body string) (json.RawMessage, error) {
	e.t.Helper()
	got, err := e.usageControlPlatform().HandleManagement(e.t.Context(), "get", strings.Split(path, "/"), json.RawMessage(body), identity)
	if err != nil {
		return nil, err
	}
	raw, marshalErr := json.Marshal(got)
	if marshalErr != nil {
		e.t.Fatalf("marshal %s: %v", path, marshalErr)
	}
	return raw, nil
}

func (e *usageEnv) addUser(sub string) string {
	e.t.Helper()
	id := idgen.New()
	e.exec(`INSERT INTO users (id, issuer, sub, display_name, provisioned_via, created_by, updated_by, created_time, updated_time)
		VALUES (?, 'https://idp', ?, ?, 'oidc', 'test', 'test', 0, 0)`, id, sub, sub)
	return id
}

func TestUsageControl_AnswersAsTheDashboardDoes(t *testing.T) {
	e := newUsageEnv(t)
	alice := e.addUser("alice")
	e.file(1_250, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.UserSub, entry.UserID = new("Researcher"), nil, new(alice)
	})
	e.file(300, func(entry *store.SpendLedgerEntry) { entry.AgentName = new("Writer") })
	e.file(450, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.WorkflowName = new("Writer"), new("Onboarding")
	})
	e.file(0, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.ModelName, entry.Cost = new("Writer"), new("unpriced-model"), nil
	})
	thisMonth := usage.WindowRequest{}
	oct1, oct4 := time.Date(2026, time.October, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, time.October, 4, 0, 0, 0, 0, time.UTC)
	firstPage := usage.ListRequest{AllSubjects: true, Sort: "cost", Descending: true, PageNumber: 1, PageSize: defaultUsagePageSize}
	byName := func(kind store.UsageKind, name string) store.UsageSubject {
		return store.UsageSubject{Kind: kind, Name: name}
	}
	svc := e.svc

	cases := []struct {
		control, body string
		dashboard     func(context.Context) (any, error)
	}{
		{"usage/summary", ``, func(ctx context.Context) (any, error) {
			got, err := svc.Summary(ctx, thisMonth)
			return UsageSummaryDTO(got), err
		}},
		{"usage/summary", `{"period":"last_7_days"}`, func(ctx context.Context) (any, error) {
			got, err := svc.Summary(ctx, usage.WindowRequest{Period: "last_7_days"})
			return UsageSummaryDTO(got), err
		}},
		{"usage/summary", `{"startDate":"2026-10-01","endDate":"2026-10-04"}`, func(ctx context.Context) (any, error) {
			got, err := svc.Summary(ctx, usage.WindowRequest{StartDate: &oct1, EndDate: &oct4})
			return UsageSummaryDTO(got), err
		}},
		{"usage/agents", `{"sort":"name:asc","pageSize":1,"pageNumber":2}`, func(ctx context.Context) (any, error) {
			req := usage.ListRequest{AllSubjects: true, Sort: "name", PageNumber: 2, PageSize: 1}
			got, err := svc.List(ctx, store.UsageAgents, req)
			return PaginatedResponse[UsageRowResponse]{Data: UsageRowDTOs(got.Rows), Meta: NewPaginationMeta(2, 1, got.Count)}, err
		}},
		{"usage/models", `{"population":"spenders"}`, func(ctx context.Context) (any, error) {
			req := firstPage
			req.AllSubjects = false
			got, err := svc.List(ctx, store.UsageModels, req)
			return PaginatedResponse[UsageModelRowResponse]{Data: UsageModelRowDTOs(got.Rows), Meta: NewPaginationMeta(1, defaultUsagePageSize, got.Count)}, err
		}},
		{"usage/users", `{}`, func(ctx context.Context) (any, error) {
			got, err := svc.List(ctx, store.UsageUsers, firstPage)
			return PaginatedResponse[UsageUserRowResponse]{Data: UsageUserRowDTOs(got.Rows), Meta: NewPaginationMeta(1, defaultUsagePageSize, got.Count)}, err
		}},
		{"usage/workflows", `{"population":"spenders"}`, func(ctx context.Context) (any, error) {
			req := firstPage
			req.AllSubjects = false
			got, err := svc.List(ctx, store.UsageWorkflows, req)
			return PaginatedResponse[UsageRowResponse]{Data: UsageRowDTOs(got.Rows), Meta: NewPaginationMeta(1, defaultUsagePageSize, got.Count)}, err
		}},
		{"usage/workflows/byName", `{"name":"Onboarding"}`, func(ctx context.Context) (any, error) {
			got, err := svc.Workflow(ctx, byName(store.UsageWorkflows, "Onboarding"), thisMonth)
			return UsageWorkflowDTO(got), err
		}},
		{"usage/agents/byName", `{"name":"Writer","period":"this_month"}`, func(ctx context.Context) (any, error) {
			got, err := svc.Subject(ctx, byName(store.UsageAgents, "Writer"), usage.WindowRequest{Period: "this_month"})
			return UsageSubjectDTO(got), err
		}},
		{"usage/models/byName", `{"name":"unpriced-model"}`, func(ctx context.Context) (any, error) {
			got, err := svc.Subject(ctx, byName(store.UsageModels, "unpriced-model"), thisMonth)
			return UsageModelDTO(got), err
		}},
		{"usage/users/" + alice, ``, func(ctx context.Context) (any, error) {
			got, err := svc.User(ctx, store.UsageSubject{Kind: store.UsageUsers, ID: alice}, thisMonth, usage.ScopeTenant)
			return UsageUserDTO(got), err
		}},
	}
	for _, tc := range cases {
		got, err := e.control(usageAdmin, tc.control, tc.body)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.control, tc.body, err)
		}
		if want := e.dashboard(tc.dashboard); string(got) != want {
			t.Errorf("%s %s =\n%s\nwant the dashboard's\n%s", tc.control, tc.body, got, want)
		}
	}
}

func TestUsageControl_ACallerWithoutTheScopeReadsTheirOwnSpend(t *testing.T) {
	e := newUsageEnv(t)
	bob := e.addUser("bob")
	e.file(700, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.UserSub, entry.UserID = new("Researcher"), nil, new(bob)
	})
	e.file(9_900, func(entry *store.SpendLedgerEntry) { entry.AgentName = new("Researcher") })
	identity := &auth.Identity{UserID: "bob", PlatformUserID: bob, Scopes: []string{rbac.ScopeAgentBuilderRead}}

	self, err := e.svc.Self(t.Context(), usage.Caller{PlatformUserID: bob, Subject: "bob"}, usage.WindowRequest{Period: "last_30_days"})
	if err != nil {
		t.Fatalf("Settings → Usage read: %v", err)
	}
	page := UsageSelfDTO(self)
	for _, path := range []string{"usage/summary", "usage/users/" + bob, "usage/users/" + strings.ToUpper(bob)} {
		raw, err := e.control(identity, path, `{"period":"last_30_days"}`)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		for _, absent := range []string{"topRoots", "daily", "otherCost", "id", "user"} {
			if _, ok := fields[absent]; ok {
				t.Errorf("%s carries %s, which the own-usage answer leaves out", path, absent)
			}
		}
		var got UsageOwnResponse
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		pageTotals, _ := json.Marshal(page.Totals)
		gotTotals, _ := json.Marshal(got.Totals)
		if got.Scope != UsageScopeSelf || string(gotTotals) != string(pageTotals) || got.Totals.Cost != UsageMoney(700*100_000_000) ||
			got.Window != page.Window || len(got.Months) != len(page.Months) {
			t.Errorf("%s = %s, want Settings → Usage's own $7 over the same window", path, raw)
		}
	}
	if strings.Contains(e.logs.String(), msgUsageRead) {
		t.Errorf("logs = %q, want no cross-user audit for an own read", e.logs.String())
	}
}

func TestUsageControl_ACallerWithoutTheScopeLearnsNothingAboutOthers(t *testing.T) {
	e := newUsageEnv(t)
	bob, carol := e.addUser("bob"), e.addUser("carol")
	e.file(4_000, func(entry *store.SpendLedgerEntry) {
		entry.AgentName, entry.UserSub, entry.UserID = new("Researcher"), nil, new(carol)
	})
	identity := &auth.Identity{UserID: "bob", PlatformUserID: bob, Scopes: []string{rbac.ScopeAgentBuilderRead}}

	_, missing := e.control(usageAdmin, "usage/users/"+idgen.New(), ``)
	if !errors.Is(missing, control.ErrResourceNotFound) {
		t.Fatalf("an admin's unknown user = %v, want not found", missing)
	}
	for _, tc := range []struct{ path, body string }{
		{"usage/users/" + carol, ``},
		{"usage/users/" + idgen.New(), ``},
		{"usage/agents/byName", `{"name":"Researcher"}`},
		{"usage/agents/byName", `{"name":"NoSuchAgent"}`},
		{"usage/models/byName", `{"name":"m"}`},
		{"usage/agents/" + idgen.New(), ``},
	} {
		_, err := e.control(identity, tc.path, tc.body)
		if err == nil || err.Error() != missing.Error() || !errors.Is(err, control.ErrResourceNotFound) {
			t.Errorf("%s %s = %v, want exactly %q", tc.path, tc.body, err, missing)
		}
	}
	for _, kind := range []string{"agents", "workflows", "users", "models"} {
		raw, err := e.control(identity, "usage/"+kind, ``)
		if !errors.Is(err, errUsageBreakdownRefused) || raw != nil {
			t.Errorf("usage/%s = %s, %v; want the breakdown refused", kind, raw, err)
		}
	}
}

func TestResolveUsageAccess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		identity     *auth.Identity
		authzEnabled bool
		tenant       bool
		refused      bool
	}{
		{name: "community: no identity reads everything", authzEnabled: false, tenant: true},
		{name: "authz on: no identity is refused", authzEnabled: true, refused: true},
		{name: "authz on: an identity with no subject is refused", identity: &auth.Identity{Scopes: []string{"agent:*:invoke"}}, authzEnabled: true, refused: true},
		{name: "authz on: a scope-less caller reads their own", identity: &auth.Identity{UserID: "u"}, authzEnabled: true},
		{name: "the usage read scope reads everything", identity: &auth.Identity{UserID: "u", Scopes: []string{rbac.ScopeReadUsage}}, authzEnabled: true, tenant: true},
		{name: "the universal grant reads everything", identity: &auth.Identity{UserID: "u", Scopes: []string{"*"}}, authzEnabled: true, tenant: true},
		{name: "a partial glob reads only their own", identity: &auth.Identity{UserID: "u", Scopes: []string{"**:*:read_usage"}}, authzEnabled: true},
		{name: "a narrower grant reads only their own", identity: &auth.Identity{UserID: "u", Scopes: []string{"agent:*:read_usage"}}, authzEnabled: true},
		{name: "authz off: scopes still decide", identity: &auth.Identity{UserID: "u", Scopes: []string{rbac.ScopeAgentBuilderRead}}, authzEnabled: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveUsageAccess(tc.identity, tc.authzEnabled)
			if (err != nil) != tc.refused || got.tenant != tc.tenant {
				t.Errorf("access = %+v, %v; want tenant=%v refused=%v", got, err, tc.tenant, tc.refused)
			}
		})
	}
}

func TestUsageControl_RefusesWhatTheDashboardRefuses(t *testing.T) {
	e := newUsageEnv(t)
	tooLong := strings.Repeat("n", spend.MaxFieldBytes+1)
	for _, tc := range []struct{ path, body, want string }{
		{"usage/summary", `{"pageSize":5}`, "pageSize"},
		{"usage/summary", `{"budgetId":"x"}`, "unknown field"},
		{"usage/summary", `{"period":"yesterday"}`, "period must be"},
		{"usage/summary", `{"period":"last_7_days","startDate":"2026-10-01","endDate":"2026-10-02"}`, "not both"},
		{"usage/agents", `{"pageSize":500,"sort":"bogus"}`, "pageSize"},
		{"usage/agents/not-a-uuid", ``, "must be a UUID"},
		{"usage/agents/", ``, "must be a UUID"},
		{"usage/users/byName", `{"name":"alice"}`, "must be a UUID"},
		{"usage/agents/byName", ``, "name is required"},
		{"usage/agents/" + idgen.New(), `{"name":"x"}`, "name"},
		{"usage/tokens", ``, "unknown resource"},
		{"usage/summary", `{"startDate":"10/01/2026","endDate":"2026-10-04"}`, "startDate must be an ISO 8601"},
		{"usage/agents", `{"population":"everyone"}`, "population must be all or spenders"},
		{"usage/agents", `{"sort":":asc"}`, "sort field must not be empty"},
		{"usage/agents", `{"sort":"cost:sideways"}`, "sort direction must be asc or desc"},
		{"usage/agents", `{"pageNumber":1000001}`, "pageNumber must be between 1 and 1000000"},
		{"usage/agents", `{"expand":"daily"}`, "unknown field"},
		{"usage/agents", `{"name":"` + tooLong + `"}`, "name is longer than"},
		{"usage/agents/byName", `{"name":"` + tooLong + `"}`, "name is longer than"},
	} {
		_, err := e.control(usageAdmin, tc.path, tc.body)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s %s = %v, want an error naming %q", tc.path, tc.body, err, tc.want)
		}
	}
}

func TestUsageControl_NamesEveryUnacceptedFieldInOrder(t *testing.T) {
	e := newUsageEnv(t)
	for range 5 {
		_, err := e.control(usageAdmin, "usage/summary", `{"sort":"cost","pageSize":5,"name":"x","population":"all"}`)
		var problems usage.ValidationErrors
		if !errors.As(err, &problems) {
			t.Fatalf("summary = %v, want validation problems", err)
		}
		var fields []string
		for _, p := range problems {
			fields = append(fields, p.Field)
		}
		if got := strings.Join(fields, ","); got != "name,pageSize,population,sort" {
			t.Fatalf("refused fields = %s, want name,pageSize,population,sort", got)
		}
	}
}

func TestUsageControl_ServesOnlyReadsOnAPlatformThatReportsUsage(t *testing.T) {
	e := newUsageEnv(t)
	if _, err := e.usageControlPlatform().HandleManagement(t.Context(), "post", []string{"usage", "summary"}, nil, usageAdmin); err == nil ||
		!strings.Contains(err.Error(), "post") {
		t.Errorf("post usage/summary = %v, want the method refused", err)
	}
	unwired := &ManageablePlatform{deps: &RouteDeps{}, logger: discardLogger()}
	if _, err := unwired.HandleManagement(t.Context(), "get", []string{"usage", "summary"}, nil, usageAdmin); !errors.Is(err, errUsageUnavailable) {
		t.Errorf("usage/summary without a usage service = %v, want %v", err, errUsageUnavailable)
	}
}

func TestUsageControl_ReadErrorKeepsDatabaseDetailFromTheModel(t *testing.T) {
	refused := connectFailure(t)
	for _, tc := range []struct {
		name  string
		err   error
		want  error
		level string
	}{
		{"busy", errors.Join(refused, context.DeadlineExceeded), errUsageBusy, "WARN"},
		{"any other failure", refused, errUsageReadFailed, "ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			c := usageControl{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
			got := c.readError(t.Context(), tc.err)
			if !errors.Is(got, tc.want) {
				t.Fatalf("readError = %v, want %v", got, tc.want)
			}
			for _, detail := range []string{"127.0.0.1", "nobody"} {
				if strings.Contains(got.Error(), detail) || strings.Contains(logs.String(), detail) {
					t.Errorf("answer %q, logs %s: carry the connection's %q", got, logs.String(), detail)
				}
			}
			if !strings.Contains(logs.String(), `"level":"`+tc.level+`"`) || !strings.Contains(logs.String(), msgUsageControlReadFailed) {
				t.Errorf("logs = %s, want one %s %q line", logs.String(), tc.level, msgUsageControlReadFailed)
			}
		})
	}
}

func TestUsageControl_LogsARefusedBreakdownWithWhoAsked(t *testing.T) {
	e := newUsageEnv(t)
	bob := e.addUser("bob")
	identity := &auth.Identity{UserID: "bob", PlatformUserID: bob, CredentialID: "key-1", Scopes: []string{rbac.ScopeAgentBuilderRead}}
	if _, err := e.control(identity, "usage/agents", ``); !errors.Is(err, errUsageBreakdownRefused) {
		t.Fatalf("usage/agents = %v, want the breakdown refused", err)
	}
	logs := e.logs.String()
	for _, want := range []string{`"level":"WARN"`, `"msg":"` + spendReadRefusal.logMessage + `"`, `"actor":"bob"`, `"actorUserID":"` + bob + `"`,
		`"credentialID":"key-1"`, `"route":"control usage/agents"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("logs = %s, want %s", logs, want)
		}
	}
}

func TestUsageControl_UnderARealControlAuthorizer(t *testing.T) {
	deps, _ := newBudgetPlatform(t)
	mp := NewManageablePlatform(newPlatformCoreWithServices(t, runtime.WithControlAuthorizer(allowEveryControl{})), deps, discardLogger())
	if !mp.controlAuthzEnabled() {
		t.Fatal("a runtime with a control authorizer reports authorization off")
	}
	if _, err := mp.HandleManagement(t.Context(), "get", []string{"usage", "summary"}, nil, nil); !errors.Is(err, errUsageIdentityRequired) {
		t.Errorf("summary with no identity = %v, want %v", err, errUsageIdentityRequired)
	}
	got, err := mp.HandleManagement(t.Context(), "get", []string{"usage", "summary"}, nil, &auth.Identity{UserID: "dana"})
	if err != nil {
		t.Fatalf("summary for a caller with no scopes: %v", err)
	}
	if own, ok := got.(UsageOwnResponse); !ok || own.Scope != UsageScopeSelf {
		t.Errorf("summary for a caller with no scopes = %#v, want their own", got)
	}
}

type allowEveryControl struct{}

func (allowEveryControl) AuthorizeControl(context.Context, *auth.Identity, string, string) error {
	return nil
}

func TestUsageControl_AuditsACrossUserRead(t *testing.T) {
	e := newUsageEnv(t)
	e.file(500, func(entry *store.SpendLedgerEntry) { entry.AgentName = new("SecretProjectAgent") })
	if _, err := e.control(usageAdmin, "usage/agents/byName", `{"name":"SecretProjectAgent"}`); err != nil {
		t.Fatal(err)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, `"msg":"`+msgUsageRead+`"`) || !strings.Contains(logs, `"route":"control usage/agents/byName"`) ||
		!strings.Contains(logs, `"actor":"admin-sub"`) || !strings.Contains(logs, `"crossUser":true`) {
		t.Errorf("logs = %s, want the cross-user audit line", logs)
	}
	if strings.Contains(logs, "SecretProjectAgent") || strings.Contains(logs, "500") {
		t.Errorf("logs = %s, want no name or figure", logs)
	}
}

func TestUsageControl_IsWiredToTheDashboardsService(t *testing.T) {
	deps, _ := newBudgetPlatform(t)
	if deps.UsageSvc == nil {
		t.Fatal("RegisterRoutesWithDeps left UsageSvc unset")
	}
	core := newPlatformCoreWithServices(t)
	mp := NewManageablePlatform(core, deps, discardLogger())
	if mp.controlAuthzEnabled() {
		t.Fatal("a runtime with no control authorizer reports authorization on")
	}
	got, err := mp.HandleManagement(t.Context(), "get", []string{"usage", "summary"}, nil, nil)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if sum, ok := got.(UsageSummaryResponse); !ok || sum.Scope != UsageScopeTenant {
		t.Errorf("summary = %#v, want the tenant's", got)
	}
	if (&ManageablePlatform{}).controlAuthzEnabled() != true {
		t.Error("a platform without runtime services must treat control authorization as on")
	}
}

func TestUsageControlRequest_RendersEveryFieldAsItsQueryParameter(t *testing.T) {
	t.Parallel()
	var req UsageControlRequest
	if err := json.Unmarshal([]byte(`{"period":"","startDate":"a","endDate":"b","name":"n","sort":"cost:desc","pageNumber":2,"pageSize":3,"population":"all"}`), &req); err != nil {
		t.Fatal(err)
	}
	want := url.Values{"period": {""}, "startDate": {"a"}, "endDate": {"b"}, "name": {"n"}, "sort": {"cost:desc"}, "pageNumber": {"2"}, "pageSize": {"3"}, "population": {"all"}}
	if got := req.values(); got.Encode() != want.Encode() {
		t.Errorf("values = %s, want %s", got.Encode(), want.Encode())
	}
}

func newPlatformCoreWithServices(t *testing.T, opts ...runtime.Option) *platpkg.PlatformCore {
	t.Helper()
	brk := broker.NewDevBroker()
	if err := brk.Connect(t.Context()); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(context.Background()) })
	core := platpkg.NewPlatformCore(map[string]any{"namespace": "test-ns"}, platpkg.ExtensionPoints{})
	core.SetServices(runtime.NewRuntime(brk, nil, append([]runtime.Option{runtime.WithLogger(slog.Default())}, opts...)...).Services())
	return core
}
