// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"compress/gzip"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage/focus"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

func daysAgo(daysAgo int) time.Time {
	return time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -daysAgo)
}

func exportQuery(start, end time.Time) string {
	return usagePathExport + "?startDate=" + start.Format(time.DateOnly) + "&endDate=" + end.Format(time.DateOnly)
}

func newUsageExportAPI(t *testing.T) (*platpkg.PlatformCore, *entplatform.RouteDeps) {
	t.Helper()
	return newTestCore(t)
}

type exportedCall struct {
	day      time.Time
	host     string
	unpriced bool
}

func fileExportCalls(t *testing.T, db *store.DB, calls ...exportedCall) {
	t.Helper()
	entries := make([]store.SpendLedgerEntry, 0, len(calls))
	details := make([]store.SpendLedgerDetail, 0, len(calls))
	for _, c := range calls {
		e := store.SpendLedgerEntry{
			ID: idgen.New(), CompletedTime: c.day.Add(time.Hour).UnixMilli(),
			UserSub: new("user-1"), AgentName: new("research"), RootKind: new("agent"), RootName: new("research"),
			Surface: "agent", ModelName: new("sonnet"), TraceID: new(idgen.New()),
			UncachedInputTokens: 100, OutputTokens: 10,
		}
		if !c.unpriced {
			e.Cost = &spend.Cost{UncachedInput: 30_000 * 100, Output: 150_000 * 10}
		}
		entries = append(entries, e)
		d := store.SpendLedgerDetail{ID: e.ID, ModelKey: new("sonnet"), ResolvedModelName: new("anthropic.claude-sonnet-4-5")}
		if c.host != "" {
			d.ResolvedModelProvider = new(c.host)
		}
		details = append(details, d)
	}
	ledger := store.NewSpendLedgerRepo(db)
	if _, err := ledger.Insert(t.Context(), entries); err != nil {
		t.Fatalf("file ledger calls: %v", err)
	}
	if _, err := ledger.InsertDetails(t.Context(), details); err != nil {
		t.Fatalf("file ledger details: %v", err)
	}
}

type exportResponse struct {
	status  int
	header  http.Header
	trailer http.Header
	records [][]string
}

func downloadExport(t *testing.T, srv *httptest.Server, path string) exportResponse {
	t.Helper()
	resp, err := exportClient(srv).Get(srv.URL + platpkg.APIV2Prefix + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out := exportResponse{status: resp.StatusCode, header: resp.Header}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return out
	}
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		t.Fatalf("open the gzip stream: %v", err)
	}
	if out.records, err = csv.NewReader(gz).ReadAll(); err != nil {
		t.Fatalf("read the file: %v", err)
	}
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		t.Fatalf("drain the body: %v", err)
	}
	out.trailer = resp.Trailer
	return out
}

func exportStatus(srv *httptest.Server, path string) int {
	resp, err := exportClient(srv).Get(srv.URL + platpkg.APIV2Prefix + path)
	if err != nil {
		return 0
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return 0
	}
	return resp.StatusCode
}

func exportClient(srv *httptest.Server) *http.Client {
	c := *srv.Client()
	c.Timeout = 10 * time.Second
	return &c
}

func serveCore(t *testing.T, core *platpkg.PlatformCore) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(checkedAgainstSpec(t, auth.DevMiddleware()(core.Handler())))
	t.Cleanup(srv.Close)
	return srv
}

func column(t *testing.T, records [][]string, name string) []string {
	t.Helper()
	i := slices.Index(records[0], name)
	if i < 0 {
		t.Fatalf("the file has no %s column", name)
	}
	values := make([]string, 0, len(records)-1)
	for _, r := range records[1:] {
		values = append(values, r[i])
	}
	return values
}

func TestUsageExport_IsServedOnlyToACallerHoldingTheReadUsageScope(t *testing.T) {
	tests := []struct {
		name  string
		scope string
		want  int
	}{
		{name: "refuses a caller without the scope", scope: rbac.ScopeEvidenceRead, want: http.StatusForbidden},
		{name: "serves a caller holding the scope", scope: rbac.ScopeReadUsage, want: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			core, _ := newUsageExportAPI(t)
			rec := newAPIClient(t, core).call(http.MethodGet, exportQuery(daysAgo(1), daysAgo(1)), nil, tc.scope)
			expectStatus(t, rec, tc.want)
		})
	}
}

