// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/tool"
)

const (
	usageDefaultLimit = 10
	usageMaxLimit     = 100
	usageDateLayout   = "2006-01-02"
	usageLabelLayout  = "Jan 2, 2006"
	usageAsOfLayout   = "Jan 2, 2006 15:04 UTC"

	usageResolveLimit     = 10
	usageExactSearchLimit = 100

	usagePeriodToday = "today"

	usagePopulationAll      = "all"
	usagePopulationSpenders = "spenders"
	usageScopeSelf          = "self"

	usageReportDataDesc   = "Usage report data (the platform's raw JSON for transform_data_with_jmespath; not for the end user)"
	usageReportDigestDesc = "Usage report figures, as the embed renders them (LLM reasoning only; never paste)"
	usageReportTitle      = "Usage report"
)

var usagePeriodLabels = map[string]string{
	usagePeriodToday: "today",
	"this_month":     "this month",
	"last_month":     "last month",
	"last_7_days":    "the last 7 days",
	"last_30_days":   "the last 30 days",
	"last_90_days":   "the last 90 days",
}

var usagePeriodEnum = []string{usagePeriodToday, "this_month", "last_month", "last_7_days", "last_30_days", "last_90_days"}

var usageKinds = map[string]struct {
	singular, subjectArg string
	byName               bool
}{
	"agents":    {"agent", "agent", true},
	"workflows": {"workflow", "workflow", true},
	"users":     {"user", "user", false},
	"models":    {"model", "model", true},
}

var usageKindOrder = []string{"agents", "workflows", "users", "models"}

const (
	usageRoutePrefix  = "usage/"
	usageSummaryRoute = usageRoutePrefix + "summary"
	usageIDOrName     = "id (UUID) or name"
)

const (
	usageErrUnknownResource  = "unknown resource: usage"
	usageErrNotFound         = "no usage subject has that id or name"
	usageErrBusy             = "usage: usage figures took too long to read"
	usageErrBreakdownRefused = "usage: a breakdown of usage by agent, workflow, user or model requires"
	usageErrUnavailable      = "usage: usage reporting is not available"
	usageErrIdentity         = "usage: an authenticated identity is required"
	usageErrReadFailed       = "usage: usage figures could not be read"
	usageErrAppNotFound      = "app not found: "
)

type ReportUsageTool struct {
	tool.SideEffectingTool
	artifactToolBase
	now func() time.Time
}

func NewReportUsageTool() *ReportUsageTool {
	return &ReportUsageTool{now: time.Now}
}

func (t *ReportUsageTool) Name() string { return "report_usage" }

func (t *ReportUsageTool) Description() string {
	return "Reports LLM cost and tokens for a window, the same figures as the Cost and Token Usage " +
		"dashboard, priced with the admin-set model prices. Use it for every cost or spend question; never " +
		"compute or estimate a cost yourself. Windows are only `period` (today, this_month, last_month, " +
		"last_7_days, last_30_days, last_90_days; default this_month) or `startDate` + `endDate` (whole UTC " +
		"days) — never an activity window such as 24h. Pass `breakdown` to list cost per agent, workflow, user " +
		"or model, or ONE of `agent`, `workflow`, `model` (id or name) or `user` (id) for a single subject; " +
		"not both. The result message is an «artifact_content» embed that expands into the rendered report, " +
		"sometimes followed by one follow-up question: return the whole message VERBATIM and never re-render, " +
		"retype or restate the report. The same figures come inline in 'usage_report_..._digest.json'. That " +
		"message is the whole answer: add nothing to it unless the user asked something the report does not " +
		"answer, and then add only what it does not say, using only those figures. Calls on a model with no price show \"no price set\"; never present " +
		"them as $0 or as free. A report headed \"Your own usage\" covers only the caller's own usage: present " +
		"it as theirs and say nothing about anyone else's. When the message says no usage was found, say " +
		"exactly that; do not suggest the subject exists but is hidden. The platform's raw JSON is saved as a " +
		"JSON artifact named 'usage_report_..._data.json' (see artifacts_created) for " +
		"transform_data_with_jmespath — daily figures, workflow nodes and a user's top agents are only there. " +
		"Never paste that artifact or volunteer its existence."
}

func (t *ReportUsageTool) RequiredScopes() []string { return nil }

