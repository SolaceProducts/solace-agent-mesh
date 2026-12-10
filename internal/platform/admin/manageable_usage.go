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
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/SolaceProducts/solace-agent-mesh/internal/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/control"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

const usageControlResource = "usage"

const msgUsageControlReadFailed = "usage control read failed"

var (
	errUsageNotFound         = fmt.Errorf("no usage subject has that id or name: %w", control.ErrResourceNotFound)
	errUsageIdentityRequired = errors.New("usage: an authenticated identity is required")
	errUsageBreakdownRefused = errors.New("usage: a breakdown of usage by agent, workflow, user or model requires the " + rbac.ScopeReadUsage + " scope; without it only your own totals can be read")
	errUsageUnavailable      = errors.New("usage: usage reporting is not available on this platform")
	errUsageBusy             = errors.New("usage: usage figures took too long to read; retry shortly, or choose a shorter date range")
	errUsageReadFailed       = errors.New("usage: usage figures could not be read")
)

var usageControlKinds = map[string]store.UsageKind{
	"agents": store.UsageAgents, "workflows": store.UsageWorkflows,
	"users": store.UsageUsers, "models": store.UsageModels,
}

const usageByNameSegment = "byName"

type UsageControlRequest struct {
	Period     *string `json:"period,omitempty"`
	StartDate  *string `json:"startDate,omitempty"`
	EndDate    *string `json:"endDate,omitempty"`
	Name       *string `json:"name,omitempty"`
	Sort       *string `json:"sort,omitempty"`
	PageNumber *int    `json:"pageNumber,omitempty"`
	PageSize   *int    `json:"pageSize,omitempty"`
	Population *string `json:"population,omitempty"`
}

func (r UsageControlRequest) values() url.Values {
	q := url.Values{}
	for key, value := range map[string]*string{
		"period": r.Period, "startDate": r.StartDate, "endDate": r.EndDate,
		"name": r.Name, "sort": r.Sort, "population": r.Population,
	} {
		if value != nil {
			q.Set(key, *value)
		}
	}
	for key, value := range map[string]*int{"pageNumber": r.PageNumber, "pageSize": r.PageSize} {
		if value != nil {
			q.Set(key, strconv.Itoa(*value))
		}
	}
	return q
}

type UsageOwnResponse struct {
	Scope           UsageScope         `json:"scope"`
	DataAsOf        *RESTTimestamp     `json:"dataAsOf"`
	HistoryComplete bool               `json:"historyComplete"`
	Window          UsageWindow        `json:"window"`
	Currency        string             `json:"currency"`
	Totals          UsageSubjectTotals `json:"totals"`
	Budget          *UsageBudget       `json:"budget"`
	Months          []UsageMonth       `json:"months"`
}

func toUsageOwnResponse(self usage.Self) UsageOwnResponse {
	user := toUsageUserResponse(self.User, UsageScopeSelf)
	return UsageOwnResponse{
		Scope: UsageScopeSelf, DataAsOf: user.DataAsOf, HistoryComplete: user.HistoryComplete,
		Window: user.Window, Currency: usageCurrency, Totals: user.Totals, Budget: user.Budget,
		Months: toUsageMonths(self.Months),
	}
}

type usageAccess struct {
	tenant bool
	caller usage.Caller
}

func resolveUsageAccess(identity *auth.Identity, authzEnabled bool) (usageAccess, error) {
	if identity == nil || len(identity.Scopes) == 0 {
		if !authzEnabled {
			return usageAccess{tenant: true}, nil
		}
	} else if rbac.HasStrictScope(identity.Scopes, rbac.ScopeReadUsage) {
		return usageAccess{tenant: true}, nil
	}
	if identity == nil || identity.UserID == "" {
		return usageAccess{}, errUsageIdentityRequired
	}
	return usageAccess{caller: usage.Caller{PlatformUserID: identity.PlatformUserID, Subject: identity.UserID}}, nil
}

func (m *ManageablePlatform) controlAuthzEnabled() bool {
	if m.PlatformCore == nil || m.Services() == nil {
		return true
	}
	_, noop := m.Services().ControlAuthorizer().(auth.NoopControlAuthorizer)
	return !noop
}

type usageControl struct {
	svc      *usage.Service
	logger   *slog.Logger
	access   usageAccess
	identity *auth.Identity
}