func TestUsageExport_RefusesARangeItWillNotExport(t *testing.T) {
	core, _ := newUsageExportAPI(t)
	api := newAPIClient(t, core)
	today := daysAgo(0)
	date := func(d time.Time) string { return d.Format(time.DateOnly) }
	tests := []struct {
		name        string
		query       string
		wantStatus  int
		wantDetails map[string][]string
	}{
		{
			name: "no dates are both required", query: "",
			wantStatus:  http.StatusUnprocessableEntity,
			wantDetails: map[string][]string{"startDate": {"is required"}, "endDate": {"is required"}},
		},
		{
			name: "a start that is not a date is a syntax error", query: "?startDate=yesterday&endDate=" + date(today),
			wantStatus:  http.StatusBadRequest,
			wantDetails: map[string][]string{"startDate": {"must be a date as YYYY-MM-DD"}},
		},
		{
			name: "an end before the start", query: "?startDate=" + date(today) + "&endDate=" + date(today.AddDate(0, 0, -1)),
			wantStatus:  http.StatusUnprocessableEntity,
			wantDetails: map[string][]string{"endDate": {"is before startDate"}},
		},
		{
			name: "32 days counting both ends", query: "?startDate=" + date(today.AddDate(0, 0, -31)) + "&endDate=" + date(today),
			wantStatus:  http.StatusUnprocessableEntity,
			wantDetails: map[string][]string{"endDate": {"is more than 31 days after startDate, counting both"}},
		},
		{
			name: "a start one day before the retained history", query: "?startDate=" + date(today.AddDate(0, 0, -90)) + "&endDate=" + date(today.AddDate(0, 0, -90)),
			wantStatus:  http.StatusUnprocessableEntity,
			wantDetails: map[string][]string{"startDate": {"is before the retained usage history of 90 days"}},
		},
		{
			name: "an end tomorrow", query: "?startDate=" + date(today) + "&endDate=" + date(today.AddDate(0, 0, 1)),
			wantStatus:  http.StatusUnprocessableEntity,
			wantDetails: map[string][]string{"endDate": {"is after today, in UTC"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := api.call(http.MethodGet, usagePathExport+tc.query, nil)
			expectStatus(t, rec, tc.wantStatus)
			if got := decodeError(t, rec).ValidationDetails; !maps.EqualFunc(got, tc.wantDetails, slices.Equal) {
				t.Errorf("validationDetails = %v, want %v", got, tc.wantDetails)
			}
		})
	}
}

func TestUsageExport_AcceptsTheLastDayOfEachLimit(t *testing.T) {
	core, _ := newUsageExportAPI(t)
	api := newAPIClient(t, core)
	tests := []struct {
		name       string
		start, end time.Time
	}{
		{name: "31 days counting both ends, ending today", start: daysAgo(30), end: daysAgo(0)},
		{name: "the oldest retained day", start: daysAgo(89), end: daysAgo(89)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			expectStatus(t, api.call(http.MethodGet, exportQuery(tc.start, tc.end), nil), http.StatusOK)
		})
	}
}