func (t *ReportUsageTool) Parameters() *tool.JSONSchema {
	subject := func(kind, how string) map[string]any {
		return map[string]any{"type": "string", "description": "One " + kind + ", by " + how + ". Not with `breakdown` or another subject."}
	}
	return &tool.JSONSchema{
		Type: "object",
		Properties: map[string]any{
			"period": map[string]any{
				"type": "string", "enum": usagePeriodEnum,
				"description": "The window. today is the current UTC day. Default this_month. Not with startDate/endDate.",
			},
			"startDate": map[string]any{"type": "string", "description": "First UTC day of a custom window, YYYY-MM-DD. Requires endDate."},
			"endDate":   map[string]any{"type": "string", "description": "Last UTC day of a custom window, YYYY-MM-DD, included. Requires startDate."},
			"breakdown": map[string]any{
				"type": "string", "enum": usageKindOrder,
				"description": "List subjects of this kind by cost, highest first. Not with a single subject.",
			},
			"agent":    subject("agent", usageIDOrName),
			"workflow": subject("workflow", usageIDOrName),
			"model":    subject("model", usageIDOrName),
			"user":     subject("user", "id (UUID) only"),
			"limit": map[string]any{
				"type": "integer", "minimum": 1, "maximum": usageMaxLimit, "default": usageDefaultLimit,
				"description": "Rows in a breakdown.",
			},
		},
	}
}

func (t *ReportUsageTool) ResultSchema() *tool.JSONSchema {
	return emptyResultSchema()
}

type usageQuery struct {
	period    string
	startDate string
	endDate   string
	breakdown string
	subject   *usageSubjectRef
	limit     int
}

type usageSubjectRef struct {
	kind string
	ref  string
	isID bool
}

type usageBody struct {
	Period     string `json:"period,omitempty"`
	StartDate  string `json:"startDate,omitempty"`
	EndDate    string `json:"endDate,omitempty"`
	Name       string `json:"name,omitempty"`
	PageSize   int    `json:"pageSize,omitempty"`
	Population string `json:"population,omitempty"`
}

func parseUsageQuery(args map[string]any, now time.Time) (usageQuery, error) {
	q := usageQuery{
		period:    strings.TrimSpace(stringArg(args, "period")),
		startDate: strings.TrimSpace(stringArg(args, "startDate")),
		endDate:   strings.TrimSpace(stringArg(args, "endDate")),
		breakdown: strings.TrimSpace(stringArg(args, "breakdown")),
		limit:     usageDefaultLimit,
	}
	var problems []string
	switch {
	case q.period != "" && (q.startDate != "" || q.endDate != ""):
		problems = append(problems, "pass either period or startDate and endDate, not both")
	case q.period != "":
		if _, ok := usagePeriodLabels[q.period]; !ok {
			problems = append(problems, "period must be one of "+strings.Join(usagePeriodEnum, ", "))
		}
	case q.startDate != "" || q.endDate != "":
		problems = append(problems, usageDateProblems(q.startDate, q.endDate)...)
	default:
		q.period = "this_month"
	}
	if q.period == usagePeriodToday {
		q.startDate = now.UTC().Format(usageDateLayout)
		q.endDate = q.startDate
	}
	if q.breakdown != "" {
		if _, ok := usageKinds[q.breakdown]; !ok {
			problems = append(problems, "breakdown must be one of "+strings.Join(usageKindOrder, ", "))
		}
	}
	var subjects []usageSubjectRef
	for _, kind := range usageKindOrder {
		if ref := strings.TrimSpace(stringArg(args, usageKinds[kind].subjectArg)); ref != "" {
			subjects = append(subjects, usageSubjectRef{kind: kind, ref: ref, isID: isCanonicalUUID(ref)})
		}
	}
	switch {
	case len(subjects) > 1:
		problems = append(problems, "name at most one of agent, workflow, user or model")
	case len(subjects) == 1 && q.breakdown != "":
		problems = append(problems, "pass either breakdown or a single subject, not both")
	case len(subjects) == 1 && !usageKinds[subjects[0].kind].byName && !subjects[0].isID:
		problems = append(problems, "user must be a user id (UUID); users cannot be looked up by name")
	case len(subjects) == 1:
		q.subject = &subjects[0]
	}
	if limit, ok := optionalIntArg(args, "limit"); !ok || (args["limit"] != nil && (limit < 1 || limit > usageMaxLimit)) {
		problems = append(problems, fmt.Sprintf("limit must be a whole number from 1 to %d", usageMaxLimit))
	} else if args["limit"] != nil {
		q.limit = limit
	}
	if len(problems) > 0 {
		return usageQuery{}, errors.New("Invalid report_usage arguments: " + strings.Join(problems, "; ") + ".")
	}
	return q, nil
}

