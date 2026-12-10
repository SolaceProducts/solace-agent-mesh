// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/broker"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/runtime"
)

type fakeCategoryPrefs struct {
	disabled map[string]bool
	err      error
}

func (f fakeCategoryPrefs) DisabledCategories(_ context.Context, _ string) (map[string]bool, error) {
	return f.disabled, f.err
}

func TestDispatcher_CategoryMutedGatesInbox(t *testing.T) {
	fi := &fakeInbox{}
	d := NewDispatcher(newConfigDirectory(map[string][]Channel{}), fi, slog.Default())
	d.SetCategoryPreferences(fakeCategoryPrefs{disabled: map[string]bool{CategoryScheduledTask: true}})

	recs := d.Deliver(t.Context(), a2a.NotifyRequest{
		RequestID: "c1", RecipientUserID: "trent", Mode: a2a.NotifyModeNotify,
		Category: CategoryScheduledTask, Message: "x",
	})
	if len(fi.calls) != 0 {
		t.Fatalf("muted inbox-gating category must not write the inbox, got %+v", fi.calls)
	}
	if recs != nil {
		t.Fatalf("expected no delivery records for a fully-gated category, got %+v", recs)
	}
}

func TestDispatcher_CategoryMutedHILKeepsInbox(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fi := &fakeInbox{}
	dir := newConfigDirectory(map[string][]Channel{
		"trent": {{Type: "webhook", Config: map[string]any{"url": srv.URL}}},
	})
	d := NewDispatcher(dir, fi, slog.Default())
	d.httpClient = srv.Client()
	d.skipURLValidation = true
	d.SetCategoryPreferences(fakeCategoryPrefs{disabled: map[string]bool{CategoryHIL: true}})

	recs := d.Deliver(t.Context(), a2a.NotifyRequest{
		RequestID: "c2", RecipientUserID: "trent", Mode: a2a.NotifyModeNotify,
		Category: CategoryHIL, Message: "x",
	})
	if len(fi.calls) != 1 {
		t.Fatalf("hil mute must keep the inbox, got %+v", fi.calls)
	}
	if hits != 0 {
		t.Fatalf("hil mute must suppress the out-of-band webhook, hits=%d", hits)
	}
	if len(recs) != 1 || recs[0].ChannelType != "web" || recs[0].Status != "sent" {
		t.Fatalf("expected only a web record, got %+v", recs)
	}
}

func TestDispatcher_UncategorizedNotGated(t *testing.T) {
	fi := &fakeInbox{}
	d := NewDispatcher(newConfigDirectory(map[string][]Channel{}), fi, slog.Default())
	d.SetCategoryPreferences(fakeCategoryPrefs{disabled: map[string]bool{CategoryScheduledTask: true}})

	recs := d.Deliver(t.Context(), a2a.NotifyRequest{
		RequestID: "c3", RecipientUserID: "trent", Mode: a2a.NotifyModeNotify, Message: "x",
	})
	if len(fi.calls) != 1 || len(recs) != 1 {
		t.Fatalf("uncategorized request must deliver normally, calls=%d recs=%+v", len(fi.calls), recs)
	}
}

func TestDispatcher_CategoryLookupError_FailsOpen(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	fi := &fakeInbox{}
	dir := newConfigDirectory(map[string][]Channel{
		"trent": {{Type: "webhook", Config: map[string]any{"url": srv.URL}}},
	})
	d := NewDispatcher(dir, fi, slog.Default())
	d.httpClient = srv.Client()
	d.skipURLValidation = true
	d.SetCategoryPreferences(fakeCategoryPrefs{
		disabled: map[string]bool{CategoryScheduledTask: true},
		err:      errors.New("db unavailable"),
	})

	recs := d.Deliver(t.Context(), a2a.NotifyRequest{
		RequestID: "c4", RecipientUserID: "trent", Mode: a2a.NotifyModeNotify,
		Category: CategoryScheduledTask, Message: "x",
	})
	if len(fi.calls) != 1 {
		t.Fatalf("fail-open must still write the inbox, got %+v", fi.calls)
	}
	if hits != 1 {
		t.Fatalf("fail-open must still deliver out-of-band, hits=%d", hits)
	}
	if len(recs) != 2 {
		t.Fatalf("fail-open should deliver web + webhook, got %+v", recs)
	}
}