func TestUsageExport_StreamsTheRangeAndCountsWhatItLeavesOut(t *testing.T) {
	core, deps := newUsageExportAPI(t)
	today := daysAgo(0)
	first, last := today.AddDate(0, 0, -3), today.AddDate(0, 0, -2)
	fileExportCalls(t, deps.DB,
		exportedCall{day: today.AddDate(0, 0, -4), host: "bedrock"},
		exportedCall{day: first, host: "bedrock"},
		exportedCall{day: last, host: "bedrock"},
		exportedCall{day: last, host: "bedrock", unpriced: true},
		exportedCall{day: last, unpriced: true},
		exportedCall{day: last},
		exportedCall{day: today.AddDate(0, 0, -1), host: "bedrock"},
		exportedCall{day: today, host: "bedrock"},
	)

	got := downloadExport(t, serveCore(t, core), exportQuery(first, last))

	if got.status != http.StatusOK {
		t.Fatalf("export answered %d, want 200", got.status)
	}
	wantHeaders := map[string]string{
		"Content-Type":            "application/gzip",
		"Content-Disposition":     "attachment; filename*=UTF-8''sam-focus-" + first.Format(time.DateOnly) + "-" + last.Format(time.DateOnly) + ".csv.gz",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": "sandbox",
	}
	for name, want := range wantHeaders {
		if v := got.header.Get(name); v != want {
			t.Errorf("header %s = %q, want %q", name, v, want)
		}
	}
	firstStart, lastStart := first.Format(time.RFC3339), last.Format(time.RFC3339)
	wantColumns := map[string][]string{
		"ChargePeriodStart":   {firstStart, firstStart, lastStart, lastStart},
		"ChargeDescription":   {"sonnet input tokens", "sonnet output tokens", "sonnet input tokens", "sonnet output tokens"},
		"BillingAccountId":    {"test-ns", "test-ns", "test-ns", "test-ns"},
		"x_SamPeriodComplete": {"true", "true", "true", "true"},
	}
	for name, want := range wantColumns {
		if values := column(t, got.records, name); !slices.Equal(values, want) {
			t.Errorf("column %s = %v, want %v", name, values, want)
		}
	}
	wantTrailers := map[string]string{
		"X-Sam-Row-Count":            "4",
		"X-Sam-Unpriced-Calls-Exact": "2",
		"X-Sam-No-Host-Calls-Exact":  "1",
		"X-Sam-No-Host-Cost-Exact":   "0.0004500000",
	}
	for name, want := range wantTrailers {
		if v := got.trailer.Get(name); v != want {
			t.Errorf("trailer %s = %q, want %q", name, v, want)
		}
	}
}

func TestUsageExport_HeadersEstimateWhatItLeavesOutFromTheRollups(t *testing.T) {
	core, deps := newUsageExportAPI(t)
	day := daysAgo(1 + usageExportSettledLagDays)
	fileExportCalls(t, deps.DB,
		exportedCall{day: day, host: "bedrock"},
		exportedCall{day: day, host: "bedrock", unpriced: true},
		exportedCall{day: day, unpriced: true},
		exportedCall{day: day},
	)
	if err := store.NewSpendRollupRepo(deps.DB).RefreshDay(t.Context(), day.UnixMilli(), false); err != nil {
		t.Fatalf("refresh the rollups: %v", err)
	}

	srv := serveCore(t, core)

	beforeReconcile := downloadExport(t, srv, exportQuery(day, day))
	if err := store.NewSpendRollupRepo(deps.DB).MarkReconciled(t.Context(), time.Now().UnixMilli()); err != nil {
		t.Fatalf("mark the rollups reconciled: %v", err)
	}
	afterReconcile := downloadExport(t, srv, exportQuery(day, day))

	want := map[string]string{
		"X-Sam-Unpriced-Calls": "2",
		"X-Sam-No-Host-Calls":  "1",
		"X-Sam-No-Host-Cost":   "0.0004500000",
	}
	for name, w := range want {
		if v := beforeReconcile.header.Get(name); v != w {
			t.Errorf("header %s = %q, want %q", name, v, w)
		}
	}
	if before, after := beforeReconcile.header.Get(headerCountsSettled), afterReconcile.header.Get(headerCountsSettled); before != "false" || after != "true" {
		t.Errorf("%s = %q before the reconcile and %q after, want false then true", headerCountsSettled, before, after)
	}
}

func TestUsageExport_AnEmptyRangeIsTheHeaderRowAlone(t *testing.T) {
	core, _ := newUsageExportAPI(t)

	got := downloadExport(t, serveCore(t, core), exportQuery(daysAgo(3), daysAgo(1)))

	if got.status != http.StatusOK || len(got.records) != 1 || got.trailer.Get("X-Sam-Row-Count") != "0" {
		t.Errorf("an empty range answered %d with %d records and X-Sam-Row-Count %q, want 200, the header row alone and 0",
			got.status, len(got.records), got.trailer.Get("X-Sam-Row-Count"))
	}
	for name, want := range map[string]string{
		headerUnpricedCalls: "0", headerNoHostCalls: "0", headerNoHostCost: "0.0000000000", headerCountsSettled: "false",
	} {
		if v := got.header.Get(name); v != want {
			t.Errorf("with no rollups yet, header %s = %q, want %q", name, v, want)
		}
	}
}