func usageDateProblems(startDate, endDate string) []string {
	if startDate == "" || endDate == "" {
		return []string{"startDate and endDate go together"}
	}
	start, startErr := time.Parse(usageDateLayout, startDate)
	end, endErr := time.Parse(usageDateLayout, endDate)
	var problems []string
	if startErr != nil {
		problems = append(problems, "startDate must be a date, YYYY-MM-DD")
	}
	if endErr != nil {
		problems = append(problems, "endDate must be a date, YYYY-MM-DD")
	}
	if startErr == nil && endErr == nil && start.After(end) {
		problems = append(problems, "startDate must not be after endDate")
	}
	return problems
}

func isCanonicalUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil && len(s) == len(uuid.Nil.String())
}

func (q usageQuery) windowBody() usageBody {
	if q.period == usagePeriodToday || q.period == "" {
		return usageBody{StartDate: q.startDate, EndDate: q.endDate}
	}
	return usageBody{Period: q.period}
}

func (q usageQuery) windowPhrase() string {
	if q.period != "" {
		return usagePeriodLabels[q.period]
	}
	start, _ := time.Parse(usageDateLayout, q.startDate)
	end, _ := time.Parse(usageDateLayout, q.endDate)
	if q.startDate == q.endDate {
		return start.Format(usageLabelLayout)
	}
	return usageDayRange(start, end)
}

func (q usageQuery) fileStem() string {
	stem := "usage_report_"
	if q.period != "" {
		stem += q.period
	} else {
		stem += q.startDate + "_" + q.endDate
	}
	switch {
	case q.breakdown != "":
		stem += "_by-" + q.breakdown
	case q.subject != nil:
		stem += "_" + usageKinds[q.subject.kind].singular + "-" + usageSubjectDigest(q.subject.ref)
	}
	return stem
}

func usageSubjectDigest(ref string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(ref)))
	return hex.EncodeToString(sum[:4])
}

type usageRun struct {
	toolCtx *tool.Context
	query   usageQuery
	logger  *slog.Logger
	replies map[string]json.RawMessage
}

func (t *ReportUsageTool) Execute(ctx context.Context, args map[string]any, toolCtx *tool.Context) (*tool.Result, error) {
	if toolCtx == nil || toolCtx.ControlQuerier == nil {
		return tool.Error("Usage reporting is not available: this agent has no connection to the platform."), nil
	}
	query, err := parseUsageQuery(args, t.now())
	if err != nil {
		return tool.Error(err.Error()), nil
	}
	run := &usageRun{
		toolCtx: toolCtx,
		query:   query,
		logger:  slog.Default().With("logger_name", "usage-report", "traceID", toolTraceID(toolCtx)),
		replies: map[string]json.RawMessage{},
	}
	var report usageReport
	switch {
	case query.subject != nil:
		report, err = run.subjectReport(ctx)
	case query.breakdown != "":
		report, err = run.breakdownReport(ctx)
	default:
		report, err = run.summaryReport(ctx)
	}
	if err != nil {
		return run.failure(ctx, err)
	}
	embed, err := saveActivityMarkdown(ctx, toolCtx, query.fileStem()+".md", report.body, usageReportTitle)
	if err != nil {
		run.logger.Warn("report_usage save failed", "error", err)
		return tool.Error("Failed to save the usage report."), nil
	}
	message := embed
	if report.nextStep != "" {
		message += "\n\n" + report.nextStep
	}
	return tool.OK(message, tool.WithDataObjects(run.dataObject(), run.digestObject(report.withNextStep()))), nil
}

type usageCallError struct {
	route string
	err   error
}

func (e *usageCallError) Error() string { return e.route + ": " + e.err.Error() }
func (e *usageCallError) Unwrap() error { return e.err }

var (
	errUsageReportParse   = errors.New("usage reply could not be read")
	errUsageNameUnmatched = errors.New("no usage subject matches that name")
)

func (r *usageRun) call(ctx context.Context, path, route, replyKey string, body usageBody) (json.RawMessage, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, &usageCallError{route: route, err: err}
	}
	raw, err := r.toolCtx.ControlQuerier.Custom(ctx, "platform", "get", path, encoded)
	if err != nil {
		return nil, &usageCallError{route: route, err: err}
	}
	r.replies[replyKey] = raw
	return raw, nil
}

func decodeUsage[T any](raw json.RawMessage, route string) (T, error) {
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		return v, &usageCallError{route: route, err: fmt.Errorf("%w: %w", errUsageReportParse, err)}
	}
	return v, nil
}