func newCategoryTestCore(t *testing.T) (*NotifyCore, context.Context) {
	t.Helper()
	return newTestCore(t, true, nil), t.Context()
}

func TestNotifyCore_CategoryPreferencesHTTP(t *testing.T) {
	core, _ := newCategoryTestCore(t)

	getList := func() []CategoryPreferenceDTO {
		t.Helper()
		rr := httptest.NewRecorder()
		core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/notify/preferences/categories?userId=trent", nil))
		if rr.Code != http.StatusOK {
			t.Fatalf("GET categories status = %d, body=%s", rr.Code, rr.Body.String())
		}
		var page PaginatedResponse[CategoryPreferenceDTO]
		if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode categories: %v", err)
		}
		return page.Data
	}
	byKey := func(cats []CategoryPreferenceDTO) map[string]CategoryPreferenceDTO {
		m := map[string]CategoryPreferenceDTO{}
		for _, c := range cats {
			m[c.Category] = c
		}
		return m
	}

	before := getList()
	if len(before) != len(Categories()) {
		t.Fatalf("want all %d catalog categories, got %+v", len(Categories()), before)
	}
	bm := byKey(before)
	for _, cat := range Categories() {
		c, ok := bm[cat.Key]
		if !ok || !c.Enabled || c.Label == "" {
			t.Fatalf("category %q should be present, labeled, and enabled by default, got %+v", cat.Key, c)
		}
		if c.AlwaysInInbox == cat.GatesInbox {
			t.Errorf("category %q alwaysInInbox = %v, want %v", cat.Key, c.AlwaysInInbox, !cat.GatesInbox)
		}
	}

	rr := httptest.NewRecorder()
	body := strings.NewReader(`{"category":"scheduled_task","enabled":false}`)
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=trent", body))
	if rr.Code != http.StatusOK {
		t.Fatalf("PUT category status = %d, body=%s", rr.Code, rr.Body.String())
	}

	after := byKey(getList())
	if after[CategoryScheduledTask].Enabled {
		t.Fatalf("scheduled_task should be muted after opt-out, got %+v", after[CategoryScheduledTask])
	}
	if !after[CategoryAgentMessage].Enabled || !after[CategoryHIL].Enabled {
		t.Fatalf("other categories should remain enabled, got %+v", after)
	}

	rr = httptest.NewRecorder()
	bad := strings.NewReader(`{"category":"not_a_real_category","enabled":false}`)
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=trent", bad))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("PUT unknown category = %d, want 400 (body=%s)", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	noEnabled := strings.NewReader(`{"category":"hil"}`)
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=trent", noEnabled))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("PUT without enabled = %d, want 400 (body=%s)", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	malformed := strings.NewReader(`{not json`)
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=trent", malformed))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("PUT malformed body = %d, want 400 (body=%s)", rr.Code, rr.Body.String())
	}
}