func TestCountsSettled(t *testing.T) {
	t.Parallel()
	const midnight = int64(1_762_646_400_000)
	const day = int64(86_400_000)
	tests := []struct {
		name       string
		to         int64
		reconciled *int64
		want       bool
	}{
		{name: "never reconciled", to: midnight - 10*day, want: false},
		{name: "range ends two days before a midnight reconcile", to: midnight - 2*day, reconciled: new(midnight), want: true},
		{name: "range ends one day before a midnight reconcile", to: midnight - day, reconciled: new(midnight), want: false},
		{name: "a reconcile during a day counts from the next midnight", to: midnight - day, reconciled: new(midnight + 3_600_000), want: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := countsSettled(tc.to, tc.reconciled); got != tc.want {
				t.Errorf("countsSettled(%d, %v) = %v, want %v", tc.to, tc.reconciled, got, tc.want)
			}
		})
	}
}

type scriptedReader struct {
	day      func(ctx context.Context, day int64) (store.SpendExportDay, error)
	estimate func() error
}

func (s scriptedReader) Day(ctx context.Context, day int64, _ time.Duration) (store.SpendExportDay, error) {
	return s.day(ctx, day)
}

func (s scriptedReader) Estimate(context.Context, int64, int64, time.Duration) (store.SpendExportEstimate, error) {
	if s.estimate != nil {
		if err := s.estimate(); err != nil {
			return store.SpendExportEstimate{}, err
		}
	}
	return store.SpendExportEstimate{}, nil
}

func emptyDay(context.Context, int64) (store.SpendExportDay, error) {
	return store.SpendExportDay{Rows: []store.SpendExportRow{}}, nil
}

func serveExportOver(t *testing.T, reader spendExportReader) *httptest.Server {
	t.Helper()
	core, _ := newUsageExportAPI(t)
	h := newUsageExportHandler(reader, focus.Account{ID: "mesh-1", Name: "mesh-1"}, slog.Default())
	mux := http.NewServeMux()
	register(mux, core, false, usageExportRoutes(h))
	srv := httptest.NewServer(auth.DevMiddleware()(mux))
	t.Cleanup(srv.Close)
	return srv
}