func (m *ManageablePlatform) handleUsageManagement(ctx context.Context, method string, subPath []string, body json.RawMessage, identity *auth.Identity) (any, error) {
	if method != "get" {
		return nil, fmt.Errorf(errMethodNotAllowedFmt, method)
	}
	if m.deps.UsageSvc == nil {
		return nil, errUsageUnavailable
	}
	access, err := resolveUsageAccess(identity, m.controlAuthzEnabled())
	if err != nil {
		return nil, err
	}
	req, err := decodeUsageControlRequest(body)
	if err != nil {
		return nil, err
	}
	c := usageControl{svc: m.deps.UsageSvc, logger: m.deps.UsageSvc.Logger, access: access, identity: identity}
	if c.logger == nil {
		c.logger = m.logger
	}
	switch {
	case len(subPath) == 1 && subPath[0] == "summary":
		return c.summary(ctx, req.values())
	case len(subPath) == 1 && usageControlKinds[subPath[0]] != "":
		return c.list(ctx, usageControlKinds[subPath[0]], req.values())
	case len(subPath) == 2 && usageControlKinds[subPath[0]] != "":
		return c.detail(ctx, usageControlKinds[subPath[0]], subPath[1], req.values())
	}
	return nil, fmt.Errorf(errUnknownResourceFmt, usageControlResource+"/"+strings.Join(subPath, "/"))
}

func decodeUsageControlRequest(body json.RawMessage) (UsageControlRequest, error) {
	var req UsageControlRequest
	if len(bytes.TrimSpace(body)) == 0 {
		return req, nil
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return req, &ValidationError{Message: "usage: the request body is not a valid usage request: " + err.Error()}
	}
	return req, nil
}

func (c usageControl) summary(ctx context.Context, q url.Values) (any, error) {
	if err := refuseUnaccepted(q, usageWindowParams); err != nil {
		return nil, err
	}
	window, problems := parseUsageWindowValues(q)
	if len(problems) > 0 {
		return nil, problems
	}
	if !c.access.tenant {
		return c.own(ctx, window)
	}
	sum, err := c.svc.Summary(ctx, window)
	if err != nil {
		return nil, c.readError(ctx, err)
	}
	c.audit(ctx, usageControlResource+"/summary", "")
	return toUsageSummaryResponse(sum), nil
}

func (c usageControl) list(ctx context.Context, kind store.UsageKind, q url.Values) (any, error) {
	if err := refuseUnaccepted(q, usageListParams); err != nil {
		return nil, err
	}
	req, problems := parseUsageListValues(q)
	if len(problems) > 0 {
		return nil, withoutFields(c.svc.CheckList(kind, req), problems)
	}
	if !c.access.tenant {
		c.logBreakdownRefused(ctx, kind)
		return nil, errUsageBreakdownRefused
	}
	list, err := c.svc.List(ctx, kind, req)
	if err != nil {
		return nil, c.readError(ctx, err)
	}
	c.audit(ctx, usageKindRoute(kind), "", "rowCount", len(list.Rows))
	return toUsageListResponse(kind, req, list), nil
}

func (c usageControl) detail(ctx context.Context, kind store.UsageKind, ref string, q url.Values) (any, error) {
	subject, window, err := parseUsageControlSubject(kind, ref, q)
	if err != nil {
		return nil, err
	}
	if !c.access.tenant {
		if subject.ID == "" || !strings.EqualFold(subject.ID, c.access.caller.PlatformUserID) || kind != store.UsageUsers {
			return nil, errUsageNotFound
		}
		return c.own(ctx, window)
	}
	got, err := c.tenantDetail(ctx, subject, window)
	if err != nil {
		return nil, c.readError(ctx, err)
	}
	route := usageKindRoute(kind) + "/{id}"
	if subject.ID == "" {
		route = usageKindRoute(kind) + "/" + usageByNameSegment
	}
	c.audit(ctx, route, strings.ToLower(subject.ID))
	return got, nil
}

func usageKindRoute(kind store.UsageKind) string {
	return usageControlResource + "/" + string(kind)
}