func TestCategoryPreferences_CrossUserScopes(t *testing.T) {
	core, _ := newCategoryTestCore(t)

	alice := auth.NewTestSubject(auth.SubjectFields{UserID: "alice", Authenticated: true, Scopes: []string{"tool:other:invoke"}})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/notify/preferences/categories?userId=bob", nil)
	req = req.WithContext(auth.ContextWithSubject(req.Context(), alice))
	rr := httptest.NewRecorder()
	core.handleCategoryPreferencesList(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("cross-user category read without scope = %d, want 403", rr.Code)
	}

	alice = auth.NewTestSubject(auth.SubjectFields{UserID: "alice", Authenticated: true, Scopes: []string{"notify:_:read_others"}})
	req = httptest.NewRequest(http.MethodGet, "/api/v1/notify/preferences/categories?userId=bob", nil)
	req = req.WithContext(auth.ContextWithSubject(req.Context(), alice))
	rr = httptest.NewRecorder()
	core.handleCategoryPreferencesList(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("cross-user category read with read-others = %d, want 200", rr.Code)
	}

	alice = auth.NewTestSubject(auth.SubjectFields{UserID: "alice", Authenticated: true, Scopes: []string{"notify:_:read_others"}})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=bob",
		strings.NewReader(`{"category":"hil","enabled":false}`))
	req = req.WithContext(auth.ContextWithSubject(req.Context(), alice))
	rr = httptest.NewRecorder()
	core.handleCategoryPreferencesSet(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Errorf("cross-user category write with only read-others = %d, want 403", rr.Code)
	}

	alice = auth.NewTestSubject(auth.SubjectFields{UserID: "alice", Authenticated: true, Scopes: []string{"notify:_:send_others"}})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=bob",
		strings.NewReader(`{"category":"hil","enabled":false}`))
	req = req.WithContext(auth.ContextWithSubject(req.Context(), alice))
	rr = httptest.NewRecorder()
	core.handleCategoryPreferencesSet(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("cross-user category write with send-others = %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}
}

func TestCategoryPreferences_ServiceUnavailableWithoutDB(t *testing.T) {
	ctx := t.Context()
	brk := broker.NewDevBroker()
	if err := brk.Connect(ctx); err != nil {
		t.Fatalf("connect broker: %v", err)
	}
	t.Cleanup(func() { _ = brk.Disconnect(ctx) })
	rt := runtime.NewRuntime(brk, nil, runtime.WithLogger(slog.Default()))
	core := NewNotifyCore(map[string]any{"namespace": "test-ns"}, NotifyExtensions{})
	core.SetServices(rt.Services())
	if err := core.Init(ctx, nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	t.Cleanup(func() { _ = core.Stop(ctx) })

	rr := httptest.NewRecorder()
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/v1/notify/preferences/categories?userId=trent", nil))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET categories without DB = %d, want 503 (body=%s)", rr.Code, rr.Body.String())
	}
	rr = httptest.NewRecorder()
	core.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodPut, "/api/v1/notify/preferences/categories?userId=trent",
		strings.NewReader(`{"category":"hil","enabled":false}`)))
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("PUT categories without DB = %d, want 503 (body=%s)", rr.Code, rr.Body.String())
	}
}

func TestCategoryCatalog_ShippedEntries(t *testing.T) {
	want := map[string]bool{
		CategoryScheduledTask:         true,
		CategoryAgentMessage:          true,
		CategoryHIL:                   false,
		CategoryChatShare:             true,
		CategoryBudgetSelfWarn:        true,
		CategoryBudgetSelfLimit:       true,
		CategoryBudgetMeshWarn:        true,
		CategoryBudgetMeshLimit:       true,
		CategoryBudgetSystemUserWarn:  true,
		CategoryBudgetSystemUserLimit: true,
	}

	got := Categories()
	if len(got) != len(want) {
		t.Fatalf("catalog has %d categories, want %d: %+v", len(got), len(want), got)
	}
	for _, c := range got {
		gatesInbox, known := want[c.Key]
		if !known {
			t.Errorf("unexpected category %q — add it to this test's expectations", c.Key)
			continue
		}
		if c.GatesInbox != gatesInbox {
			t.Errorf("category %q GatesInbox = %v, want %v", c.Key, c.GatesInbox, gatesInbox)
		}
		if c.Label == "" {
			t.Errorf("category %q has no label; it would render blank in preferences", c.Key)
		}
		delete(want, c.Key)
	}
	for missing := range want {
		t.Errorf("category %q is missing from the catalog, so its opt-out is unavailable", missing)
	}
}

func TestCategoryCatalog_BudgetAdminAlertsAreOfferedOnlyToBudgetAdmins(t *testing.T) {
	for key, wantScoped := range map[string]bool{
		CategoryBudgetSelfWarn: false, CategoryBudgetSelfLimit: false,
		CategoryBudgetMeshWarn: true, CategoryBudgetMeshLimit: true,
		CategoryBudgetSystemUserWarn: true, CategoryBudgetSystemUserLimit: true,
	} {
		cat, err := LookupCategory(key)
		if err != nil {
			t.Fatalf("LookupCategory(%q): %v", key, err)
		}
		for _, tc := range []struct {
			name   string
			scopes []string
			want   bool
		}{
			{"no budget scope", []string{"budget:*:read"}, !wantScoped},
			{"budget update", []string{"budget:*:update"}, true},
			{"budget assign", []string{"budget:*:assign"}, true},
		} {
			if got := cat.offeredTo(auth.NewTestSubject(auth.SubjectFields{Scopes: tc.scopes})); got != tc.want {
				t.Errorf("%s offered to a caller with %s = %v, want %v", key, tc.name, got, tc.want)
			}
		}
	}
}