func TestUsageExport_RunsAFewExportsPerServerAtOnce(t *testing.T) {
	reading, release := make(chan struct{}, usageExportsAtOncePerServer), make(chan struct{})
	srv := serveExportOver(t, scriptedReader{day: func(ctx context.Context, day int64) (store.SpendExportDay, error) {
		reading <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return emptyDay(ctx, day)
	}})
	path := exportQuery(daysAgo(1), daysAgo(1))
	running := make(chan int, usageExportsAtOncePerServer)
	for range usageExportsAtOncePerServer {
		go func() { running <- exportStatus(srv, path) }()
	}
	for range usageExportsAtOncePerServer {
		select {
		case <-reading:
		case <-time.After(10 * time.Second):
			t.Fatal("an export within the limit never started reading")
		}
	}

	busy := downloadExport(t, srv, path)

	if busy.status != http.StatusTooManyRequests || busy.header.Get("Retry-After") != "60" {
		t.Errorf("an export past the limit answered %d with Retry-After %q, want 429 and 60", busy.status, busy.header.Get("Retry-After"))
	}
	close(release)
	for range usageExportsAtOncePerServer {
		select {
		case status := <-running:
			if status != http.StatusOK {
				t.Errorf("an export within the limit answered %d, want 200", status)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("an export within the limit never finished")
		}
	}
	if again := downloadExport(t, srv, path); again.status != http.StatusOK {
		t.Errorf("an export after the others finished answered %d, want 200", again.status)
	}
}

func TestUsageExport_AHeadRequestRunsNoExport(t *testing.T) {
	logs := captureLogs(t)
	var estimates atomic.Int32
	srv := serveExportOver(t, scriptedReader{day: emptyDay, estimate: func() error { estimates.Add(1); return nil }})

	resp, err := exportClient(srv).Head(srv.URL + platpkg.APIV2Prefix + exportQuery(daysAgo(1), daysAgo(1)))
	if err != nil {
		t.Fatalf("head: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed || estimates.Load() != 0 || len(usageReadLines(logs.String())) != 0 {
		t.Errorf("HEAD answered %d after %d estimates and %d usage read lines; want 405, none and none",
			resp.StatusCode, estimates.Load(), len(usageReadLines(logs.String())))
	}
}

func TestUsageExport_AnExportThatFailsBeforeItsFileFreesTheServer(t *testing.T) {
	var estimates atomic.Int32
	srv := serveExportOver(t, scriptedReader{day: emptyDay, estimate: func() error {
		if estimates.Add(1) == 1 {
			return errors.New("statement timeout")
		}
		return nil
	}})
	path := exportQuery(daysAgo(1), daysAgo(1))

	failed := downloadExport(t, srv, path)
	next := downloadExport(t, srv, path)

	if failed.status != http.StatusInternalServerError || next.status != http.StatusOK {
		t.Errorf("a failed estimate then a retry answered %d and %d, want 500 and 200", failed.status, next.status)
	}
}

func TestUsageExport_AFailurePartwayBreaksTheTransferAndFreesTheServer(t *testing.T) {
	logs := captureLogs(t)
	first, second := daysAgo(2), daysAgo(1)
	srv := serveExportOver(t, scriptedReader{day: func(_ context.Context, day int64) (store.SpendExportDay, error) {
		if day == second.UnixMilli() {
			return store.SpendExportDay{}, errors.New("statement timeout")
		}
		return store.SpendExportDay{Rows: []store.SpendExportRow{{
			ServedModel: "anthropic.claude-sonnet-4-5", Host: "bedrock", Bucket: store.SpendBucketOutput,
			ModelName: new("sonnet"), Rate: 150_000, Calls: 1, Tokens: 10, Cost: 1_500_000,
		}}}, nil
	}})
	resp, err := exportClient(srv).Get(srv.URL + platpkg.APIV2Prefix + exportQuery(first, second))
	if err != nil {
		t.Fatalf("the request failed before the status arrived: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	_, readErr := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK || readErr == nil || resp.Trailer.Get("X-Sam-Row-Count") != "" {
		t.Errorf("status %d, body read error %v, X-Sam-Row-Count %q; want 200 sent before the failing day, a broken transfer and no trailers",
			resp.StatusCode, readErr, resp.Trailer.Get("X-Sam-Row-Count"))
	}
	if !strings.Contains(logs.String(), `"msg":"`+logUsageExportFailedPartway+`"`) ||
		!strings.Contains(logs.String(), `"actor":"`+auth.DevIdentity().UserID()+`"`) {
		t.Errorf("the failure was not logged with the caller who started the export: %s", logs.String())
	}
	for range usageExportsAtOncePerServer {
		if next := downloadExport(t, srv, exportQuery(first, first)); next.status != http.StatusOK {
			t.Fatalf("an export after a broken one answered %d, want 200", next.status)
		}
	}
}

func TestUsageExport_IsAuditedAsACrossUserReadOnlyWhenItsFileStarts(t *testing.T) {
	logs := captureLogs(t)
	core, deps := newUsageExportAPI(t)
	day := daysAgo(1)
	fileExportCalls(t, deps.DB, exportedCall{day: day, host: "bedrock"})
	srv := serveCore(t, core)

	refused := downloadExport(t, srv, exportQuery(day, day.AddDate(0, 0, -1)))
	if refused.status != http.StatusUnprocessableEntity {
		t.Fatalf("a range ending before it starts answered %d, want 422", refused.status)
	}
	if lines := usageReadLines(logs.String()); len(lines) != 0 {
		t.Errorf("a refused export was audited as a read: %v", lines)
	}

	if got := downloadExport(t, srv, exportQuery(day, day)); got.status != http.StatusOK {
		t.Fatalf("export answered %d, want 200", got.status)
	}

	lines := usageReadLines(logs.String())
	if len(lines) != 1 {
		t.Fatalf("an export wrote %d usage read lines, want one: %v", len(lines), lines)
	}
	line, date := lines[0], day.Format(time.DateOnly)
	if line["level"] != "INFO" || line["crossUser"] != true || line["actor"] != auth.DevIdentity().UserID() ||
		line["route"] != http.MethodGet+" "+platpkg.APIV2Prefix+usagePathExport ||
		line["startDate"] != date || line["endDate"] != date {
		t.Errorf("export audit = %v, want INFO by the caller on %s for %s to %s", line, usagePathExport, date, date)
	}
	if _, hasSubject := line["subjectID"]; hasSubject {
		t.Errorf("export audit = %v, want no subjectID, since it covers every user", line)
	}
}
