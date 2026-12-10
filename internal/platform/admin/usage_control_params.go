// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/spend"
)

var (
	usageWindowParams = map[string]bool{"period": true, "startDate": true, "endDate": true}
	usageByNameParams = map[string]bool{"name": true, "period": true, "startDate": true, "endDate": true}
	usageListParams   = map[string]bool{
		"period": true, "startDate": true, "endDate": true,
		"pageNumber": true, "pageSize": true, "sort": true, "name": true, "population": true,
	}
)

const defaultUsagePageSize = 25

var UsagePopulations = map[string]bool{"all": true, "spenders": false}

func unacceptedUsageParams(q url.Values, allowed map[string]bool) []string {
	var fields []string
	for key := range q {
		if !allowed[key] {
			fields = append(fields, key)
		}
	}
	slices.Sort(fields)
	return fields
}

func parseUsageWindowValues(q url.Values) (usage.WindowRequest, usage.ValidationErrors) {
	req := usage.WindowRequest{Period: usage.Period(q.Get("period"))}
	var problems usage.ValidationErrors
	if q.Has("period") && req.Period == "" {
		problems = append(problems, &usage.ValidationError{Field: "period", Message: "period must not be empty"})
	}
	for _, d := range []struct {
		field string
		into  **time.Time
	}{{"startDate", &req.StartDate}, {"endDate", &req.EndDate}} {
		if !q.Has(d.field) {
			continue
		}
		t, err := parseUsageDate(q.Get(d.field))
		if err != nil {
			problems = append(problems, &usage.ValidationError{Field: d.field, Message: d.field + " must be an ISO 8601 date or date-time"})
			continue
		}
		*d.into = &t
	}
	return req, problems
}

func parseUsageListValues(q url.Values) (usage.ListRequest, usage.ValidationErrors) {
	window, problems := parseUsageWindowValues(q)
	req := usage.ListRequest{Window: window, Name: q.Get("name"), AllSubjects: true, PageNumber: 1, PageSize: defaultUsagePageSize}
	if len(req.Name) > spend.MaxFieldBytes {
		problems = append(problems, &usage.ValidationError{Field: "name", Message: fmt.Sprintf("name is longer than %d bytes", spend.MaxFieldBytes)})
	}
	for _, p := range []struct {
		field string
		limit int
		into  *int
	}{{"pageNumber", apicontract.MaxPageNumber, &req.PageNumber}, {"pageSize", usage.MaxPageSize, &req.PageSize}} {
		if n, problem := usagePageParam(q.Get(p.field), p.field, *p.into, p.limit); problem != nil {
			problems = append(problems, problem)
		} else {
			*p.into = n
		}
	}
	if q.Has("population") {
		all, ok := UsagePopulations[q.Get("population")]
		if ok {
			req.AllSubjects = all
		} else {
			problems = append(problems, &usage.ValidationError{Field: "population", Message: "population must be all or spenders"})
		}
	}
	req.Sort, req.Descending = "cost", true
	field, direction, problem := parseUsageSort(q.Get("sort"))
	switch {
	case problem != nil:
		problems = append(problems, problem)
	case field != "":
		req.Sort, req.Descending = usage.ListSort(field), direction == "desc"
	}
	return req, problems
}

func parseUsageSort(raw string) (field, direction string, problem *usage.ValidationError) {
	if raw == "" {
		return "", "", nil
	}
	field, direction, _ = strings.Cut(raw, ":")
	direction = strings.ToLower(direction)
	switch {
	case field == "":
		return "", "", &usage.ValidationError{Field: "sort", Message: "sort field must not be empty"}
	case direction == "":
		return field, "asc", nil
	case direction != "asc" && direction != "desc":
		return "", "", &usage.ValidationError{Field: "sort", Message: "sort direction must be asc or desc"}
	}
	return field, direction, nil
}

func withoutFields(more, problems usage.ValidationErrors) usage.ValidationErrors {
	named := map[string]bool{}
	for _, p := range problems {
		named[p.Field] = true
	}
	for _, p := range more {
		if !named[p.Field] {
			problems = append(problems, p)
		}
	}
	return problems
}

func usagePageParam(raw, field string, fallback, limit int) (int, *usage.ValidationError) {
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > limit {
		return 0, &usage.ValidationError{Field: field, Message: fmt.Sprintf("%s must be between 1 and %d", field, limit)}
	}
	return n, nil
}

func toUsageListResponse(kind store.UsageKind, req usage.ListRequest, list usage.List) any {
	meta := NewPaginationMeta(req.PageNumber, req.PageSize, list.Count)
	switch kind {
	case store.UsageUsers:
		return PaginatedResponse[UsageUserRowResponse]{Data: toUsageUserRows(list.Rows), Meta: meta}
	case store.UsageModels:
		return PaginatedResponse[UsageModelRowResponse]{Data: toUsageModelRows(list.Rows), Meta: meta}
	}
	return PaginatedResponse[UsageRowResponse]{Data: toUsageRows(list.Rows), Meta: meta}
}

func toUsageSubjectKindResponse(kind store.UsageKind, got usage.Subject) any {
	if kind == store.UsageModels {
		return toUsageModelResponse(got)
	}
	return toUsageSubjectResponse(got)
}