func (r *usageRun) summary(ctx context.Context) (usageReportWire, error) {
	raw, err := r.call(ctx, usageSummaryRoute, usageSummaryRoute, "summary", r.query.windowBody())
	if err != nil {
		return usageReportWire{}, err
	}
	return decodeUsage[usageReportWire](raw, usageSummaryRoute)
}

func (r *usageRun) summaryReport(ctx context.Context) (usageReport, error) {
	sum, err := r.summary(ctx)
	if err != nil {
		return usageReport{}, err
	}
	if sum.Scope == usageScopeSelf {
		return usageReport{body: renderUsageSelf(r.query, sum, "")}, nil
	}
	return renderUsageSummary(r.query, sum), nil
}

func (r *usageRun) breakdownReport(ctx context.Context) (usageReport, error) {
	sum, err := r.summary(ctx)
	if err != nil {
		return usageReport{}, err
	}
	if sum.Scope == usageScopeSelf {
		return usageReport{body: renderUsageSelf(r.query, sum, usageBreakdownRefusal(r.query.breakdown))}, nil
	}
	route := usageRoutePrefix + r.query.breakdown
	body := r.query.windowBody()
	body.PageSize, body.Population = r.query.limit, usagePopulationSpenders
	raw, err := r.call(ctx, route, route, "breakdown", body)
	if err != nil {
		return usageReport{}, err
	}
	list, err := decodeUsage[usageListWire](raw, route)
	if err != nil {
		return usageReport{}, err
	}
	return renderUsageBreakdown(r.query, sum, list), nil
}

func (r *usageRun) subjectReport(ctx context.Context) (usageReport, error) {
	subject := r.query.subject
	path, route := usageRoutePrefix+subject.kind+"/"+subject.ref, usageRoutePrefix+subject.kind+"/{id}"
	body := r.query.windowBody()
	if !subject.isID {
		resolved, candidates, err := r.resolveName(ctx)
		if err != nil {
			return usageReport{}, err
		}
		if candidates != "" {
			return usageReport{body: candidates}, nil
		}
		switch {
		case resolved.ID != nil:
			path = usageRoutePrefix + subject.kind + "/" + *resolved.ID
		default:
			path, route = usageRoutePrefix+subject.kind+"/byName", usageRoutePrefix+subject.kind+"/byName"
			body.Name = subject.ref
			if resolved.BookedName != nil {
				body.Name = *resolved.BookedName
			}
		}
	}
	raw, err := r.call(ctx, path, route, "subject", body)
	if err != nil {
		return usageReport{}, err
	}
	report, err := decodeUsage[usageReportWire](raw, route)
	if err != nil {
		return usageReport{}, err
	}
	if report.Scope == usageScopeSelf {
		return usageReport{body: renderUsageSelf(r.query, report, "")}, nil
	}
	return renderUsageSubject(r.query, report), nil
}

func (r *usageRun) resolveName(ctx context.Context) (usageRowWire, string, error) {
	subject := r.query.subject
	route := usageRoutePrefix + subject.kind
	list, err := r.lookup(ctx, route, "lookup", usageResolveLimit)
	if isUsageError(err, usageErrBreakdownRefused) {
		return usageRowWire{}, "", nil
	}
	if err != nil {
		return usageRowWire{}, "", err
	}
	exact := exactNameMatches(list.Data, subject.ref)
	if len(exact) == 0 && list.Meta.Pagination.Count > len(list.Data) {
		wider, err := r.lookup(ctx, route, "widerLookup", usageExactSearchLimit)
		if err != nil {
			return usageRowWire{}, "", err
		}
		exact = exactNameMatches(wider.Data, subject.ref)
	}
	switch {
	case len(exact) == 1:
		return exact[0], "", nil
	case len(exact) == 0 && len(list.Data) == 1:
		return list.Data[0], "", nil
	case len(exact) > 1:
		return usageRowWire{}, renderUsageCandidates(r.query, exact, len(exact)), nil
	case len(list.Data) == 0:
		return usageRowWire{}, "", &usageCallError{route: route, err: errUsageNameUnmatched}
	}
	return usageRowWire{}, renderUsageCandidates(r.query, list.Data, list.Meta.Pagination.Count), nil
}

func (r *usageRun) lookup(ctx context.Context, route, replyKey string, pageSize int) (usageListWire, error) {
	body := r.query.windowBody()
	body.Name, body.PageSize, body.Population = r.query.subject.ref, pageSize, usagePopulationAll
	raw, err := r.call(ctx, route, route, replyKey, body)
	if err != nil {
		return usageListWire{}, err
	}
	return decodeUsage[usageListWire](raw, route)
}

