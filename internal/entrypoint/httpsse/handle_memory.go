// Copyright Solace Corporation
//
// Use of this software is governed by the Business Source License (BUSL-1.1)
// included in the LICENSE file.

package httpsse

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/SolaceProducts/solace-agent-mesh/internal/a2a"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agent/extensions/memorycontrol"
	"github.com/SolaceProducts/solace-agent-mesh/internal/agentmemory"
	"github.com/SolaceProducts/solace-agent-mesh/internal/apicontract"
	"github.com/SolaceProducts/solace-agent-mesh/internal/artifact"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/a2arpc"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/auth"
	"github.com/SolaceProducts/solace-agent-mesh/internal/entrypoint/store"
	"github.com/SolaceProducts/solace-agent-mesh/internal/features"
	"github.com/SolaceProducts/solace-agent-mesh/internal/idgen"
	"github.com/SolaceProducts/solace-agent-mesh/internal/rbac"
)

const memoryProjectIDKey = "memory_project_id"

const (
	pathMemories                = "/api/v1/memories"
	pathMemory                  = "/api/v1/memories/{id}"
	pathMemorySettings          = "/api/v1/memories/settings"
	pathMemoryAudit             = "/api/v1/memories/audit"
	pathProjectMemories         = "/api/v1/projects/{id}/memories"
	pathProjectMemory           = "/api/v1/projects/{id}/memories/{memoryId}"
	pathMemoryReviews           = "/api/v1/memory-reviews"
	pathMemoryReview            = "/api/v1/memory-reviews/{id}"
	memoryRPCTimeout            = 15 * time.Second
	msgMemoryUnavailable        = "agent memory is not available: no memory-enabled agent is running"
	msgKnowledgeOwnerNotRunning = "the agent that owns this knowledge is not running, so it cannot be approved yet; try again when it is"
	msgMemoryNotFound           = "memory entry not found"
	msgMemoryReviewState        = "state must be approved or rejected"
	memoryReviewApproved        = "approved"
	memoryReviewRejected        = "rejected"
	memoryAuditPageLength       = 100

	msgProjectMemoryOwnerOnly = "only the project's owner can delete its memory"
	msgProjectMemoryNotPurged = "the project's saved memory could not be deleted, so the project was kept; try again"
	msgProjectMemoryNoAgent   = "the project's saved memory cannot be deleted while no agent that keeps memory is running, so the project was kept"
)

func agentMemoryEnabled(core *entrypoint.GatewayCore) bool {
	reg := core.Services().FeatureRegistry()
	return reg != nil && reg.IsEnabled(features.KeyAgentMemory)
}

func (a *HTTPSSEAdapter) registerMemoryRoutes(mux *http.ServeMux, memoryH *memoryHandler) {
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathMemories, IsPublic: publicReasonOwnerScoped}, memoryH.handleList)
	a.wireRoute(mux, RouteRegistration{Method: "POST", Path: pathMemories, IsPublic: publicReasonOwnerScoped}, memoryH.handleCreate)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: pathMemories, IsPublic: publicReasonOwnerScoped}, memoryH.handleErase)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathMemorySettings, IsPublic: publicReasonOwnerScoped}, memoryH.handleGetSettings)
	a.wireRoute(mux, RouteRegistration{Method: "PUT", Path: pathMemorySettings, IsPublic: publicReasonOwnerScoped}, memoryH.handleUpdateSettings)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathMemoryAudit, IsPublic: publicReasonOwnerScoped}, memoryH.handleAudit)
	a.wireRoute(mux, RouteRegistration{Method: "PATCH", Path: pathMemory, IsPublic: publicReasonOwnerScoped}, memoryH.handleUpdate)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: pathMemory, IsPublic: publicReasonOwnerScoped}, memoryH.handleDelete)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathProjectMemories, IsPublic: publicReasonShareScoped}, memoryH.handleListProject)
	a.wireRoute(mux, RouteRegistration{Method: "DELETE", Path: pathProjectMemory, IsPublic: publicReasonOwnerScoped}, memoryH.handleDeleteProject)
	a.wireRoute(mux, RouteRegistration{Method: "GET", Path: pathMemoryReviews, Scope: rbac.ScopeMemoryRead}, memoryH.handleListReviews)
	a.wireRoute(mux, RouteRegistration{Method: "PATCH", Path: pathMemoryReview, Scope: rbac.ScopeMemoryUpdate}, memoryH.handleUpdateReview)
	a.mountChatV2(mux, memoryH.chatV2Routes())
}

