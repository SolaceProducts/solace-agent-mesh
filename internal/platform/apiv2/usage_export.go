// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package apiv2

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	entplatform "github.com/SolaceProducts/solace-agent-mesh/internal/platform/admin"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/governor"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage/focus"
	"github.com/SolaceProducts/solace-agent-mesh/internal/pricing"
)

const (
	usagePathExport             = "/usage/export"
	usageExportMaxDays          = 31
	usageExportDayTimeout       = 60 * time.Second
	usageExportRetryAfter       = time.Minute
	usageExportStallTimeout     = time.Minute
	usageExportsAtOncePerServer = 2
	usageExportFileType         = "application/gzip"
	usageExportRetainedDays     = int(governor.RetentionPeriod / (24 * time.Hour))
	msgUsageExportBusy          = "Too many usage exports are running on this server; try again later"
	usageExportSettledLagDays   = 2
	usageExportLoggerName       = "usage-export"
	logUsageExportFailedPartway = "usage export failed partway; connection aborted"
)

const (
	headerUnpricedCalls       = "X-Sam-Unpriced-Calls"
	headerNoHostCalls         = "X-Sam-No-Host-Calls"
	headerNoHostCost          = "X-Sam-No-Host-Cost"
	headerCountsSettled       = "X-Sam-Counts-Settled"
	trailerRowCount           = "X-Sam-Row-Count"
	trailerUnpricedCallsExact = "X-Sam-Unpriced-Calls-Exact"
	trailerNoHostCallsExact   = "X-Sam-No-Host-Calls-Exact"
	trailerNoHostCostExact    = "X-Sam-No-Host-Cost-Exact"
)

var usageExportTrailers = []string{trailerRowCount, trailerUnpricedCallsExact, trailerNoHostCallsExact, trailerNoHostCostExact}

func usageExportRoutesOf(deps *entplatform.RouteDeps, core *platpkg.PlatformCore, logger *slog.Logger) []Route {
	if deps.DB == nil || core == nil {
		return nil
	}
	h := newUsageExportHandler(store.NewSpendExportRepo(deps.DB), usageExportAccount(core.Config()), logger)
	return usageExportRoutes(h)
}

func usageExportRoutes(h *usageExportHandler) []Route {
	return []Route{
		{Method: http.MethodGet, Path: usagePathExport, Gate: GateUsageRead,
			Stability: StabilityDraft,
			Doc: Doc{ID: "getUsageExport", Summary: "Get the LLM spend as a FinOps FOCUS file",
				Text: "Returns the LLM spend recorded from startDate to endDate, both UTC dates and both included, as a gzipped FinOps FOCUS 1.4 CSV file with one row per day, user, agent, workflow, entrypoint, model, token bucket and rate. " +
					"Rows are cost allocation, never billing. " +
					"The estimated cost is in ListCost and ContractedCost, and BilledCost is 0. " +
					"If the range is longer than " + strconv.Itoa(usageExportMaxDays) + " days, starts before the " + strconv.Itoa(usageExportRetainedDays) + " days of retained history or ends after today, the request fails with 422. " +
					"Calls with no price and calls with no recorded host are left out of the file and counted. " +
					"The " + headerUnpricedCalls + ", " + headerNoHostCalls + " and " + headerNoHostCost + " headers estimate those counts from the daily summaries. " +
					"The estimates are exact when " + headerCountsSettled + " is true. " +
					"The " + trailerUnpricedCallsExact + ", " + trailerNoHostCallsExact + " and " + trailerNoHostCostExact + " trailers carry the exact counts, and " + trailerRowCount + " carries the number of data rows in the file. " +
					"If the export fails after the file has started, the connection breaks and the file does not decompress. " +
					"If " + strconv.Itoa(usageExportsAtOncePerServer) + " exports are already running on the server, the request fails with 429 and a Retry-After header.",
				Tag: usageTag, Errors: []int{http.StatusTooManyRequests}, FileTypes: []string{usageExportFileType}},
			Handler: Handle(h.export, "Unable to export the usage")},
	}
}

func usageExportAccount(cfg *platpkg.PlatformConfig) focus.Account {
	id := cmp.Or(cfg.AgentMeshID, cfg.Namespace)
	return focus.Account{ID: id, Name: id}
}