func (c usageControl) tenantDetail(ctx context.Context, subject store.UsageSubject, window usage.WindowRequest) (any, error) {
	switch subject.Kind {
	case store.UsageWorkflows:
		got, err := c.svc.Workflow(ctx, subject, window)
		if err != nil {
			return nil, err
		}
		return toUsageWorkflowResponse(got), nil
	case store.UsageUsers:
		got, err := c.svc.User(ctx, subject, window, usage.ScopeTenant)
		if err != nil {
			return nil, err
		}
		return toUsageUserResponse(got, UsageScopeTenant), nil
	}
	got, err := c.svc.Subject(ctx, subject, window)
	if err != nil {
		return nil, err
	}
	return toUsageSubjectKindResponse(subject.Kind, got), nil
}

func parseUsageControlSubject(kind store.UsageKind, ref string, q url.Values) (store.UsageSubject, usage.WindowRequest, error) {
	subject := store.UsageSubject{Kind: kind}
	allowed := usageWindowParams
	byName := ref == usageByNameSegment && kind != store.UsageUsers
	if byName {
		allowed = usageByNameParams
	} else {
		if err := validatePathUUID(ref); ref == "" || err != nil {
			return subject, usage.WindowRequest{}, &ValidationError{Message: "invalid id: must be a UUID"}
		}
		subject.ID = ref
	}
	if err := refuseUnaccepted(q, allowed); err != nil {
		return subject, usage.WindowRequest{}, err
	}
	var problems usage.ValidationErrors
	if byName {
		switch name := q.Get("name"); {
		case name == "":
			problems = append(problems, &usage.ValidationError{Field: "name", Message: "name is required"})
		case len(name) > spend.MaxFieldBytes:
			problems = append(problems, &usage.ValidationError{Field: "name", Message: fmt.Sprintf("name is longer than %d bytes", spend.MaxFieldBytes)})
		default:
			subject.Name = name
		}
	}
	window, windowProblems := parseUsageWindowValues(q)
	if problems = append(problems, windowProblems...); len(problems) > 0 {
		return subject, usage.WindowRequest{}, problems
	}
	return subject, window, nil
}

func refuseUnaccepted(q url.Values, allowed map[string]bool) error {
	unaccepted := unacceptedUsageParams(q, allowed)
	if len(unaccepted) == 0 {
		return nil
	}
	problems := make(usage.ValidationErrors, 0, len(unaccepted))
	for _, field := range unaccepted {
		problems = append(problems, &usage.ValidationError{Field: field, Message: "this endpoint does not take this field"})
	}
	return problems
}

func (c usageControl) own(ctx context.Context, window usage.WindowRequest) (any, error) {
	self, err := c.svc.Self(ctx, c.access.caller, window)
	if err != nil {
		return nil, c.readError(ctx, err)
	}
	return toUsageOwnResponse(self), nil
}

func (c usageControl) readError(ctx context.Context, err error) error {
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case len(usage.Problems(err)) > 0:
		return usage.Problems(err)
	case errors.Is(err, usage.ErrNotFound):
		return errUsageNotFound
	}
	cause := UsageReadCause(err)
	if errors.Is(cause, errRetryable) {
		c.logger.WarnContext(ctx, msgUsageControlReadFailed, "reason", "busy", "error", cause)
		return errUsageBusy
	}
	c.logger.ErrorContext(ctx, msgUsageControlReadFailed, "error", cause)
	return errUsageReadFailed
}

func (c usageControl) audit(ctx context.Context, route, subjectID string, attrs ...any) {
	actor, actorUserID, logger := c.who()
	logUsageRead(ctx, logger, actor, actorUserID, "control "+route, subjectID, attrs...)
}

func (c usageControl) logBreakdownRefused(ctx context.Context, kind store.UsageKind) {
	actor, actorUserID, logger := c.who()
	logger.WarnContext(ctx, spendReadRefusal.logMessage, "reason", "missing scope", "route", "control "+usageKindRoute(kind),
		"actor", actor, "actorUserID", actorUserID)
}

func (c usageControl) who() (actor, actorUserID string, logger *slog.Logger) {
	if c.identity == nil {
		return "", "", c.logger
	}
	logger = c.logger
	if c.identity.CredentialID != "" {
		logger = logger.With("credentialID", c.identity.CredentialID)
	}
	return c.identity.UserID, c.identity.PlatformUserID, logger
}