const failoverCardAttempts = 3

var singleCardMethods = []string{memorycontrol.MethodEdit, memorycontrol.MethodKnowledgeReview}

var deleteMethods = []string{memorycontrol.MethodDelete, memorycontrol.MethodProjectDelete}

func (h *memoryHandler) purgeProject(ctx context.Context, userID, projectID string) (purged bool, refused *memoryFailure) {
	fail := h.invokeWithFailover(ctx, userID, memorycontrol.MethodProjectPurge, memorycontrol.ProjectParams{ProjectID: projectID}, nil, "projectID", projectID)
	switch {
	case fail == nil:
		return true, nil
	case fail.status == http.StatusNotFound:
		return false, nil
	default:
		return false, fail
	}
}

func memoryWriteErrors(kind string, kindRequired bool, content string) map[string][]string {
	errs := map[string][]string{}
	switch {
	case kind == "" && kindRequired:
		errs["kind"] = []string{"required"}
	case kind != "" && !agentmemory.Kind(kind).Valid():
		errs["kind"] = []string{"must be one of: correction, preference, profile, fact, procedure"}
	}
	if strings.TrimSpace(content) == "" {
		errs["content"] = []string{"required"}
	}
	return errs
}

func stampMemoryProject(msg *a2a.Message, projectID string) {
	if msg.Metadata == nil {
		msg.Metadata = make(map[string]any)
	}
	msg.Metadata[memoryProjectIDKey] = projectID
}

type memoryHandler struct {
	core        *entrypoint.GatewayCore
	projectRepo *store.ProjectRepo
	logger      *slog.Logger
	rpcTimeout  time.Duration
}