func exactNameMatches(rows []usageRowWire, name string) []usageRowWire {
	var exact []usageRowWire
	for _, row := range rows {
		if strings.EqualFold(derefString(row.Name), name) || strings.EqualFold(derefString(row.BookedName), name) {
			exact = append(exact, row)
		}
	}
	return exact
}

func (r *usageRun) digestObject(report string) tool.DataObject {
	content, err := json.Marshal(map[string]string{"report": report})
	if err != nil {
		content = []byte("{}")
	}
	return traceJSON(r.query.fileStem()+"_digest.json", usageReportDigestDesc, content)
}

func (r *usageRun) dataObject() tool.DataObject {
	content, err := json.Marshal(r.replies)
	if err != nil {
		content = []byte("{}")
	}
	return tool.DataObject{
		Name:        r.query.fileStem() + "_data.json",
		Content:     withoutEmbedDelimiters(content),
		MIMEType:    "application/json",
		Disposition: tool.DispositionArtifact,
		Description: usageReportDataDesc,
		Tags:        []string{a2a.ArtifactTagWorking},
	}
}

func isUsageError(err error, prefix string) bool {
	var ce *control.ClientError
	return errors.As(err, &ce) && strings.HasPrefix(ce.Message, prefix)
}

func (r *usageRun) failure(ctx context.Context, err error) (*tool.Result, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	route := ""
	var callErr *usageCallError
	if errors.As(err, &callErr) {
		route = callErr.route
	}
	reason, message := r.classify(err)
	level := slog.LevelWarn
	if reason == "not_found" || reason == "breakdown_refused" {
		level = slog.LevelDebug
	}
	r.logger.Log(ctx, level, "usage report read failed", "route", route, "reason", reason)
	return tool.Error(message), nil
}

func (r *usageRun) classify(err error) (reason, message string) {
	var ce *control.ClientError
	if !errors.As(err, &ce) {
		if errors.Is(err, errUsageNameUnmatched) {
			return "not_found", r.notFoundMessage()
		}
		if errors.Is(err, errUsageReportParse) {
			return "unreadable_reply", "The platform's usage figures could not be read. Try again later."
		}
		return "unreachable", "Couldn't reach the platform for usage figures. Try again shortly."
	}
	switch {
	case ce.Code == control.ErrNotFound && strings.HasPrefix(ce.Message, usageErrAppNotFound):
		return "platform_absent", "Cost figures aren't available: the platform service isn't reachable."
	case ce.Code == control.ErrNotFound && strings.HasPrefix(ce.Message, usageErrNotFound):
		return "not_found", r.notFoundMessage()
	case ce.Code == control.ErrAuthDenied:
		return "auth_denied", "Your sign-in couldn't be verified for usage figures."
	case strings.HasPrefix(ce.Message, usageErrUnknownResource):
		return "not_upgraded", "Cost figures aren't available yet: the platform is being upgraded. Try again shortly."
	case strings.HasPrefix(ce.Message, usageErrBusy):
		return "busy", "Usage figures took too long to read. Try a shorter date range."
	case strings.HasPrefix(ce.Message, usageErrBreakdownRefused):
		return "breakdown_refused", usageBreakdownRefusal(r.query.breakdown)
	case strings.HasPrefix(ce.Message, usageErrUnavailable):
		return "unavailable", "Usage reporting isn't available on this platform."
	case strings.HasPrefix(ce.Message, usageErrIdentity):
		return "identity_required", "Cost figures need a signed-in user."
	case strings.HasPrefix(ce.Message, usageErrReadFailed):
		return "read_failed", "Usage figures couldn't be read. Try again later."
	}
	return "rejected", "The platform could not answer this usage request: " + ce.Message
}

func (r *usageRun) notFoundMessage() string {
	if s := r.query.subject; s != nil {
		return fmt.Sprintf("No usage found for %s `%s` in %s.", usageKinds[s.kind].singular, codeSafe(s.ref), r.query.windowPhrase())
	}
	return fmt.Sprintf("No usage found in %s.", r.query.windowPhrase())
}

func usageBreakdownRefusal(kind string) string {
	what := "agent, workflow, user or model"
	if k, ok := usageKinds[kind]; ok {
		what = k.singular
	}
	return "A breakdown by " + what + " needs permission to read all usage."
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