func TestCategoryLookup_ChatShare(t *testing.T) {
	cat, err := LookupCategory(CategoryChatShare)
	if err != nil {
		t.Fatalf("LookupCategory(%q): %v", CategoryChatShare, err)
	}
	if !cat.GatesInbox {
		t.Error("muting chat shares should suppress the inbox row, not just out-of-band delivery")
	}
	if cat.Label == "" {
		t.Error("chat-share category needs a user-facing label")
	}
}

func TestCategoryCatalog_EveryCategoryHasAGroupAndGroupsAreAdjacent(t *testing.T) {
	seen := map[string]bool{}
	last := ""
	for _, c := range Categories() {
		if c.Group == "" {
			t.Errorf("category %q has no group", c.Key)
		}
		if c.Group != last && seen[c.Group] {
			t.Errorf("group %q is split: %q comes after another group", c.Group, c.Key)
		}
		seen[c.Group] = true
		last = c.Group
	}
}

func TestHTTP_BudgetCategoriesAreOffered(t *testing.T) {
	core := newTestCore(t, true, nil)
	body := `{"category":"` + CategoryBudgetSelfWarn + `","enabled":false}`
	if rr := do(core, http.MethodPut, "/api/v1/notify/preferences/categories", body); rr.Code != http.StatusOK {
		t.Fatalf("PUT category = %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}
	if code, resp := putCells(core, cell(CategoryBudgetMeshLimit, inboxChannelType, false)); code != http.StatusOK {
		t.Fatalf("PUT matrix cell = %d, want 200 (body=%s)", code, resp)
	}
}

type featureServices struct {
	runtime.Services
	reg *features.Registry
}

func (s featureServices) FeatureRegistry() *features.Registry { return s.reg }

func coreWithFeature(t *testing.T, flag string, on bool) *NotifyCore {
	t.Helper()
	core := newTestCore(t, true, nil)
	setFeature(core, flag, on)
	return core
}

func setFeature(core *NotifyCore, flag string, on bool) {
	svc := core.svc
	if fs, ok := svc.(featureServices); ok {
		svc = fs.Services
	}
	reg := features.NewRegistry()
	reg.Register(features.Definition{Key: flag, Default: on})
	core.SetServices(featureServices{Services: svc, reg: reg})
}

func withOnlyFeatureCategories(t *testing.T, cats ...Category) {
	t.Helper()
	saved := withheldCategories
	withheldCategories = cats
	t.Cleanup(func() { withheldCategories = saved })
}

func matrixCategoryKeys(m NotificationMatrixDTO) []string {
	keys := make([]string, len(m.Categories))
	for i, c := range m.Categories {
		keys[i] = c.Category
	}
	return keys
}

func listedCategoryKeys(t *testing.T, core *NotifyCore) []string {
	t.Helper()
	rr := do(core, http.MethodGet, "/api/v1/notify/preferences/categories", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("GET categories = %d, body=%s", rr.Code, rr.Body.String())
	}
	var page PaginatedResponse[CategoryPreferenceDTO]
	if err := json.Unmarshal(rr.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode categories: %v", err)
	}
	keys := make([]string, len(page.Data))
	for i, c := range page.Data {
		keys[i] = c.Category
	}
	return keys
}

func TestCategoryCatalog_AFeatureCategoryIsOfferedOnlyWhileItsFeatureIsOn(t *testing.T) {
	const flag = "feature_reports"
	reports := Category{Key: "feature_reports", Label: "Feature reports", Group: groupAgentsAndTasks, GatesInbox: true, Feature: flag}
	stray := Category{Key: "feature_stray", Label: "Feature stray", Group: "Elsewhere", GatesInbox: true, Feature: flag}
	withOnlyFeatureCategories(t, reports, stray)

	on := coreWithFeature(t, flag, true)
	keys := matrixCategoryKeys(getMatrix(t, on))
	if at := slices.Index(keys, reports.Key); at < 1 || keys[at-1] != CategoryAgentMessage {
		t.Errorf("matrix categories = %v, want %s right after the last category of its group", keys, reports.Key)
	}
	if keys[len(keys)-1] != stray.Key {
		t.Errorf("matrix categories = %v, want a category of a group nobody else has last", keys)
	}
	if listed := listedCategoryKeys(t, on); !slices.Contains(listed, reports.Key) {
		t.Errorf("listed categories = %v, want %s while its feature is on", listed, reports.Key)
	}
	if rr := do(on, http.MethodPut, "/api/v1/notify/preferences/categories", `{"category":"feature_reports","enabled":false}`); rr.Code != http.StatusOK {
		t.Errorf("PUT a feature category while its feature is on = %d, want 200 (body=%s)", rr.Code, rr.Body.String())
	}
	if code, resp := putCells(on, cell(reports.Key, inboxChannelType, true)); code != http.StatusOK {
		t.Errorf("PUT a feature category cell while its feature is on = %d, want 200 (body=%s)", code, resp)
	}

	off := coreWithFeature(t, flag, false)
	m := getMatrix(t, off)
	if keys := matrixCategoryKeys(m); len(keys) != len(Categories()) || slices.Contains(keys, reports.Key) {
		t.Errorf("matrix categories with the feature off = %v, want exactly the catalog", keys)
	}
	if listed := listedCategoryKeys(t, off); len(listed) != len(Categories()) || slices.Contains(listed, reports.Key) {
		t.Errorf("listed categories with the feature off = %v, want exactly the catalog", listed)
	}
	if rr := do(off, http.MethodPut, "/api/v1/notify/preferences/categories", `{"category":"feature_reports","enabled":false}`); rr.Code != http.StatusBadRequest {
		t.Errorf("PUT a feature category while its feature is off = %d, want 400 (body=%s)", rr.Code, rr.Body.String())
	}
	if code, resp := putCells(off, cell(reports.Key, inboxChannelType, false)); code != http.StatusBadRequest {
		t.Errorf("PUT a feature category cell while its feature is off = %d, want 400 (body=%s)", code, resp)
	}

	if cat, err := LookupCategory(reports.Key); err != nil || !cat.GatesInbox {
		t.Errorf("LookupCategory(%q) = %+v, %v; want it found so a mute set while its feature was on still applies", reports.Key, cat, err)
	}
}

func TestCategoryCatalog_AFeatureCategoryNeedsServicesThatTurnItsFeatureOn(t *testing.T) {
	n := &NotifyCore{}
	if !n.featureOn("") {
		t.Error("a category without a feature is not offered")
	}
	if n.featureOn("feature_reports") {
		t.Error("a feature category is offered with no services to read its feature from")
	}
	n.SetServices(featureServices{})
	if n.featureOn("feature_reports") {
		t.Error("a feature category is offered with no feature registry")
	}
}

func TestHTTP_Matrix_SavingOneCellKeepsAFeatureCategorysColumnOptOutWhileItsFeatureIsOff(t *testing.T) {
	const flag = "feature_reports"
	reports := Category{Key: "feature_reports", Label: "Feature reports", Group: groupAgentsAndTasks, GatesInbox: true, Feature: flag}
	withOnlyFeatureCategories(t, reports)
	core := coreWithFeature(t, flag, false)
	confirmChannel(t, core, devUser, "teams", `{"conversation_id":"T1"}`)
	if rr := do(core, http.MethodPut, "/api/v1/notify/preferences", `{"channelType":"teams","destinationKey":"","enabled":false}`); rr.Code != http.StatusOK {
		t.Fatalf("disable channel = %d %s", rr.Code, rr.Body.String())
	}

	if code, body := putCells(core, cell(CategoryAgentMessage, "teams", true)); code != http.StatusOK {
		t.Fatalf("PUT = %d %s", code, body)
	}
	setFeature(core, flag, true)

	m := getMatrix(t, core)
	if !cellState(t, m, CategoryAgentMessage, "teams").Enabled {
		t.Fatal("the requested cell is not on")
	}
	if cellState(t, m, reports.Key, "teams").Enabled {
		t.Error("a save made while the feature was off turned on its category's cell on a channel the user had switched off")
	}
	if !cellState(t, m, reports.Key, inboxChannelType).Enabled {
		t.Error("the feature category's inbox cell changed although the save did not touch the inbox")
	}
}