type MemoryEntryResponse struct {
	ID          string `json:"id"`
	Scope       string `json:"scope"`
	AgentName   string `json:"agentName,omitempty"`
	Kind        string `json:"kind"`
	Content     string `json:"content"`
	Origin      string `json:"origin"`
	CreatorType string `json:"creatorType"`
	ReviewState string `json:"reviewState"`
	Version     int    `json:"version"`
	UseCount    int    `json:"useCount"`
	InDigest    bool   `json:"inDigest"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	LastUsedAt  string `json:"lastUsedAt,omitempty"`
}

type MemorySettingsResponse struct {
	Enabled       bool   `json:"enabled"`
	ErasedAt      string `json:"erasedAt,omitempty"`
	UsedEntries   int    `json:"usedEntries"`
	UsedChars     int    `json:"usedChars"`
	MaxEntries    int    `json:"maxEntries"`
	MaxTotalChars int    `json:"maxTotalChars"`
	MaxEntryChars int    `json:"maxEntryChars"`
}

type MemoryAuditEventResponse struct {
	ID           string `json:"id"`
	At           string `json:"at"`
	ActorType    string `json:"actorType"`
	ActorID      string `json:"actorId"`
	Action       string `json:"action"`
	EntryID      string `json:"entryId,omitempty"`
	Scope        string `json:"scope,omitempty"`
	SourceTaskID string `json:"sourceTaskId,omitempty"`
}

type CreateMemoryRequest struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
}

type UpdateMemoryRequest struct {
	Version int    `json:"version"`
	Kind    string `json:"kind,omitempty"`
	Content string `json:"content"`
}

type UpdateMemorySettingsRequest struct {
	Enabled *bool `json:"enabled"`
}

type EraseMemoriesResponse struct {
	Deleted int `json:"deleted"`
}

type UpdateMemoryReviewRequest struct {
	AgentName string `json:"agentName"`
	Version   int    `json:"version"`
	State     string `json:"state"`
}

func memoryEntryResponse(e memorycontrol.Entry) MemoryEntryResponse {
	out := MemoryEntryResponse{
		ID: e.ID, Scope: e.Scope, Kind: e.Kind, Content: e.Content, Origin: e.Origin,
		CreatorType: e.CreatorType, ReviewState: e.ReviewState, Version: e.Version, UseCount: e.UseCount,
		InDigest: e.InDigest, CreatedAt: isoMillis(e.CreatedAt), UpdatedAt: isoMillis(e.UpdatedAt),
	}
	if e.Scope == "agent" {
		out.AgentName = e.ScopeID
	}
	if e.LastUsedAt != nil {
		out.LastUsedAt = isoMillis(*e.LastUsedAt)
	}
	return out
}

func memoryEntryResponses(entries []memorycontrol.Entry) []MemoryEntryResponse {
	out := make([]MemoryEntryResponse, 0, len(entries))
	for _, e := range entries {
		out = append(out, memoryEntryResponse(e))
	}
	return out
}

func isoMillis(t time.Time) string { return epochMsToISO8601(t.UnixMilli()) }

func (h *memoryHandler) memoryAgents(ctx context.Context) []string {
	reg := h.core.AgentRegistry()
	names := reg.Names()
	slices.Sort(names)
	names = slices.DeleteFunc(names, func(name string) bool { return !reg.SupportsExtension(name, memorycontrol.URI) })
	caller, _ := auth.SubjectFromContext(ctx)
	h.core.PrepareAgentAccessChecks(ctx, caller, names)
	return slices.DeleteFunc(names, func(name string) bool { return !h.core.MayUseAgentBeyondInvokeScope(ctx, caller, name) })
}

type memoryFailure struct {
	status   int
	message  string
	agent    string
	tried    []string
	cause    error
	errorID  string
	reported bool
	logged   bool
	retry    bool
}

func requireMemoryReviewRead(ctx context.Context) *memoryFailure {
	id, ok := auth.SubjectFromContext(ctx)
	if ok && !id.HasScope(rbac.ScopeMemoryRead) {
		return &memoryFailure{status: http.StatusForbidden, message: "insufficient scope: " + rbac.ScopeMemoryRead + " required"}
	}
	return nil
}

func (f *memoryFailure) asError() error {
	e := &apicontract.CallerError{Status: f.status, Message: f.message}
	if f.reported {
		e.ErrorID = f.errorID
	}
	return e
}

func writeMemoryFailure(w http.ResponseWriter, fail *memoryFailure) {
	if fail.reported {
		writeJSON(w, fail.status, ErrorResponse{Message: fail.message, ErrorID: fail.errorID})
		return
	}
	writeError(w, fail.status, fail.message)
}

func (h *memoryHandler) invoke(ctx context.Context, userID, method string, params, out any) *memoryFailure {
	fail := h.invokeQuietly(ctx, userID, method, params, out)
	if fail == nil || fail.status < http.StatusInternalServerError {
		return fail
	}
	fail.reported = true
	fail.errorID = cmp.Or(fail.errorID, idgen.New())
	switch {
	case fail.logged:
	case ctx.Err() != nil:
		h.logger.Debug("agent memory call abandoned by the client", "errorId", fail.errorID, "method", method, "agentsTried", fail.tried)
	case fail.cause == nil:
		h.logger.Warn("agent memory call refused", "errorId", fail.errorID, "method", method, "httpStatus", fail.status)
	default:
		h.logger.Warn("agent memory call failed", "errorId", fail.errorID, "method", method, "agentsTried", fail.tried,
			"httpStatus", fail.status, "error", fail.cause)
	}
	return fail
}

func (h *memoryHandler) invokeQuietly(ctx context.Context, userID, method string, params, out any) *memoryFailure {
	if !slices.Contains(singleCardMethods, method) {
		return h.invokeWithFailover(ctx, userID, method, params, out)
	}
	agents := h.memoryAgents(ctx)
	if len(agents) == 0 {
		return &memoryFailure{status: http.StatusServiceUnavailable, message: msgMemoryUnavailable}
	}
	target := agents[0]
	if review, isReview := params.(memorycontrol.ReviewParams); isReview {
		switch {
		case slices.Contains(agents, review.AgentName):
			target = review.AgentName
		case review.Approve != nil && *review.Approve:
			return &memoryFailure{status: http.StatusServiceUnavailable, message: msgKnowledgeOwnerNotRunning}
		}
	}
	fail := h.invokeAgent(ctx, target, userID, method, params, out)
	if fail != nil {
		fail.tried = []string{target}
	}
	return fail
}

func (h *memoryHandler) invokeWithFailover(ctx context.Context, userID, method string, params, out any, attrs ...any) *memoryFailure {
	agents := h.memoryAgents(ctx)
	if len(agents) == 0 {
		return &memoryFailure{status: http.StatusServiceUnavailable, message: msgMemoryUnavailable}
	}
	var (
		fail  *memoryFailure
		tried []string
	)
	tries := min(len(agents), failoverCardAttempts)
	for i, agent := range agents[:tries] {
		tried = append(tried, agent)
		fail = h.invokeAgent(ctx, agent, userID, method, params, out)
		if fail == nil {
			if i > 0 {
				h.logger.Warn("agent memory call answered by a later card", append([]any{"method", method, "agentName", agent, "agentsTried", tried}, attrs...)...)
			}
			return nil
		}
		if i > 0 && fail.status == http.StatusNotFound && slices.Contains(deleteMethods, method) {
			h.logger.Warn("agent memory delete counted as done after a not-found from a later card", append([]any{"method", method, "agentName", agent, "agentsTried", tried}, attrs...)...)
			return nil
		}
		if !fail.retry || ctx.Err() != nil || i+1 == tries {
			break
		}
		h.logger.Warn("agent memory call attempt failed", append([]any{"method", method, "agentName", agent, "attempt", i + 1,
			"httpStatus", fail.status, "error", fail.cause}, attrs...)...)
	}
	fail.tried = tried
	return fail
}

func (h *memoryHandler) invokeAgent(ctx context.Context, agent, userID, method string, params, out any) *memoryFailure {
	rpc := h.core.RPCClient()
	if rpc == nil {
		return &memoryFailure{status: http.StatusServiceUnavailable, message: msgMemoryUnavailable}
	}
	ctx, cancel := context.WithTimeout(ctx, cmp.Or(h.rpcTimeout, memoryRPCTimeout))
	defer cancel()
	raw, err := rpc.Call(ctx, agent, userID, method, memorycontrol.URI, params, a2arpc.ExpireWithCaller())
	if err != nil {
		status, msg := mapMemoryError(err)
		return &memoryFailure{status: status, message: msg, agent: agent, cause: err, retry: cardMayBeStale(err)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		errorID := idgen.New()
		h.logger.Error("decode agent memory result", "errorId", errorID, "method", method, "error", err)
		return &memoryFailure{status: http.StatusBadGateway, message: "agent returned an unparseable response", agent: agent, logged: true, errorID: errorID}
	}
	return nil
}

func (h *memoryHandler) call(w http.ResponseWriter, r *http.Request, userID, method string, params, out any) bool {
	if fail := h.invoke(r.Context(), userID, method, params, out); fail != nil {
		writeMemoryFailure(w, fail)
		return false
	}
	return true
}

func cardMayBeStale(err error) bool {
	rpcErr, answered := errors.AsType[*a2arpc.RPCError](err)
	return !answered || rpcErr.Code == extensions.CodeInternal
}

func mapMemoryError(err error) (int, string) {
	if errors.Is(err, context.DeadlineExceeded) {
		return http.StatusGatewayTimeout, "agent did not respond in time"
	}
	if rpcErr, ok := errors.AsType[*a2arpc.RPCError](err); ok {
		switch rpcErr.Code {
		case extensions.CodeNotFound, extensions.CodeForbidden:
			return http.StatusNotFound, msgMemoryNotFound
		case extensions.CodeConflict:
			return http.StatusConflict, rpcErr.Message
		case codeInvalidParams:
			return http.StatusUnprocessableEntity, rpcErr.Message
		}
		return http.StatusBadGateway, rpcErr.Message
	}
	return http.StatusBadGateway, "agent memory call failed"
}

func (h *memoryHandler) handleList(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var res memorycontrol.ListResult
	if !h.call(w, r, userID, memorycontrol.MethodList, struct{}{}, &res) {
		return
	}
	writeJSON(w, http.StatusOK, unpagedResponse(memoryEntryResponses(res.Entries)))
}

func (h *memoryHandler) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var res memorycontrol.ListResult
	if !h.call(w, r, userID, memorycontrol.MethodList, struct{}{}, &res) {
		return
	}
	out := MemorySettingsResponse{
		Enabled: res.Enabled, UsedEntries: res.UsedEntries, UsedChars: res.UsedChars,
		MaxEntries: res.MaxEntries, MaxTotalChars: res.MaxTotalChars, MaxEntryChars: res.MaxEntryChars,
	}
	if res.ErasedAt != nil {
		out.ErasedAt = isoMillis(*res.ErasedAt)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *memoryHandler) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var req UpdateMemorySettingsRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	if req.Enabled == nil {
		writeValidationError(w, h.logger, "invalid memory settings request", map[string][]string{"enabled": {"required"}})
		return
	}
	if !h.call(w, r, userID, memorycontrol.MethodSetEnabled, memorycontrol.SetEnabledParams{Enabled: req.Enabled}, nil) {
		return
	}
	h.handleGetSettings(w, r)
}

func (h *memoryHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var req CreateMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	if errs := memoryWriteErrors(req.Kind, true, req.Content); len(errs) > 0 {
		writeValidationError(w, h.logger, "invalid memory request", errs)
		return
	}
	var e memorycontrol.Entry
	if !h.call(w, r, userID, memorycontrol.MethodAdd, memorycontrol.AddParams{Kind: req.Kind, Content: req.Content}, &e) {
		return
	}
	writeJSON(w, http.StatusCreated, memoryEntryResponse(e))
}

func (h *memoryHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	id := r.PathValue("id")
	if err := validatePathUUID(id); err != nil {
		writeError(w, http.StatusNotFound, msgMemoryNotFound)
		return
	}
	var req UpdateMemoryRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	errs := memoryWriteErrors(req.Kind, false, req.Content)
	if req.Version < 1 {
		errs["version"] = append(errs["version"], "must be at least 1")
	}
	if len(errs) > 0 {
		writeValidationError(w, h.logger, "invalid memory request", errs)
		return
	}
	var e memorycontrol.Entry
	params := memorycontrol.EditParams{ID: id, Version: req.Version, Kind: req.Kind, Content: req.Content}
	if !h.call(w, r, userID, memorycontrol.MethodEdit, params, &e) {
		return
	}
	writeJSON(w, http.StatusOK, memoryEntryResponse(e))
}

func (h *memoryHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	id := r.PathValue("id")
	if err := validatePathUUID(id); err != nil {
		writeError(w, http.StatusNotFound, msgMemoryNotFound)
		return
	}
	if !h.call(w, r, userID, memorycontrol.MethodDelete, memorycontrol.IDParams{ID: id}, nil) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *memoryHandler) handleErase(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var res memorycontrol.EraseResult
	if !h.call(w, r, userID, memorycontrol.MethodErase, struct{}{}, &res) {
		return
	}
	writeJSON(w, http.StatusOK, EraseMemoriesResponse(res))
}

func (h *memoryHandler) handleAudit(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var res memorycontrol.AuditResult
	if !h.call(w, r, userID, memorycontrol.MethodAudit, memorycontrol.AuditParams{Limit: memoryAuditPageLength}, &res) {
		return
	}
	out := make([]MemoryAuditEventResponse, 0, len(res.Events))
	for _, ev := range res.Events {
		out = append(out, MemoryAuditEventResponse{
			ID: ev.ID, At: isoMillis(ev.At), ActorType: ev.ActorType, ActorID: ev.ActorID, Action: ev.Action,
			EntryID: ev.EntryID, Scope: ev.Scope, SourceTaskID: ev.SourceTaskID,
		})
	}
	writeJSON(w, http.StatusOK, unpagedResponse(out))
}

func (h *memoryHandler) projectAccessFor(ctx context.Context, userID, projectID string) (bool, *memoryFailure) {
	ownerID, allowed, err := resolveProjectOwner(ctx, h.projectRepo, h.core.ProjectSharing(), projectID, userID)
	if err != nil {
		h.logger.Error("project access check for memory", "projectID", projectID, "error", err)
		return false, &memoryFailure{status: http.StatusInternalServerError, message: "project access check failed"}
	}
	if !allowed {
		return false, &memoryFailure{status: http.StatusNotFound, message: "project not found"}
	}
	return artifact.SameOwner(ownerID, userID), nil
}

func (h *memoryHandler) projectAccess(w http.ResponseWriter, r *http.Request, userID string) (string, bool, bool) {
	projectID := r.PathValue("id")
	if err := validatePathUUID(projectID); err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return "", false, false
	}
	owner, fail := h.projectAccessFor(r.Context(), userID, projectID)
	if fail != nil {
		writeError(w, fail.status, fail.message)
		return "", false, false
	}
	return projectID, owner, true
}

func (h *memoryHandler) handleListProject(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	projectID, _, ok := h.projectAccess(w, r, userID)
	if !ok {
		return
	}
	var res memorycontrol.EntriesResult
	if !h.call(w, r, userID, memorycontrol.MethodProjectList, memorycontrol.ProjectParams{ProjectID: projectID}, &res) {
		return
	}
	writeJSON(w, http.StatusOK, unpagedResponse(memoryEntryResponses(res.Entries)))
}

func (h *memoryHandler) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	projectID, owner, ok := h.projectAccess(w, r, userID)
	if !ok {
		return
	}
	if !owner {
		writeError(w, http.StatusForbidden, msgProjectMemoryOwnerOnly)
		return
	}
	id := r.PathValue("memoryId")
	if err := validatePathUUID(id); err != nil {
		writeError(w, http.StatusNotFound, msgMemoryNotFound)
		return
	}
	if !h.call(w, r, userID, memorycontrol.MethodProjectDelete, memorycontrol.ProjectParams{ProjectID: projectID, ID: id}, nil) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *memoryHandler) handleListReviews(w http.ResponseWriter, r *http.Request) {
	userID := resolveUserID(r, h.core)
	var res memorycontrol.EntriesResult
	if !h.call(w, r, userID, memorycontrol.MethodKnowledgeList, memorycontrol.KnowledgeListParams{AgentName: r.URL.Query().Get("agentName")}, &res) {
		return
	}
	writeJSON(w, http.StatusOK, unpagedResponse(memoryEntryResponses(res.Entries)))
}

func (h *memoryHandler) handleUpdateReview(w http.ResponseWriter, r *http.Request) {
	if fail := requireMemoryReviewRead(r.Context()); fail != nil {
		writeError(w, fail.status, fail.message)
		return
	}
	userID := resolveUserID(r, h.core)
	id := r.PathValue("id")
	if err := validatePathUUID(id); err != nil {
		writeError(w, http.StatusNotFound, msgMemoryNotFound)
		return
	}
	var req UpdateMemoryReviewRequest
	if err := decodeJSON(r, &req); err != nil {
		badRequestFromDecode(w, err)
		return
	}
	errs := map[string][]string{}
	if req.AgentName == "" {
		errs["agentName"] = []string{"required"}
	}
	if req.Version < 1 {
		errs["version"] = []string{"must be at least 1"}
	}
	if req.State != memoryReviewApproved && req.State != memoryReviewRejected {
		errs["state"] = []string{msgMemoryReviewState}
	}
	if len(errs) > 0 {
		writeValidationError(w, h.logger, "invalid memory review request", errs)
		return
	}
	params := memorycontrol.ReviewParams{AgentName: req.AgentName, ID: id, Version: req.Version, Approve: new(req.State == memoryReviewApproved)}
	var e memorycontrol.Entry
	if !h.call(w, r, userID, memorycontrol.MethodKnowledgeReview, params, &e) {
		return
	}
	writeJSON(w, http.StatusOK, memoryEntryResponse(e))
}