type spendExportReader interface {
	Day(ctx context.Context, day int64, timeout time.Duration) (store.SpendExportDay, error)
	Estimate(ctx context.Context, fromDay, toDay int64, timeout time.Duration) (store.SpendExportEstimate, error)
}

type usageExportHandler struct {
	reader     spendExportReader
	account    focus.Account
	logger     *slog.Logger
	now        func() time.Time
	dayTimeout time.Duration
	slots      chan struct{}
}

func newUsageExportHandler(reader spendExportReader, account focus.Account, logger *slog.Logger) *usageExportHandler {
	return &usageExportHandler{
		reader:     reader,
		account:    account,
		logger:     logger.With("logger_name", usageExportLoggerName),
		now:        time.Now,
		dayTimeout: usageExportDayTimeout,
		slots:      make(chan struct{}, usageExportsAtOncePerServer),
	}
}

type usageExportRequest struct {
	StrictRequest
	StartDate string `query:"startDate" json:"-" example:"2026-10-01"`
	EndDate   string `query:"endDate" json:"-" example:"2026-10-31"`
}

type usageExportRange struct {
	from, to           int64
	startDate, endDate string
}

func (h *usageExportHandler) export(ctx context.Context, req usageExportRequest) (StreamedFile, error) {
	now := h.now()
	rng, err := parseUsageExportRange(req, now)
	if err != nil {
		return StreamedFile{}, err
	}
	select {
	case h.slots <- struct{}{}:
	default:
		return StreamedFile{}, RetryAfter(&CallerError{Status: http.StatusTooManyRequests, Message: msgUsageExportBusy}, usageExportRetryAfter)
	}
	release := func() { <-h.slots }
	handedToWrite := false
	defer func() {
		if !handedToWrite {
			release()
		}
	}()
	estimate, err := h.reader.Estimate(ctx, rng.from, rng.to, h.dayTimeout)
	if err != nil {
		return StreamedFile{}, err
	}
	entplatform.AuditUsageRead(ctx, h.logger, http.MethodGet+" "+platpkg.APIV2Prefix+usagePathExport, "",
		"startDate", rng.startDate, "endDate", rng.endDate)
	handedToWrite = true
	return StreamedFile{
		ContentType:  usageExportFileType,
		StallTimeout: usageExportStallTimeout,
		Filename:     "sam-focus-" + rng.startDate + "-" + rng.endDate + ".csv.gz",
		Headers: map[string]string{
			headerUnpricedCalls: strconv.FormatInt(estimate.Excluded.UnpricedCalls, 10),
			headerNoHostCalls:   strconv.FormatInt(estimate.Excluded.NoHostCalls, 10),
			headerNoHostCost:    pricing.FormatCost(estimate.Excluded.NoHostCost),
			headerCountsSettled: strconv.FormatBool(countsSettled(rng.to, estimate.ReconciledTime)),
		},
		Trailers: usageExportTrailers,
		Write: func(w io.Writer, flush func()) (map[string]string, error) {
			defer release()
			return h.writeFile(ctx, w, flush, rng, now)
		},
	}, nil
}

func countsSettled(to int64, reconciledTime *int64) bool {
	if reconciledTime == nil {
		return false
	}
	return to <= store.SpendRollupDayEnd(*reconciledTime)-usageExportSettledLagDays*store.SpendRollupDayMillis
}

func (h *usageExportHandler) writeFile(ctx context.Context, w io.Writer, flush func(), rng usageExportRange, now time.Time) (map[string]string, error) {
	fw, err := focus.NewWriter(w, h.account, now)
	if err != nil {
		h.logFailure(ctx, rng.from, 0, store.SpendExportExcluded{}, err)
		return nil, err
	}
	var excluded store.SpendExportExcluded
	for day := rng.from; day < rng.to; day += store.SpendRollupDayMillis {
		read, err := h.reader.Day(ctx, day, h.dayTimeout)
		if err == nil {
			err = fw.WriteDay(day, read.Rows)
		}
		if err != nil {
			h.logFailure(ctx, day, fw.Rows(), excluded, err)
			return nil, err
		}
		excluded.UnpricedCalls += read.Excluded.UnpricedCalls
		excluded.NoHostCalls += read.Excluded.NoHostCalls
		excluded.NoHostCost += read.Excluded.NoHostCost
		flush()
	}
	if err := fw.Close(); err != nil {
		h.logFailure(ctx, rng.to, fw.Rows(), excluded, err)
		return nil, err
	}
	return map[string]string{
		trailerRowCount:           strconv.FormatInt(fw.Rows(), 10),
		trailerUnpricedCallsExact: strconv.FormatInt(excluded.UnpricedCalls, 10),
		trailerNoHostCallsExact:   strconv.FormatInt(excluded.NoHostCalls, 10),
		trailerNoHostCostExact:    pricing.FormatCost(excluded.NoHostCost),
	}, nil
}

