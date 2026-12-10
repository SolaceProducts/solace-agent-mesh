// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package platform

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	platpkg "github.com/SolaceProducts/solace-agent-mesh/internal/platform"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/platform/usage"
	"github.com/SolaceProducts/solace-agent-mesh/internal/pricing"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const (
	taskCostsSuffix = "/usage/taskCosts"

	maxTraceIDLength = 64

	msgTaskCostsUnavailable = "Unable to read task costs"
)

type TaskCostsRequest struct {
	TraceIDs []string `json:"traceIds"`
}

type TaskCostEntry struct {
	TaskID        string `json:"taskId"`
	TraceID       string `json:"traceId"`
	Cost          string `json:"cost"`
	Calls         int64  `json:"calls"`
	UnpricedCalls int64  `json:"unpricedCalls"`
}

type taskCostHandler struct {
	svc    *usage.Service
	logger *slog.Logger
}

func registerTaskCostRoute(mux *http.ServeMux, svc *usage.Service, logger *slog.Logger) {
	h := &taskCostHandler{svc: svc, logger: logger}
	platpkg.HandleWebUIRoute(mux, http.MethodPost, taskCostsSuffix, h.handle)
}

func (h *taskCostHandler) handle(w http.ResponseWriter, r *http.Request) {
	identity, ok := auth.SubjectFromContext(r.Context())
	if !ok || identity == nil {
		auth.WriteErrorReq(w, r, http.StatusUnauthorized, auth.ErrorAuthenticationRequired, msgAuthenticationRequired)
		return
	}
	var req TaskCostsRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	if problems := taskCostProblems(req.TraceIDs); len(problems) > 0 {
		writeErrorWithDetails(w, http.StatusBadRequest, "validation error", map[string][]string{"traceIds": problems})
		return
	}
	reach := usage.TaskCostReach{
		EveryUser: rbac.HasStrictScope(identity.Scopes(), rbac.ScopeReadUsage),
		Caller:    usage.Caller{PlatformUserID: identity.PlatformUserID(), Subject: identity.UserID()},
	}
	costs, err := h.svc.TaskCosts(r.Context(), reach, req.TraceIDs)
	if err != nil {
		writeErrorWithCause(w, http.StatusInternalServerError, msgTaskCostsUnavailable, nil, UsageReadCause(err))
		return
	}
	if reach.EveryUser {
		AuditUsageRead(r.Context(), h.logger, r.Method+" "+r.URL.Path, "",
			"traces", len(req.TraceIDs), "tasks", len(costs))
	}
	writeJSON(w, http.StatusOK, unpagedResponse(toTaskCostEntries(costs)))
}

func taskCostProblems(traceIDs []string) []string {
	if len(traceIDs) > usage.MaxTaskCostTraces {
		return []string{fmt.Sprintf("must list at most %d traces", usage.MaxTaskCostTraces)}
	}
	for _, id := range traceIDs {
		if id == "" || len(id) > maxTraceIDLength {
			return []string{fmt.Sprintf("each trace id must be 1 to %d characters", maxTraceIDLength)}
		}
	}
	return nil
}

func toTaskCostEntries(costs []store.TaskCost) []TaskCostEntry {
	out := make([]TaskCostEntry, len(costs))
	for i, c := range costs {
		out[i] = TaskCostEntry{TaskID: c.TaskID, TraceID: c.TraceID, Cost: pricing.FormatCost(c.Cost), Calls: c.Calls, UnpricedCalls: c.Unpriced}
	}
	return out
}