func (h *usageExportHandler) logFailure(ctx context.Context, day, rows int64, excluded store.SpendExportExcluded, err error) {
	level := slog.LevelWarn
	if clientLeft := ctx.Err() != nil; clientLeft {
		level = slog.LevelDebug
	}
	h.logger.Log(ctx, level, logUsageExportFailedPartway, append(exportActor(ctx),
		"day", time.UnixMilli(day).UTC().Format(time.DateOnly), "rowsWritten", rows,
		"unpricedCalls", excluded.UnpricedCalls, "noHostCalls", excluded.NoHostCalls, "error", err)...)
}

func exportActor(ctx context.Context) []any {
	id, ok := auth.SubjectFromContext(ctx)
	if !ok || id == nil {
		return nil
	}
	actor := []any{"actor", id.UserID(), "actorUserID", id.PlatformUserID()}
	if cred := id.CredentialID(); cred != "" {
		actor = append(actor, "credentialID", cred)
	}
	return actor
}

func parseUsageExportRange(req usageExportRequest, now time.Time) (usageExportRange, error) {
	syntax := map[string][]string{}
	dates := map[string]time.Time{}
	for _, d := range []struct{ field, value string }{{"startDate", req.StartDate}, {"endDate", req.EndDate}} {
		if d.value == "" {
			continue
		}
		t, err := time.Parse(time.DateOnly, d.value)
		if err != nil {
			syntax[d.field] = []string{"must be a date as YYYY-MM-DD"}
			continue
		}
		dates[d.field] = t
	}
	if len(syntax) > 0 {
		return usageExportRange{}, &CallerError{Status: http.StatusBadRequest, Message: msgInvalidQueryParam, Details: syntax}
	}
	if problems := usageExportRangeProblems(req, dates, now); len(problems) > 0 {
		return usageExportRange{}, &CallerError{Status: http.StatusUnprocessableEntity, Message: msgInvalidQueryParam, Details: problems}
	}
	return usageExportRange{
		from: dates["startDate"].UnixMilli(), to: dates["endDate"].UnixMilli() + store.SpendRollupDayMillis,
		startDate: req.StartDate, endDate: req.EndDate,
	}, nil
}

func usageExportRangeProblems(req usageExportRequest, dates map[string]time.Time, now time.Time) map[string][]string {
	problems := map[string][]string{}
	start, hasStart := dates["startDate"]
	end, hasEnd := dates["endDate"]
	if req.StartDate == "" {
		problems["startDate"] = append(problems["startDate"], "is required")
	}
	if req.EndDate == "" {
		problems["endDate"] = append(problems["endDate"], "is required")
	}
	if hasStart && start.UnixMilli() < governor.RetentionFloor(now) {
		problems["startDate"] = append(problems["startDate"], "is before the retained usage history of "+strconv.Itoa(usageExportRetainedDays)+" days")
	}
	today := now.UTC().Truncate(24 * time.Hour)
	if hasEnd && end.After(today) {
		problems["endDate"] = append(problems["endDate"], "is after today, in UTC")
	}
	switch {
	case !hasStart || !hasEnd:
	case end.Before(start):
		problems["endDate"] = append(problems["endDate"], "is before startDate")
	case end.Sub(start)/(24*time.Hour)+1 > usageExportMaxDays:
		problems["endDate"] = append(problems["endDate"], "is more than "+strconv.Itoa(usageExportMaxDays)+" days after startDate, counting both")
	}
	return problems
}
